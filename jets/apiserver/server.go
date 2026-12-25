package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/datatable/git"
	"github.com/artisoft-io/jetstore/jets/datatable/wsfile"
	"github.com/artisoft-io/jetstore/jets/hub/control"
	hubingest "github.com/artisoft-io/jetstore/jets/hub/ingest"
	"github.com/artisoft-io/jetstore/jets/hub/publish"
	"github.com/artisoft-io/jetstore/jets/migratedb"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

type Server struct {
	dbpool             *pgxpool.Pool
	Router             *mux.Router
	AuditLogger        *zap.Logger
	LastSecretRotation *time.Time
	// userDeletions is the single flight of runUserDeletions.
	userDeletions singleFlight
	// purgePreview is held while a preview_purge runs (previewPurge).
	purgePreview sync.Mutex

	// replacingPool is held while replacePool swaps the pool, and refusedLogins
	// is signalled when the database refuses a new connection's password
	// (refused_login.go); nil without a database secret, which nothing rotates.
	replacingPool sync.Mutex
	refusedLogins refusedLogins

	// checkingRotation is held by checkSecretRotation.
	checkingRotation sync.Mutex
}

var server = Server{}

// singleFlight runs one function at a time per process. A trigger while it runs
// does not start a second run beside it: it makes the running one go round once
// more when it ends, however many triggers arrived meanwhile.
type singleFlight struct {
	mu             sync.Mutex
	running, again bool
	wg             sync.WaitGroup // the running goroutine, for tests
}

// trigger runs fn in a goroutine of its own, or, when a run is going, asks it to
// run once more. It never blocks on fn.
func (s *singleFlight) trigger(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		s.again = true
		return
	}
	s.running = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			fn()
			s.mu.Lock()
			if !s.again {
				s.running = false
				s.mu.Unlock()
				return
			}
			s.again = false
			s.mu.Unlock()
		}
	}()
}

// wait returns when no run is going.
func (s *singleFlight) wait() { s.wg.Wait() }

// userDeletionsTimeout is how long one run of the executor started by the
// apiserver may go on starting sessions: it stops
// starting new ones after it, and leaves the rest queued for the next trigger.
const userDeletionsTimeout = 10 * time.Minute

// runUserDeletions starts this process's executor of the user deletions queued in
// jetsapi.session_deletion, without waiting for it: after a delete_sessions, in
// any mode, and from the hourly loop, which does not run in dev mode. It is
// single-flight per process; across processes, and against the purge lambda, the
// executor's claim (FOR UPDATE SKIP LOCKED) keeps two executors off one session.
//
// Only user rows are taken (Options.Reasons), so a Delete does not wait behind a
// retention backlog. PURGE_DRY_RUN does not apply: a Delete is explicit.
func (server *Server) runUserDeletions() {
	server.userDeletions.trigger(server.executeUserDeletions)
}

// executeUserDeletions is one run of the executor, on a context of its own: a
// request that triggered it has been answered by the time it runs.
func (server *Server) executeUserDeletions() {
	ctx, cancel := context.WithTimeout(context.Background(), userDeletionsTimeout+5*time.Minute)
	defer cancel()
	report, err := sessionpurge.Execute(ctx, server.dbpool, sessionpurge.Options{
		Reasons:  []sessionpurge.Reason{sessionpurge.ReasonUser},
		Deadline: time.Now().Add(userDeletionsTimeout),
	})
	if err != nil {
		log.Printf("runUserDeletions: %v; %s", err, report.Summary())
		server.report(reportedevent.SeverityError, reportedevent.SessionDeletionsFailed,
			map[string]any{"error": err.Error(), "summary": report.Summary()},
			"a run of the user deletions stopped before it finished, and the sessions it did not reach stay queued: %v (%s)",
			err, report.Summary())
		return
	}
	if report.Done+report.Failed+report.Refused+report.NotReached+report.Skipped > 0 {
		log.Printf("runUserDeletions: %s", report.Summary())
	}
}

// Middleware Function for json header
func jsonh(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		next(w, r)
	}
}

// BackgroundRequestHeader marks a request the UI sends on a timer rather than
// for something the user did: the top bar's pipeline hold status, and the
// Detection and Run screens' re-reads while something runs. authh checks its
// token as it checks any other and mints no new one, so a background request
// never extends the session. Without it, a poll every 30 seconds on every
// screen kept an idle tab signed in for ever. A session lasts
// API_TOKEN_EXPIRATION_MIN from the last request the user made, and the UI
// refreshes the token while the user is at work, a long mapping included
// (jetsclient_ide/src/api/client.ts, refreshIfAged).
const BackgroundRequestHeader = "X-Jets-Background"

// authedAllowedHeaders are the request headers an authenticated route accepts
// from another origin: its preflight must list the background marker too.
const authedAllowedHeaders = "Content-Type, Authorization, " + BackgroundRequestHeader

// isBackgroundRequest is true when the request carries the background marker
// with any value.
func isBackgroundRequest(r *http.Request) bool {
	return r.Header.Get(BackgroundRequestHeader) != ""
}

// Middleware Function for validating jwt token
func authh(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user_id, err := user.TokenValid(r)
		if err != nil {
			// DEV
			// log.Println("*** authh for",r.URL.Path,", Unauthorized")
			ERROR(w, http.StatusUnauthorized, errors.New("Unauthorized"))
			return
		}
		// A background request is answered with no token: addToken finds none,
		// and the client keeps the one it has, which expires on time. A Token
		// header the client sent itself is dropped, so it cannot be echoed back.
		if isBackgroundRequest(r) {
			r.Header.Del("Token")
			next(w, r)
			return
		}
		// DEV
		// log.Println("* authh for",r.URL.Path,", Authorized for user ID", user_id)
		// Get a refresh token
		token, err := user.CreateToken(user_id)
		if err != nil {
			ERROR(w, http.StatusInternalServerError, errors.New("TokenGenError"))
			return
		}
		r.Header["Token"] = []string{token}
		next(w, r)
	}
}

