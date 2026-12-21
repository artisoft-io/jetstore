package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/artisoft-io/jetstore/jets/crossclient"
	"github.com/artisoft-io/jetstore/jets/sqlscript"
	"github.com/artisoft-io/jetstore/jets/utils"
	workspace_assets "github.com/artisoft-io/jetstore/jets/workspace_assets"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// execScript executes an entire init db script as a single multi-statement
// simple query, deliberately: PostgreSQL is then the only thing that decides
// where one statement ends and the next begins.
//
// This function used to read up to the next `;` byte and execute the text in
// between. A `;` is an ordinary character inside a `--` comment, a string
// literal, a quoted identifier or a dollar-quoted body, so any of those split a
// statement in two and the second fragment was submitted as SQL — which
// PostgreSQL then reported as a syntax error in text that looked nothing like
// the cause. A comment in `workspaces/jets_ws` cost a deployment on 2026-09-12,
// and two client scripts carry twelve semicolons
// inside a multi-line JSON literal and could not be loaded at all.
//
// Two properties come with sending the whole file, and both are wanted:
//
//   - pgx uses the simple protocol whenever Exec is called with no arguments
//     (`Conn.exec`, "Always use simple protocol when there are no arguments"),
//     and PostgreSQL wraps a multi-statement simple query in a single implicit
//     transaction. The whole script therefore applies or none of it does. These
//     scripts are written as DELETE followed by INSERT against the same table,
//     so a failure part-way through used to leave configuration deleted.
//
//   - A script that opens its own transaction still behaves as its author wrote
//     it: an explicit BEGIN supersedes the implicit transaction rather than
//     conflicting with it, which an explicit transaction opened here would not.
//     No init db script does this today, but the report scripts under
//     `reports/` do, and they are read by the same kind of code.
//
// The cost is that a failure no longer names the statement. PostgreSQL reports
// a character position for the errors where that is knowable, so the position
// is turned back into a file, line and column.
func execScript(ctx context.Context, dbpool *pgxpool.Pool, sqlFile, script string) error {
	_, err := dbpool.Exec(ctx, script)
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Position > 0 {
		if line, col := sqlscript.Locate(script, int(pgErr.Position)); line > 0 {
			return fmt.Errorf("error while executing %s:%d:%d: %v", sqlFile, line, col, err)
		}
	}
	return fmt.Errorf("error while executing %s: %v", sqlFile, err)
}

func loadConfig(dbpool *pgxpool.Pool, baseDir, fileName string) error {
	sqlFile, err := utils.ConfineFilePath(baseDir, fileName)
	if err != nil {
		return err
	}
	log.Println("Initializing jetsapi db using", sqlFile)
	script, err := os.ReadFile(sqlFile)
	if err != nil {
		return fmt.Errorf("error while opening jetsapi init db file: %v", err)
	}
	// The script is followed, in its own transaction, by the check that no
	// pipeline configuration it writes reads another client's process input
	// (crossclient.LoadCheck): a script that writes one loads nothing, and the
	// error names each pipeline and input. A script written with process_input
	// keys whose key another client holds here is the usual cause.
	ctx := context.Background()
	check, err := crossclient.LoadCheck(ctx, dbpool)
	if err != nil {
		return fmt.Errorf("while preparing to load %s: %v", sqlFile, err)
	}
	return execScript(ctx, dbpool, sqlFile, string(script)+check)
}

// baseInitScript is the workspace's own base init script, in process_config/.
const baseInitScript = "base__workspace_init_db.sql"

// InitializeBaseJetsapiDb runs JetStore's jets_init_db.sql on dbpool, the
// apiserver's own user, and then, on wsPool, the IDE login (doJob says why),
// the workspace's base__workspace_init_db.sql and the registry scripts of
// every asset package installed in the workspace (packageInitScripts).
//
// After jets_init_db.sql it warns of each platform client the script did not
// insert because a client holds its name in another letter case
// (reportPlatformClientsHeldInAnotherCase), and goes on.
//
// It returns the package scripts it ran, as paths relative to process_config/,
// so that the client scripts run in the same invocation skip them
// (InitializeJetsapiDb, InitializeJetsapiDb4Clients).
//
// **The package scripts are part of the base init since 2026-12-03.** A
// package installs the registry rows its object types need as a .sql in
// process_config/, named as a client's script is, and until then only
// -initWorkspaceDb (every client) or -clients <name> ran it. The base init is
// what the compile and a new release run, so a domain table was built from
// whatever registry had last been loaded by hand, and a package upgrade's
// registry changes did not apply until somebody loaded every client. A
// workspace with no package runs exactly what it ran before.
func InitializeBaseJetsapiDb(dbpool, wsPool *pgxpool.Pool, jetsDbInitPath *string) (map[string]bool, error) {
	// initialize jetsapi database -- base initialization only
	// jetsDbInitPath using base__workspace_init_db.sql
	if len(jetsDbInitScriptPath) > 0 {
		err := loadConfig(dbpool, filepath.Dir(jetsDbInitScriptPath), filepath.Base(jetsDbInitScriptPath))
		if err != nil {
			return nil, err
		}
		// A platform client the script skipped, because a client holds its
		// name in another letter case, is warned of; the init goes on.
		reportPlatformClientsHeldInAnotherCase(context.Background(), dbpool)
	}
	if err := loadConfig(wsPool, *jetsDbInitPath, baseInitScript); err != nil {
		return nil, err
	}
	scripts, err := packageInitScripts(filepath.Dir(*jetsDbInitPath))
	if err != nil {
		return nil, err
	}
	loaded := make(map[string]bool, len(scripts))
	for _, s := range scripts {
		if err := loadConfig(wsPool, *jetsDbInitPath, s.path); err != nil {
			return nil, fmt.Errorf("asset package %s: %w", s.pkg, err)
		}
		loaded[s.path] = true
	}
	return loaded, nil
}