// Middleware Function for allowing selected cors client
func corsh(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// DEV
		// log.Println("* cors for",r.URL.Path,", Origin Header:", r.Header.Get("Origin"))
		// Check that origin is what we expect
		origin := sanitizeOrigin(r.Header.Get("Origin"))
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		next(w, r)
	}
}

// Options ------------------------------------------------------------
type OptionConfig struct {
	Origin         string
	AllowedMethods string
	AllowedHeaders string
}

func (optionConfig OptionConfig) options(w http.ResponseWriter, r *http.Request) {
	// // for devel
	// log.Println("* Options for", r.URL, "method:",r.Method)
	// for key, value := range r.Header {
	// 	log.Println("OptionConfig: ",key,value)
	// }

	// write cors headers
	// Check that origin is what we expect
	origin := sanitizeOrigin(r.Header.Get("Origin"))
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
	if len(optionConfig.AllowedMethods) > 0 {
		w.Header().Set("Access-Control-Allow-Methods", optionConfig.AllowedMethods)
	}
	if len(optionConfig.AllowedHeaders) > 0 {
		w.Header().Set("Access-Control-Allow-Headers", optionConfig.AllowedHeaders)
	}
	w.WriteHeader(http.StatusOK)
	// // for devel
	// for key, value := range w.Header() {
	// 	log.Println("Output Header: ", key, value)
	// }
}

func (server *Server) addVersionToDb(jetstoreVersion string) (err error) {
	if jetstoreVersion == "" {
		log.Println("Error, attempting to save empty jetstoreVersion in table jetstore_release, skipping")
		return nil
	}
	// Add version to db
	stmt := "INSERT INTO jetsapi.jetstore_release (version) VALUES ($1)"
	_, err = server.dbpool.Exec(context.Background(), stmt, jetstoreVersion)
	if err != nil {
		return fmt.Errorf("while inserting jetstore version into jetstore_release table: %v", err)
	}
	return nil
}

// Check JetStore DB schema exist, create if not
func (server *Server) checkJetStoreSchema() error {
	tableExists, err := schema.DoesTableExists(server.dbpool, "jetsapi", "jetstore_release")
	if err != nil {
		return fmt.Errorf("while verifying that the jetstore_release table exists: %v", err)
	}
	jetstoreVersion := os.Getenv("JETS_VERSION")
	log.Println("JetStore image version JETS_VERSION is", jetstoreVersion)
	if !tableExists {
		// run update db with workspace init script
		log.Println("JetStore version table does not exist, initializing the db schema")
		// Cleanup any remaining
		_, _, err = server.ResetDomainTables(&PurgeDataAction{
			Action:            "reset_domain_tables",
			RunUiDbInitScript: true,
			Data:              []map[string]any{},
		})
		if err != nil {
			return fmt.Errorf("while calling ResetDomainTables to initialize db schema: %v", err)
		}
		// Updating JetStore version in database
		err = server.addVersionToDb(jetstoreVersion)
		if err != nil {
			return fmt.Errorf("while calling saving jetstoreVersion to database: %v", err)
		}
	}
	return nil
}

// Bring the JetStore *system* tables to the deployed release, before anything
// reads or writes one.
// Precondition: db schema exist (checkJetStoreSchema has run)
//
// **This is a step of its own rather than a clause of checkDomainTablesVersion,
// and the ordering is the whole of it.** The system tables are described by
// jets_schema.json, which is baked into the image; the domain tables are described
// by build/tables.json, which the workspace compile writes. Only the second is
// downstream of the compile, and folding both into one late step meant that
// everything between checkJetStoreSchema and checkDomainTablesVersion ran against
// the *previous* release's system schema.
//
// checkWorkspaceVersion is that everything. On 2026-09-05 at 08:31 its insert into
// workspace_version raised SQLSTATE 42703 on workspace_name -- a column the same
// release had added (`UpdateWorkspaceVersionDb`,
// `jets/workspace/compile_workspace_utils.go`) -- and the apiserver did not
// start.
//
// **It is one of three system tables read or written before the old migration
// point, and the other two are worth knowing because they age differently.** The
// workspace_registry upsert below names workspace_name_unique_cstraintv3 in an
// ON CONFLICT ON CONSTRAINT clause and logs its error rather than returning it, so
// the same shape of staleness there loses the active workspace registration
// silently instead of stopping the start; that constraint is older than the
// current schema file and nothing has made it fire, which is exactly why it would
// not be noticed. workspace_changes is the third and is not exposed at all:
// UpdateTableSchema skips it by name once it exists (`jets/schema/schema.go`'s
// `UpdateTableSchema`), so no migration reaches it in either order.
//
// **Gated on the release, not on the workspace version.** This is the same gate
// checkDomainTablesVersion applies, deliberately: a workspace version changes on
// every recompile and a release does not, so gating here on a recompile would run
// the migration far more often than the step it is being lifted out of.
//
// **It does not record the release.** addVersionToDb stays with
// checkDomainTablesVersion, so a migration that runs and a start that then fails
// leaves the release unrecorded and the next start repeats both halves.
func (server *Server) checkSystemTablesVersion() error {
	jetstoreVersion := os.Getenv("JETS_VERSION")
	var version sql.NullString
	stmt := "SELECT MAX(version) FROM jetsapi.jetstore_release"
	err := server.dbpool.QueryRow(context.Background(), stmt).Scan(&version)
	switch {
	case err == nil && version.Valid && jetstoreVersion <= version.String:
		log.Println("JetStore system tables are at the deployed release", version.String, "- no migration needed")
		return nil
	case err != nil:
		// The release is unreadable, so it is not known to be current. Migrating is
		// the safe act: it is idempotent, and it is what checkDomainTablesVersion's
		// own recovery branch runs anyway, only later than the compile.
		log.Println("Notice: cannot read jetsapi.jetstore_release, migrating the system tables anyway:", err)
	default:
		log.Println("New JetStore release deployed, migrating the system tables before the workspace compile")
	}
	if err := migratedb.MigrateSystemTables(context.Background(), server.dbpool); err != nil {
		return fmt.Errorf("while migrating the JetStore system tables: %v", err)
	}
	return nil
}

// sweepInterruptedWork runs datatable.SweepInterruptedWork with this start taken
// from the database's clock, the clock every last_update it compares is written
// by.
func (server *Server) sweepInterruptedWork() {
	var startedAt time.Time
	if err := server.dbpool.QueryRow(context.Background(), "SELECT now()").Scan(&startedAt); err != nil {
		log.Println("Warning: cannot read the database clock, interrupted work not swept:", err)
		server.reportStartupStep("sweep_interrupted_work", err,
			"interrupted work was not swept: the database clock could not be read: %v", err)
		return
	}
	tests, workspaces, err := datatable.SweepInterruptedWork(server.dbpool, startedAt)
	if err != nil {
		log.Println("Warning: while sweeping interrupted work:", err)
		server.reportStartupStep("sweep_interrupted_work", err,
			"while sweeping the rules unit test runs and workspace actions a stopped apiserver left running: %v", err)
	}
	if tests > 0 || workspaces > 0 {
		log.Printf("Swept interrupted work: %d rules unit test run(s), %d workspace action(s)", tests, workspaces)
	}
}

// Update JetStore Db -- Domain Tables and System Tables if needed
// Precondition: db schema exist
//
// The -migrateDb here is the second, idempotent pass over the system tables that
// checkSystemTablesVersion has already made on this start. It is kept rather than
// dropped because UpdateScripts -- the release-specific data fixups -- rides the
// same flag and must run *after* -initBaseWorkspaceDb, which is a workspace file.
func (server *Server) checkDomainTablesVersion() error {
	var serverArgs []string
	var version sql.NullString
	jetstoreVersion := os.Getenv("JETS_VERSION")
	log.Println("JetStore image version JETS_VERSION is", jetstoreVersion)

	// Check the release in database vs current release
	stmt := "SELECT MAX(version) FROM jetsapi.jetstore_release"

	err := server.dbpool.QueryRow(context.Background(), stmt).Scan(&version)
	switch {
	case err != nil:
		// A new installation: the reset runs the base init (jets_init_db.sql, which
		// seeds the roles) and the client scripts. See resetDomainTablesArgs.
		log.Println("JetStore version is not defined in jetstore_release table, rebuilding all tables and running the base and workspace db init scripts")
		_, _, err = server.ResetDomainTables(&PurgeDataAction{
			Action:            "reset_domain_tables",
			RunUiDbInitScript: true,
			Data:              []map[string]any{},
		})
		if err != nil {
			return fmt.Errorf("while calling ResetDomainTables to initialize db (no version exist in db): %v", err)
		}

	case !version.Valid || jetstoreVersion > version.String:
		log.Println("JetStore deployed version (in database) is", version.String)
		log.Println("New JetStore Release deployed, update domain and system tables and run workspace db init script")
		serverArgs = []string{"-initBaseWorkspaceDb", "-migrateDb"}
		if *usingSshTunnel {
			serverArgs = append(serverArgs, "-usingSshTunnel")
		}
		_, err = datatable.RunUpdateDb(os.Getenv("WORKSPACE"), &serverArgs)
		if err != nil {
			return fmt.Errorf("while calling RunUpdateDb: %v", err)
		}

	default:
		log.Println("JetStore deployed version (in database) is", version.String)
		log.Println("JetStore version in database", version.String, ">=", "JetStore image version", jetstoreVersion)
		// DO NOT UPDATE version in database, hence return here
		return nil
	}

	// Updating JetStore version in database
	err = server.addVersionToDb(jetstoreVersion)
	if err != nil {
		return fmt.Errorf("while calling saving jetstoreVersion to database: %v", err)
	}
	return nil
}