// packageScript is one asset package's script in process_config/.
type packageScript struct {
	pkg string
	// path is relative to process_config/, slash-separated.
	path string
}

// packageInitScripts returns the .sql files in process_config/ that the asset
// packages installed in the workspace at workspaceDir record in their
// manifests (workspace_assets.InstalledFiles), ordered by package name and
// then by path, so that a run is the same on every machine.
//
// **The manifests are the evidence**, as for every other use of them: a
// package the workspace has stopped naming still owns what its last install
// recorded, and -initWorkspaceDb would run its script too. A recorded file
// that is not on disk (deleted from the workspace, or by an IDE deletion
// applied at the start) is skipped and logged, as is base__workspace_init_db.sql,
// which the base init has just run. A workspace with no package manifest has
// none.
func packageInitScripts(workspaceDir string) ([]packageScript, error) {
	files, err := workspace_assets.InstalledFiles(os.DirFS(workspaceDir))
	if err != nil {
		return nil, fmt.Errorf("while reading the asset packages installed in %s: %w", workspaceDir, err)
	}
	var scripts []packageScript
	for rel, f := range files {
		if f.Package == "" || f.Manifest || !strings.HasSuffix(rel, ".sql") {
			continue
		}
		name, ok := strings.CutPrefix(rel, "process_config/")
		if !ok || name == baseInitScript {
			continue
		}
		if _, err := os.Stat(filepath.Join(workspaceDir, filepath.FromSlash(rel))); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				log.Printf("asset package %s records %s, which is not in the workspace: not loaded", f.Package, rel)
				continue
			}
			return nil, err
		}
		scripts = append(scripts, packageScript{pkg: f.Package, path: name})
	}
	sort.Slice(scripts, func(i, j int) bool {
		if scripts[i].pkg != scripts[j].pkg {
			return scripts[i].pkg < scripts[j].pkg
		}
		return scripts[i].path < scripts[j].path
	})
	return scripts, nil
}

// InitializeJetsapiDb4Clients runs <client>_workspace_init_db.sql for each of
// the comma-separated clients, but a script the base init has run in the same
// invocation (skip), which is an asset package's.
func InitializeJetsapiDb4Clients(dbpool *pgxpool.Pool, jetsDbInitPath *string, clients *string, skip map[string]bool) error {
	// initialize jetsapi database for the clients
	if clients == nil {
		return fmt.Errorf("InitializeJetsapiDb4Clients: Invalid argument, clients cannot be nil")
	}
	clientList := strings.Split(*clients, ",")
	for i := range clientList {
		fileName := fmt.Sprintf("%s_workspace_init_db.sql", strings.ToLower(clientList[i]))
		if skip[fileName] {
			log.Printf("%s was loaded by the base init, as an asset package's script", fileName)
			continue
		}
		err := loadConfig(dbpool, *jetsDbInitPath, fileName)
		if err != nil {
			return err
		}
	}
	return nil
}

// InitializeJetsapiDb initializes the jetsapi database using all client files
// in the directory, skipping base__workspace_init_db.sql.
//
// Each file is one transaction, not the whole run: a failure at the seventh of
// eighteen client scripts leaves the first six applied. That is deliberate. The
// scripts are written to be re-runnable — DELETE followed by INSERT ... ON
// CONFLICT DO NOTHING throughout — so the repair is to fix the script and run
// again, and one transaction spanning every client would hold locks on the
// whole of jetsapi for the length of a deployment.
//
// A script the base init has run in the same invocation (skip), an asset
// package's, is not run a second time.
func InitializeJetsapiDb(dbpool *pgxpool.Pool, jetsDbInitPath *string, skip map[string]bool) error {
	fileSystem := os.DirFS(*jetsDbInitPath)
	err := fs.WalkDir(fileSystem, ".", func(path string, info fs.DirEntry, err error) error {
		if err != nil {
			log.Printf("ERROR while walking workspace init db directory %q: %v", path, err)
			return err
		}
		if info.IsDir() || path == baseInitScript {
			return nil
		}
		if skip[path] {
			log.Printf("%s was loaded by the base init, as an asset package's script", path)
			return nil
		}
		return loadConfig(dbpool, *jetsDbInitPath, path)
	})
	if err != nil {
		return fmt.Errorf("error walking the workspace init db path %s: %v", *jetsDbInitPath, err)
	}
	return nil
}