// Download overriten workspace files from jetstore database
// Check the workspace version in db, if jetstore image version is more recent, recompile workspace
func (server *Server) checkWorkspaceVersion() error {
	var err error
	workspaceName := os.Getenv("WORKSPACE")

	// Copy the workspace files to a stash location (needed when we delete/revert file changes).
	//
	// **In dev mode the stash is taken afresh, since 2026-11-27** (RefreshStash): a
	// workstation keeps WORKSPACES_HOME across starts, so StashFiles alone would
	// keep the first stash it ever took and a revert would bring back that start's
	// file. Dev mode took no stash for that reason until then, and every revert was
	// refused. The stack needs no clear: each start is a new container.
	if globalDevMode {
		err = wsfile.RefreshStash(workspaceName)
	} else {
		err = wsfile.StashFiles(workspaceName)
	}
	if err != nil {
		log.Printf("Error while stashing workspace file: %v", err)
		server.reportStartupStep("stash_workspace_files", err,
			"the workspace files of %s were not stashed, so a revert to the deployed file may fail: %v",
			workspaceName, err)
	}

	// Say which overrides of JetStore-owned assets hide a change JetStore has made
	// to the asset since the override was saved: a start is when the
	// installed version changes, a new image carrying a new install. The result is
	// each override's status in the IDE's Workspace Changes list, and a warning
	// here. Before the sync below on purpose: it reads the install's manifests,
	// which no override writes, and its result does not depend on the sync.
	if workspaceName != "" {
		if assets, err := wsfile.CheckOverrideBases(server.dbpool, workspaceName); err != nil {
			log.Printf("Error (ignored) while checking the overrides of JetStore assets: %v", err)
		} else {
			wsfile.LogOverrideBases(assets)
		}
	}

	// Put the active workspace entry into workspace_registry table if ACTIVE_WORKSPACE_URI
	// is set, or if git is off for this deployment.
	//
	// **The second arm is here because an empty registry is a dead end rather than a
	// cosmetic defect.** Compile, load client config, open and export all act on a
	// *selected* row of the Workspace Registry screen -- 11 of that screen's 13
	// actions carry isEnabledWhenHavingSelectedRows, the exceptions being Add
	// Workspace and Refresh
	// (`workspaceRegistryTable.tc.json`, jetsclient_ide/src/datatable/tables/,
	// counted 2026-09-07). Since 2026-10-11 most of them are the Workspace IDE's
	// toolbar (`workspaceIdeToolbar.json`), which needs no selection but still
	// reads the open workspace's registry row, so an empty registry leaves them
	// all disabled there too. So a deployment that sets neither ACTIVE_WORKSPACE_URI nor
	// WORKSPACE_BRANCH -- which is what a site with no source-control host looks like
	// -- reaches a screen that renders correctly, has nothing in it to select, and
	// offers no way to compile the workspace the process is running on. That failure
	// hides behind the more obvious one: an operator meeting this deployment sees the
	// git buttons fail first, fixes those, and finds the screen still empty for a
	// reason that had nothing to do with the buttons.
	//
	// **The uri is written as the empty string and not as a null**, because
	// workspace_registry.workspace_uri is NOT NULL with no default
	// (jets/jets_schema.json). Empty reads as "this workspace has no remote", which is
	// the state being recorded rather than a placeholder for one.
	//
	// **Both values are taken from the environment verbatim, so this arm does not
	// have to decide what a no-git site *should* have configured.** When the
	// deployment sets neither, the row carries two empty strings; when it sets a uri
	// and turns git off anyway, the row records what was configured and the switch
	// still governs what runs.
	//
	// **The branch is written as WORKSPACE_BRANCH holds it, empty included, rather
	// than as the column's 'main' default.** A row is recognised as *the active
	// workspace* by comparing its workspace_branch against os.Getenv("WORKSPACE_BRANCH")
	// (`InitWorkspaceGit`, jets/datatable/git/workspace_git.go, read by `GetStatus`),
	// and the status that comparison produces is what disables Delete on the active
	// workspace: that button's enableWhen clause refuses a status containing
	// "active", in the same table document. Writing 'main' against an unset variable
	// would make the row fail its own identity test, and the screen would then offer
	// to delete the workspace the deployment is running on -- refused by
	// `DeleteWorkspace` with a 400, so the guard holds, but the courtesy is lost for
	// no gain. Matching the variable keeps the comparison true whatever it holds, and
	// the column's 'main' default is unreachable here in any case, because the
	// statement names the column.
	//
	// **The new arm asks for a workspace name and the old one does not**, which is not
	// an inconsistency being introduced so much as one being kept out of the arm that
	// fires unconditionally. WORKSPACE is what the row is keyed on
	// (workspace_name_unique_cstraintv3) and what makes it selectable; with git off
	// and WORKSPACE unset there is nothing to register, and inserting a row named ""
	// would put an entry on the screen that no action can act on. The existing arm's
	// behaviour in that case is left as it is -- it is reachable only when someone has
	// configured a uri and a branch but no workspace, and changing it is a separate
	// question from this one.
	activeWorkspaceUri := os.Getenv("ACTIVE_WORKSPACE_URI")
	workspaceBranch := os.Getenv("WORKSPACE_BRANCH")
	if (activeWorkspaceUri != "" && workspaceBranch != "") || (git.NoGitAccess() && workspaceName != "") {
		stmt := fmt.Sprintf(`
			INSERT INTO jetsapi.workspace_registry 
				(workspace_name, workspace_uri, workspace_branch, user_email) VALUES 
				('%s', '%s', '%s', 'system')
				ON CONFLICT ON CONSTRAINT workspace_name_unique_cstraintv3
				DO UPDATE SET (workspace_uri, workspace_branch, user_email, last_update) =
				(EXCLUDED.workspace_uri, EXCLUDED.workspace_branch, EXCLUDED.user_email, DEFAULT)`,
			workspaceName, activeWorkspaceUri, workspaceBranch)
		_, err = server.dbpool.Exec(context.Background(), stmt)
		if err != nil {
			log.Printf("while inserting active workspace into workspace_registry table: %v, ignored", err)
			server.reportStartupStep("register_active_workspace", err,
				"the active workspace %s was not written to workspace_registry: %v", workspaceName, err)
		}
	}

	// Check if need to Download overriten workspace files from database & recompile workspace,
	// skip if in dev mode
	if globalDevMode {
		// Local development, do not sync and compile workspace
		return nil
	}

	var version sql.NullString
	compilationRequired := false
	overridesApplied := false
	jetstoreVersion := os.Getenv("JETS_VERSION")
	// Check the workspace release in database vs current release
	stmt := "SELECT MAX(version) FROM jetsapi.workspace_version"
	err = server.dbpool.QueryRow(context.Background(), stmt).Scan(&version)
	switch {
	case err != nil:
		if errors.Is(err, pgx.ErrNoRows) {
			log.Println("Workspace version is not defined (no rows returned) in workspace_version table, setting it to JetStore version")
			compilationRequired = true
		} else {
			return fmt.Errorf("while reading workspace version from workspace_version table: %v", err)
		}

	case !version.Valid:
		log.Println("Workspace version is not defined (null version) in workspace_version table, setting it to JetStore version")
		compilationRequired = true

	case jetstoreVersion > version.String:
		// Download overriten workspace files from database if any, skipping sqlite and tgz files since we will recompile workspace or take
		// it from local repo.
		if overridesApplied, err = workspace.SyncWorkspaceFiles(server.dbpool, workspaceName, "", true, true); err != nil {
			log.Println("Error (ignored) while synching workspace file from database:", err)
			server.reportStartupStep("sync_workspace_files", err,
				"the overrides of workspace %s were not all read from the database before the compile: %v",
				workspaceName, err)
			// How far the sync got is unknown, so the local tree may hold overrides.
			overridesApplied = true
		}
		compilationRequired = overridesApplied
		log.Println("Workspace deployed version (in database) is", version.String, "compilation required?", compilationRequired)

	default:
		log.Println("Workspace version in database", version.String, ">=", "JetStore image version", jetstoreVersion, ", no need to recompile workspace")
		// Download overriten workspace files from database if any, not skipping sqlite/tgz files to get latest in case it was recompiled
		if _, err = workspace.SyncWorkspaceFiles(server.dbpool, workspaceName, "", false, false); err != nil {
			log.Println("Error (ignored) while synching workspace file from database:", err)
			server.reportStartupStep("sync_workspace_files", err,
				"the overrides and compiled workspace of %s were not all read from the database, so this task may run "+
					"its image's workspace rather than the deployed one: %v", workspaceName, err)
		}
		// NOT Recompiling workspace, hence return here
		return nil
	}
	if compilationRequired {
		compileVersion := startupCompileVersion(jetstoreVersion, overridesApplied, time.Now())
		log.Printf("Recompiling workspace (database version %s, JetStore image version %s, overrides applied: %v) as version %s",
			version.String, jetstoreVersion, overridesApplied, compileVersion)
		_, err = workspace.CompileWorkspace(server.dbpool, workspaceName, compileVersion)
		if err != nil {
			err = fmt.Errorf("error while compiling workspace: %v", err)
			log.Println(err)
			return err
		}
	} else {
		// The image's compiled workspace is the whole truth, so it is recorded under the
		// image's version. Uploading it under the database's previous version and writing
		// no row left the run records naming the release before this one, and nothing
		// recording that the workspace had changed (a 4.0.3 deployment, 2026-10-13).
		log.Println(" 🙌 Taking workspace from local repository, recompilation not required, synching assets to db  🙌")
		err = workspace.UploadWorkspaceAssets(server.dbpool, workspaceName, jetstoreVersion)
		if err != nil {
			err = fmt.Errorf("Error while uploading workspace assets to database: %v", err)
			log.Println(err)
			return err
		}
		err = workspace.UpdateWorkspaceVersionDb(server.dbpool, workspaceName, jetstoreVersion)
		if err != nil {
			err = fmt.Errorf("error while recording workspace version %s: %v", jetstoreVersion, err)
			log.Println(err)
			return err
		}
	}
	return nil
}

// startupCompileVersion names the workspace the apiserver's start-up compile writes.
//
// **A version must name one workspace, and the pipelines rely on it.** A pipeline
// task skips fetching the database's compiled workspace when the database's version
// equals its own image's JETS_VERSION (`SyncComputePipesWorkspace`,
// jets/workspace/compile_workspace_utils.go), and uses the one baked into its image.
// That is right only when the two are the same workspace. When the start-up applied
// overrides from jetsapi.workspace_changes before compiling, the database's workspace
// carries them and the image's does not, so stamping JETS_VERSION on it gave two
// workspaces one name, and the pipelines took the image's. At a 4.0.3 deployment on
// 2026-10-13 that meant every pipeline read a lookup committed in July instead of
// September's override, until a compile from the UI changed the version.
//
// So: JETS_VERSION when nothing was applied, and otherwise the time, as the UI's
// compile stamps it. A fresh version still compares below the next release's
// JETS_VERSION, which is the comparison that triggers this compile, and a restart of
// the same image then finds the database ahead of it and takes the database's
// workspace.
//
// Versions are compared as strings (`MAX(version)` above), so a time that does not
// compare above JETS_VERSION -- a JETS_VERSION that is not a Unix time, or a clock
// behind the build -- would make every later start recompile. That case keeps
// JETS_VERSION and says so.
func startupCompileVersion(jetstoreVersion string, overridesApplied bool, now time.Time) string {
	if !overridesApplied {
		return jetstoreVersion
	}
	fresh := strconv.FormatInt(now.Unix(), 10)
	if fresh <= jetstoreVersion {
		log.Printf("Warning: compile time %s does not compare above JetStore version %s; keeping %s, so the pipelines will use their image's workspace and not the overrides",
			fresh, jetstoreVersion, jetstoreVersion)
		return jetstoreVersion
	}
	return fresh
}

// Validate the user table exists and create admin if not already created
func (server *Server) initUsers() error {
	usersTableExists, err := schema.DoesTableExists(server.dbpool, "jetsapi", "users")
	if err != nil {
		return fmt.Errorf("while verifying that the users table exists: %v", err)
	}
	if !usersTableExists {
		return fmt.Errorf("error: user table does not exist, please update database schema")
	}
	// Check the admin user exists
	stmt := "SELECT user_email FROM jetsapi.users WHERE user_email=$1"
	var v string
	err = server.dbpool.QueryRow(context.Background(), stmt, *adminEmail).Scan(&v)
	if err != nil {
		log.Println("Admin User is not defined in users table, creating it")
		if *awsAdminPwdSecret == "" && *adminPwd == "" {
			return fmt.Errorf("admin password not defined and database not initialized, must be defined")
		}
		var adminPassword string = *adminPwd
		var err error
		if *awsAdminPwdSecret != "" {
			adminPassword, err = awsi.GetCurrentSecretValue(*awsAdminPwdSecret)
			if err != nil {
				return fmt.Errorf("while getting apiSecret from aws secret: %v", err)
			}
		}
		// hash the password
		hashedPassword, err := user.Hash(adminPassword)
		if err != nil {
			return fmt.Errorf("while hashing admin password: %v", err)
		}
		adminPassword = string(hashedPassword)
		stmt = "INSERT INTO jetsapi.users (user_email, name, password, is_active) VALUES ($1, 'Admin', $2, 1)"
		_, err = server.dbpool.Exec(context.Background(), stmt, *adminEmail, adminPassword)
		if err != nil {
			return fmt.Errorf("while inserting admin into users table: %v", err)
		}
	}
	// Initialize user package
	// Set the AdminEmail for the user package
	user.AdminEmail = *adminEmail
	user.ApiSecret = *apiSecret
	user.TokenExpiration = *tokenExpiration

	return nil
}

// processFile
// --------------------------------------------------------------------------------------
func listenAndServe() error {
	var err error
	// Get secret to sign jwt tokens
	if *awsApiSecret != "" {
		*apiSecret, err = awsi.GetCurrentSecretValue(*awsApiSecret)
		if err != nil {
			return fmt.Errorf("while getting apiSecret from aws secret: %v", err)
		}
	}

	// Open db connection
	if *awsDsnSecret != "" {
		// Get the dsn from the aws secret
		*dsn, err = awsi.GetDsnFromSecret(*awsDsnSecret, *usingSshTunnel, *dbPoolSize)
		if err != nil {
			return fmt.Errorf("while getting dsn from aws secret: %v", err)
		}
	}
	poolConfig, err := pgxpool.ParseConfig(*dsn)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	if *awsDsnSecret != "" && !globalDevMode {
		server.refusedLogins = newRefusedLogins()
		server.refusedLogins.watch(poolConfig)
	}
	server.dbpool, err = pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	// The pool open at exit, which a secret rotation may have replaced.
	defer func() { server.dbpool.Close() }()

	// Check that JetStore schema exist
	err = server.checkJetStoreSchema()
	if err != nil {
		return fmt.Errorf("while calling checkJetStoreSchema: %v", err)
	}

	// Bring the system tables to the deployed release. This must precede
	// checkWorkspaceVersion, which reads and writes several of them.
	err = server.checkSystemTablesVersion()
	if err != nil {
		return fmt.Errorf("while calling checkSystemTablesVersion: %v", err)
	}

	// The two logins the SQL a user sends runs on (datatable.ReaderRole for
	// reads, datatable.IDERole for the Query Tool, Submit DDL and runbook ddl
	// steps), with their grants brought up to date for the tables the migration
	// may have added, and their pools opened. Fatal: without them every read
	// fails, and the cause is clearer here than on the first screen.
	if err = datatable.EnsureRestrictedLogins(context.Background(), server.dbpool); err != nil {
		return fmt.Errorf("while setting up the restricted database logins: %v", err)
	}
	defer datatable.CloseRestrictedLogins()

	// What a stopped apiserver left running is recorded as interrupted: rules unit
	// test runs queued or executing, and a workspace compile or client config load
	// still "in progress". It needs the tables checkSystemTablesVersion migrates,
	// and it runs before anything here can start new work. A failure is logged
	// rather than fatal: the rows it would fix are stale, not dangerous.
	server.sweepInterruptedWork()

	// One rules unit test executor pool for this process, installed after the
	// sweep so nothing it starts can be swept.
	datatable.SetRulesUnitTestExecutor(datatable.NewRulesUnitTestPool(datatable.RulesUnitTestPoolConfigFromEnv()))

	// The workspace runbook executor (runbooks project, AB), installed after its
	// own start-up sweep: a step left running by a stopped apiserver is marked
	// interrupted and its run paused, and nothing reruns on its own. The sweep
	// leaves alone a run another live apiserver task is driving.
	runbookExec := datatable.NewRunbookExecutor(server.dbpool,
		datatable.RunbookDataTableOps{
			Ctx:  datatable.NewDataTableContext(server.dbpool, globalDevMode, *usingSshTunnel, unitTestDir, adminEmail),
			Pool: func() *pgxpool.Pool { return server.dbpool },
		},
		nil)
	if n, err := runbookExec.SweepInterrupted(context.Background()); err != nil {
		log.Println("Warning: while sweeping interrupted runbook steps:", err)
		server.reportStartupStep("sweep_interrupted_runbook_steps", err,
			"the runbook steps a stopped apiserver left running were not swept, so their runs may read running: %v", err)
	} else if n > 0 {
		log.Printf("Swept interrupted work: %d runbook step(s) interrupted, their runs paused", n)
	}
	datatable.SetRunbookExecutor(runbookExec)
	runbookExec.Start(context.Background())

	// jets/hub/ingest: on a hub (JETS_HUB_ENABLED=true), the loop that reads the
	// spokes' batches into the jetsapi.hub_* tables and writes the hub's alarm
	// metrics. With the setting unset it starts nothing.
	hubingest.Start(context.Background(), runbookExec.Pool)

	// jets/hub/publish: the hub publisher, which sends this stack's telemetry to
	// its parent hub. It starts only when the stack is a spoke with a publish
	// interval (JETS_HUB_STACK_ID, JETS_HUB_BUCKET, JETS_HUB_PUBLISH_INTERVAL_MIN),
	// and never stops the apiserver.
	publish.Start(context.Background(), runbookExec.Pool)

	// jets/hub/control: a spoke's poll for its hub's requests, and a hub's
	// intake of its spokes' acks and results, each started only when its
	// settings are set (JETS_HUB_POLL_INTERVAL_MIN, JETS_HUB_ENABLED).
	control.Start(context.Background(), runbookExec)

	// Check workspace version, compile workspace if needed
	err = server.checkWorkspaceVersion()
	if err != nil {
		return fmt.Errorf("while calling checkWorkspaceVersion: %v", err)
	}

	// Check jetstore version, update domain tables and system if needed
	err = server.checkDomainTablesVersion()
	if err != nil {
		return fmt.Errorf("while calling checkDomainTablesVersion: %v", err)
	}

	// The pipeline configurations reading another client's process input, a
	// warning each in jetsapi.reported_event. After the client scripts a new
	// release may have run; never fatal, since an installation may hold such
	// rows from before the save and the load refused them.
	server.reportCrossClientPipelines()

	// Check that the users table and admin user exists
	err = server.initUsers()
	if err != nil {
		return fmt.Errorf("while calling initUsers: %v", err)
	}

	// Create and configure the auditLogger
	// See the documentation for Config and zapcore.EncoderConfig for all the
	// available options.
	rawJSON := []byte(`{
	  "level": "info",
	  "encoding": "json",
	  "outputPaths": ["stdout"],
	  "errorOutputPaths": ["stderr"],
	  "initialFields": {"logger_type": "audit_log"},
	  "encoderConfig": {
	    "messageKey": "message",
	    "levelKey": "level",
	    "levelEncoder": "lowercase"
	  }
	}`)

	var cfg zap.Config
	if err = json.Unmarshal(rawJSON, &cfg); err != nil {
		return fmt.Errorf("while unmarshalling audit logger config: %v", err)
	}
	server.AuditLogger = zap.Must(cfg.Build())
	defer server.AuditLogger.Sync()

	// setup the http routes
	server.Router = mux.NewRouter()
	// server.Initialize(os.Getenv("DB_DRIVER"), os.Getenv("DB_USER"), os.Getenv("DB_PASSWORD"), os.Getenv("DB_PORT"), os.Getenv("DB_HOST"), os.Getenv("DB_NAME"))

	// Set Routes
	// Home Route
	// server.Router.HandleFunc("/", audit(jsonh(server.Home))).Methods("GET")

	// The web app is served last, after every api route — see the tail of this
	// function. It was moved there; the reason is written where it now sits.

	// Health Check
	healthCheckOptions := OptionConfig{Origin: "",
		AllowedMethods: "GET, OPTIONS",
		AllowedHeaders: "Content-Type"}
	server.Router.HandleFunc("/healthcheck/status", healthCheckOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/healthcheck/status",
		jsonh(corsh(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))).Methods("GET")

	// Login Route
	loginOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: "Content-Type"}
	server.Router.HandleFunc("/login", loginOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/login", jsonh(corsh(server.Login))).Methods("POST")

	// Register route
	registerOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: "Content-Type"}
	server.Router.HandleFunc("/register", registerOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/register", jsonh(corsh(server.CreateUser))).Methods("POST")

	// DataTable route
	dataTableOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/dataTable", dataTableOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/dataTable", jsonh(corsh(authh(server.DoDataTableAction)))).Methods("POST")

	// RegisterFileKey route
	registerFileKeyOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/registerFileKey", registerFileKeyOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/registerFileKey", jsonh(corsh(authh(server.DoRegisterFileKeyAction)))).Methods("POST")

	// PurgeData route
	purgeDataOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/purgeData", purgeDataOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/purgeData", jsonh(corsh(authh(server.DoPurgeDataAction)))).Methods("POST")

	// InferServer route
	// Note: authh validates the token only; the infer_server_admin capability is checked
	// inside DoInferServerAction.
	inferServerOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/inferServer", inferServerOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/inferServer", jsonh(corsh(authh(server.DoInferServerAction)))).Methods("POST")

	// Pipeline hold route -- the top bar's Pipeline starts dot and dialog.
	// Note: authh validates the token only; the pipeline_hold capability is
	// checked inside DoPipelineHoldAction, for set only.
	pipelineHoldOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/pipelineHold", pipelineHoldOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/pipelineHold", jsonh(corsh(authh(server.DoPipelineHoldAction)))).Methods("POST")

	// Agentic supervision route — proposal staging, approval decisions and run
	// transcripts for the Workspace IDE.
	// Note: authh validates the token only; the agent_supervision capability is
	// checked inside DoAgenticAction, following the InferServer route above.
	agenticOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/agentic", agenticOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/agentic", jsonh(corsh(authh(server.DoAgenticAction)))).Methods("POST")

	// Workspace runbooks (runbooks project, AB): list, run and control the
	// active workspace's runbooks. authh validates the token only; the
	// runbook_execute capability is checked inside DoRunbookAction, and each
	// step checks its own capability when it runs.
	runbookOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/runbook", runbookOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/runbook", jsonh(corsh(authh(server.DoRunbookAction)))).Methods("POST")

	// jets/hub/control: a hub's requests to its spokes (api_hub_request.go).
	// authh validates the token only; the hub_request capability is checked
	// inside DoHubRequestAction, which answers 404 on a stack that is not a hub.
	hubRequestOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/hubRequest", hubRequestOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/hubRequest", jsonh(corsh(authh(server.DoHubRequestAction)))).Methods("POST")

	// Documentation session: sets the cookie that /docs/ requires (static_docs.go).
	// Answers 204 with no body; jsonh is kept for authh's 401 body.
	docsSessionOptions := OptionConfig{Origin: "",
		AllowedMethods: "POST, OPTIONS",
		AllowedHeaders: authedAllowedHeaders}
	server.Router.HandleFunc("/docsSession", docsSessionOptions.options).Methods("OPTIONS")
	server.Router.HandleFunc("/docsSession", jsonh(corsh(authh(docsSession)))).Methods("POST")

	// Documentation site: /docs and everything under /docs/, cookie-protected.
	// Must stay above the web app's catch-all below, which would otherwise
	// answer these paths with the app shell.
	server.Router.MatcherFunc(isDocsPath).
		Handler(docsHandler(*docsDir)).
		Methods("GET")

	// //* Currently not used
	// //* TODO add options and corrs check - Users routes
	// // server.Router.HandleFunc("/register", jsonh(server.CreateUser)).Methods("POST")
	// server.Router.HandleFunc("/users", jsonh(authh(server.GetUsers))).Methods("GET")
	// server.Router.HandleFunc("/users/info", jsonh(authh(server.GetUserDetails))).Methods("GET")
	// server.Router.HandleFunc("/users/{id}", jsonh(authh(server.GetUser))).Methods("GET")
	// server.Router.HandleFunc("/users/{id}", jsonh(authh(server.UpdateUser))).Methods("PUT")
	// server.Router.HandleFunc("/users/{id}", authh(server.DeleteUser)).Methods("DELETE")

	// Serve the web app — last, and over everything.
	//
	// **Registration order is the whole of the safety here**, and it is why this
	// sits at the bottom of the function rather than the top. gorilla/mux matches
	// in registration order, so every api route above wins its own path and this
	// takes what is left. Registered first, a `PathPrefix("/")` would shadow
	// `/login`, `/dataTable` and the rest, and the failure would be an api call
	// answered with the html shell — a console error about an unexpected `<` that
	// says nothing about the cause.
	//
	// `static_ide.go` predicted this exact change and declined to make it early:
	// *"a change worth making on its own when the Flutter app is retired, not as a
	// rider on this one"*. This is that task.
	//
	// **A catch-all was not needed before and is required now**, which is the part
	// worth knowing. `jetsclient` never called `setPathUrlStrategy`, so Flutter web
	// kept hash routing and every one of its routes lived after the `#` — never
	// sent to the server, which is why 64 hand-enumerated asset routes and no
	// catch-all were enough. React uses real paths. Without the fallback below,
	// every deep link into the app 404s on reload rather than on navigation, which
	// is the kind of defect that survives testing and appears in production.
	//
	// GET only: a POST to an unknown path is a client error and should say so
	// rather than receive html.
	server.Router.PathPrefix(appAssetPrefix).
		Handler(appHandler(appAssetPrefix, *ideWebDir)).
		Methods("GET")

	// Get the secret rotation version from db
	server.LastSecretRotation, err = server.GetLastSecretRotation()
	if err != nil {
		return fmt.Errorf("while getting last rotation from database: %v", err)
	}

	// Start the pending tasks soon after the pipeline hold is released
	// (api_pipeline_hold.go); nothing in dev mode or without a hold.
	server.watchPipelineHold()

	if server.refusedLogins != nil {
		// A rotated database password refuses the connections the pool opens
		// until the secrets are reloaded, so a refusal runs the check now
		// rather than at the hour (since 2026-12-24).
		go server.refusedLogins.run(context.Background(), func() {
			log.Println("The database refused the password of a new connection, checking if the secrets have rotated")
			server.checkSecretRotation(server.SecretsRotated)
		})
	}

	// Start a background tasks to identify timed out and pending tasks and watch for secret rotation
	if !globalDevMode {
		go func() {
			for {
				time.Sleep(1 * time.Hour)

				// Check if the secrets have rotated
				server.checkSecretRotation(server.SecretsRotated)

				// Start pending task and check for timeouts
				err := datatable.NewDataTableContext(server.dbpool, false, false, nil, nil).StartPendingTasks()
				if err != nil {
					log.Println("Warning: while StartPendingTasks:", err)
					server.report(reportedevent.SeverityWarning, reportedevent.PendingTasksNotStarted,
						map[string]any{"error": err.Error(), "trigger": "hourly"},
						"the hourly start of the pending pipelines failed; the next status update or hour tries again: %v", err)
					err = nil
				}

				// The user deletions a run kept waiting, or that an earlier trigger
				// left queued at its deadline.
				server.runUserDeletions()
			}
		}()
	}

	log.Println("Listening to address ", serverAddr)
	// Configure the HTTP server with explicit timeouts to mitigate slow-client
	// (Slowloris) denial-of-service attacks (CWE-676 / OWASP Security Misconfiguration).
	httpServer := &http.Server{
		Addr:              serverAddr,
		Handler:           server.Router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      datatable.ApiServerWriteTimeout, // the query tool's statement timeout ends 10 s before it
		IdleTimeout:       120 * time.Second,
	}
	if *usingSshTunnel {
		return httpServer.ListenAndServe()
	} else {
		err = GenerateCert()
		if err != nil {
			err = fmt.Errorf("while calling GenerateCert: %v", err)
			log.Println(err)
			return err
		}
		return httpServer.ListenAndServeTLS("cert.pem", "key.pem")
	}
}

var hbaErrCount int

// checkSecretRotation reloads the secrets with reload when they rotated since
// the last reload. The rotation is taken as seen only once reload succeeds, so
// a failed reload is reported (secret_rotation_failed) and tried again at the
// next check rather than never.
//
// It runs every hour, and at once when the database refuses a login; one check
// runs at a time, so that the two do not both reload.
func (server *Server) checkSecretRotation(reload func() error) {
	server.checkingRotation.Lock()
	defer server.checkingRotation.Unlock()
	hbaErrCount = 0
	tm, err := server.GetLastSecretRotation()
	if err != nil {
		log.Println("Warning: while getting last time the secret were rotated from db:", err)
	}
	if tm == nil || (server.LastSecretRotation != nil && !tm.After(*server.LastSecretRotation)) {
		return
	}
	if err = reload(); err != nil {
		log.Println("Warning: while SecretsRotated:", err)
		server.report(reportedevent.SeverityError, reportedevent.SecretRotationFailed,
			map[string]any{"error": err.Error(), "rotated_at": tm.UTC().Format(time.RFC3339)},
			"the secrets rotated at %s and this apiserver task did not reload them; it tries again "+
				"within the hour: %v", tm.UTC().Format(time.RFC3339), err)
		return
	}
	server.LastSecretRotation = tm
}

// reloadForSignIn reloads the secrets when a sign-in meets a rotated database
// password, whether or not the rotation is recorded, and takes the rotation as
// seen, so that the check the same refusal asks for (refusedLogins) does not
// replace the pool again while the sign-in uses it.
func (server *Server) reloadForSignIn() error {
	server.checkingRotation.Lock()
	defer server.checkingRotation.Unlock()
	if err := server.SecretsRotated(); err != nil {
		return err
	}
	if tm, err := server.GetLastSecretRotation(); err == nil && tm != nil {
		server.LastSecretRotation = tm
	}
	return nil
}

func (server *Server) GetLastSecretRotation() (tm *time.Time, err error) {
	var sqltm sql.NullTime
	err = server.dbpool.QueryRow(context.Background(), "SELECT MAX(last_update) FROM jetsapi.secret_rotation").Scan(&sqltm)
	if err != nil {
		switch {
		case strings.Contains(err.Error(), "password authentication failed"):
			now := time.Now()
			return &now, nil
		case !errors.Is(err, pgx.ErrNoRows):
			if strings.Contains(err.Error(), "no pg_hba.conf entry for host") {
				if hbaErrCount > 10 {
					log.Fatalf("Too many 'no pg_hba.conf entry for host' errors, bailing out. Cause: %v", err)
				}
				err = fmt.Errorf("while querying last_update from secret_rotation table: %v", err)
				log.Println(err)
				hbaErrCount++
				err2 := GenerateCert()
				if err2 != nil {
					err = fmt.Errorf("while GenerateCert to fix: >%s< got: %s", err, err2)
					log.Println(err)
					return nil, err
				}
				// Reset the db connection with the database secret's current
				// value (reopenPool): the new pool before the old is closed,
				// the runbook executor and the restricted logins with it
				// (replacePool).
				if err = server.reopenPool(); err != nil {
					err = fmt.Errorf("while re-opening db connection in GetLastSecretRotation: %v", err)
					log.Println(err)
					return nil, err
				}
				return server.GetLastSecretRotation()
			}
			return nil, fmt.Errorf("while querying last_update from secret_rotation table: %v", err)
		default:
			return nil, nil
		}
	}
	if sqltm.Valid {
		return &sqltm.Time, nil
	}
	return nil, nil
}
