package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/dblogin"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/migratedb"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/jackc/pgx/v5/pgxpool"
)

// cmd tool to manage db schema

// Env variable:
// JETS_BUCKET
// JETS_DSN_JSON_VALUE
// JETS_DSN_SECRET
// JETS_DSN_URI_VALUE
// JETS_REGION (needed only to read JETS_DSN_SECRET)
// JETS_SCHEMA_FILE (default: jets_schema.json)
// JETS_INIT_DB_SCRIPT path to jets_init_db.sql files (not workspace specific)
// JETSTORE_DEV_MODE when set, a workspace with no build/tables.json skips the domain tables (readTableMap)
// WORKSPACE Workspace currently in use
// WORKSPACES_HOME Home dir of workspaces
var dropExisting = flag.Bool("drop", false, "drop existing domain table (ALL DOMAIN TABLE CONTENT WILL BE LOST)")
var usingSshTunnel = flag.Bool("usingSshTunnel", false, "Connect  to DB using ssh tunnel (expecting the ssh open)")
var clients = flag.String("clients", "", "list of clients to load config, alternate to -initWorkspaceDb")
var migrateDb = flag.Bool("migrateDb", false, "migrate JetStore system table to latest version (default: false)")
var initWorkspaceDb = flag.Bool("initWorkspaceDb", false, "initialize the jetsapi database with all client-specific scripts, not the base ones: pair it with -initBaseWorkspaceDb (default: false)")
var initBaseWorkspaceDb = flag.Bool("initBaseWorkspaceDb", false, "initialize the jetsapi database, base init only: jets_init_db.sql, base__workspace_init_db.sql and the installed asset packages' process_config scripts (default: false)")
var dsn, dsnJson, jetsDbInitPath, jetsDbInitScriptPath, awsRegion, awsDsnSecret string
var dbPoolSize int = 5
var workspaceHome, wprefix string

func init() {
	workspaceHome = os.Getenv("WORKSPACES_HOME")
	wprefix = os.Getenv("WORKSPACE")
	dsnJson = os.Getenv("JETS_DSN_JSON_VALUE")
	dsn = os.Getenv("JETS_DSN_URI_VALUE")
	awsDsnSecret = os.Getenv("JETS_DSN_SECRET")
	awsRegion = os.Getenv("JETS_REGION")
	jetsDbInitScriptPath = os.Getenv("JETS_INIT_DB_SCRIPT")
	jetsDbInitPath = fmt.Sprintf("%s/%s/process_config", workspaceHome, wprefix)
}

// Main function
func doJob() error {
	var err error
	dbpool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	defer dbpool.Close()

	// JetStore system table migration.
	//
	// The apiserver runs this same function before it compiles the workspace
	// (`checkSystemTablesVersion`, `jets/apiserver/server.go`), because the stage
	// at the bottom of this function reads build/tables.json and so cannot run
	// until the compile has written it. Reaching here on a release bump is
	// therefore a second, idempotent pass rather than a second migration.
	if *migrateDb {
		log.Println("Migrating jetsapi system tables to latest schema")
		err = migratedb.MigrateSystemTables(context.Background(), dbpool)
		if err != nil {
			return err
		}
		// A table the migration added took the default privileges, which open
		// it to the IDE login; this closes the security tables again and
		// withholds a new secret column, as the apiserver does at its start.
		if err = dblogin.Ensure(context.Background(), dbpool); err != nil {
			return err
		}
	}

	// The workspace's own init scripts run on the IDE login (package dblogin),
	// which may write every jetsapi table but the security tables (users, roles,
	// role_capability, secret_rotation). A workspace is edited from the IDE and
	// compiled from it, so its scripts get no more than the Query Tool does.
	// JetStore's own scripts (jets_init_db.sql, the release scripts) stay on
	// dbpool: they are what seeds the roles. Opened on first use, after the
	// migration, so the grants cover the tables it added.
	var wsPool *pgxpool.Pool
	defer func() {
		if wsPool != nil {
			wsPool.Close()
		}
	}()
	workspacePool := func() (*pgxpool.Pool, error) {
		if wsPool != nil {
			return wsPool, nil
		}
		if err := dblogin.Ensure(context.Background(), dbpool); err != nil {
			return nil, err
		}
		p, err := dblogin.Open(context.Background(), dbpool, dblogin.IDE, 2)
		if err != nil {
			return nil, err
		}
		wsPool = p
		return p, nil
	}

	// Perform the base workspace initialozation, which since 2026-12-03 runs
	// the installed asset packages' registry scripts too; loadedByBase names
	// them, so that the client scripts below do not run one twice.
	var loadedByBase map[string]bool
	if *initBaseWorkspaceDb {
		log.Println("Initialize jetsapi database using base initalization script only")
		ws, err := workspacePool()
		if err != nil {
			return err
		}
		loadedByBase, err = InitializeBaseJetsapiDb(dbpool, ws, &jetsDbInitPath)
		if err != nil {
			return err
		}
	}

	// Initialize jetsapi database with all client-specific initalization only
	if *initWorkspaceDb {
		log.Println("Initialize jetsapi database with all client-specific initalization only")
		ws, err := workspacePool()
		if err != nil {
			return err
		}
		err = InitializeJetsapiDb(ws, &jetsDbInitPath, loadedByBase)
		if err != nil {
			return err
		}
	}
	if len(*clients) > 0 {
		log.Println("Initialize jetsapi database with workspace-specific initalization for clients", *clients)
		ws, err := workspacePool()
		if err != nil {
			return err
		}
		err = InitializeJetsapiDb4Clients(ws, &jetsDbInitPath, clients, loadedByBase)
		if err != nil {
			return err
		}
	}

	if *migrateDb {
		log.Println("Applying release-specific update db scripts")
		err = UpdateScripts(dbpool)
		if err != nil {
			return err
		}
	}

	// Domain tables.
	//
	// **This stage is unconditional and it is what makes the whole binary
	// downstream of the workspace compile**: build/tables.json is written by the
	// compile (`compileWorkspaceV2`,
	// `jets/workspace/compile_workspace_v2.go`) and is gitignored in every
	// workspace, so there is no flag combination under which update_db can be run
	// before one. (Since 2026-11-14 JETSTORE_DEV_MODE, a workstation setting, is
	// the exception: a missing file skips this stage, see readTableMap.) That is
	// why the system half was lifted into jets/migratedb rather than reached here
	// with a new flag.
	log.Println("-- Create / Update JetStore Domain Tables")
	fpath := fmt.Sprintf("%s/%s/build/tables.json", workspaceHome, wprefix)
	_, devMode := os.LookupEnv("JETSTORE_DEV_MODE")
	tableMap, compiled, err := readTableMap(fpath, devMode)
	if err != nil {
		log.Println(err)
		return err
	}
	if !compiled {
		return nil
	}
	tableSpecs, err := workspace.DomainTableDefinitions(dbpool, tableMap)
	if err != nil {
		return fmt.Errorf("while loading table definition from workspace compiled rule files: %v", err)
	}

	// process tables
	for tableName, tableSpec := range tableSpecs {
		log.Println("-- Processing table", tableName)
		err = tableSpec.UpdateDomainTableSchema(dbpool, *dropExisting)
		if err != nil {
			return fmt.Errorf("while updating table schema for table %s: %v", tableName, err)
		}
	}

	return nil
}

// readTableMap reads the compiled workspace's table definitions,
// build/tables.json.
//
// **In dev mode a missing file is not an error**: compiled is false, and it
// logs that the domain tables are left as they are. A workstation's apiserver does not
// compile the workspace at its start, so Load Client Config, or update_db run
// by hand to set up a database, reached this stage with no compiled workspace
// and update_db failed with a panic after doing everything else it was asked.
// Out of dev mode, which is every deployment, a missing file is the error it
// always was: there the compile runs first, and a missing file means it did not.
func readTableMap(fpath string, devMode bool) (tableMap map[string]*rete.TableNode, compiled bool, err error) {
	log.Println("Reading JetStore tables definitions from:", fpath)
	file, err := os.ReadFile(fpath)
	if err != nil {
		if devMode && errors.Is(err, fs.ErrNotExist) {
			log.Printf("dev mode: %s does not exist, so no workspace is compiled; "+
				"the domain tables are not created or updated (compile the workspace to create them)", fpath)
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("while reading table.json json file:%v", err)
	}
	tableMap = make(map[string]*rete.TableNode)
	if err = json.Unmarshal(file, &tableMap); err != nil {
		return nil, false, fmt.Errorf("while unmarshaling tables.json (update_db):%v", err)
	}
	return tableMap, true, nil
}

// dsnSources are the places update_db may take its connection string from, in
// the order it tries them.
type dsnSources struct {
	dsn            string // JETS_DSN_URI_VALUE
	dsnJson        string // JETS_DSN_JSON_VALUE
	awsDsnSecret   string // JETS_DSN_SECRET
	awsRegion      string // JETS_REGION
	usingSshTunnel bool
	poolSize       int
}

// resolveDsn returns the connection string and the argument errors met on the
// way. The region is needed only to read the secret from AWS: a DSN given
// directly, as JETS_DSN_URI_VALUE or JETS_DSN_JSON_VALUE, needs no region, so
// a local run against a scratch database does not have to invent one.
func resolveDsn(src dsnSources,
	fromJson func(string, bool, int) (string, error),
	fromSecret func(string, bool, int) (string, error)) (string, []string) {

	var errMsg []string
	dsn := src.dsn
	if dsn == "" && src.dsnJson != "" {
		var err error
		dsn, err = fromJson(src.dsnJson, src.usingSshTunnel, src.poolSize)
		if err != nil {
			log.Printf("while calling GetDsnFromJson: %v", err)
			dsn = ""
		}
	}
	if dsn == "" {
		// Get the dsn from the aws secret, which needs the region
		if src.awsRegion == "" {
			errMsg = append(errMsg,
				"aws region (JETS_REGION) must be provided to read the dsn from JETS_DSN_SECRET; "+
					"or provide JETS_DSN_URI_VALUE or JETS_DSN_JSON_VALUE.")
		} else {
			var err error
			dsn, err = fromSecret(src.awsDsnSecret, src.usingSshTunnel, src.poolSize)
			if err != nil {
				errMsg = append(errMsg, fmt.Sprintf("while getting dsn from JETS_DSN_SECRET: %v", err))
			}
		}
	}
	if dsn == "" {
		errMsg = append(errMsg, "Connection string must be provided via env var")
	}
	return dsn, errMsg
}

func main() {
	utils.UseJetStoreLogger()
	log.Println("CMD LINE ARGS:", os.Args[1:])
	flag.Parse()

	// validate command line arguments
	var err error
	var errMsg []string
	dsn, errMsg = resolveDsn(dsnSources{
		dsn:            dsn,
		dsnJson:        dsnJson,
		awsDsnSecret:   awsDsnSecret,
		awsRegion:      awsRegion,
		usingSshTunnel: *usingSshTunnel,
		poolSize:       dbPoolSize,
	}, awsi.GetDsnFromJson, awsi.GetDsnFromSecret)
	hasErr := len(errMsg) > 0
	if os.Getenv("WORKSPACES_HOME") == "" || os.Getenv("WORKSPACE") == "" {
		hasErr = true
		errMsg = append(errMsg, "Workspace env WORKSPACES_HOME & WORKSPACE must be provided")
	}
	if *initWorkspaceDb && len(*clients) > 0 {
		hasErr = true
		errMsg = append(errMsg, "Cannot provide both -initWorkspaceDb and -clients, both are provided.")
	}
	log.Println("Here's what we got:")
	log.Println("   -awsDsnSecret:", awsDsnSecret)
	log.Println("   -dbPoolSize:", dbPoolSize)
	log.Println("   -usingSshTunnel:", *usingSshTunnel)
	log.Println("   -dsn len:", len(dsn))
	log.Println("   -jetsDbInitPath:", jetsDbInitPath)
	log.Println("   -migrateDb:", *migrateDb)
	log.Println("   -drop:", *dropExisting)
	log.Println("   -initWorkspaceDb:", *initWorkspaceDb)
	log.Println("   -initBaseWorkspaceDb:", *initBaseWorkspaceDb)
	log.Println("   -clients:", *clients)
	log.Println("ENV WORKSPACES_HOME:", os.Getenv("WORKSPACES_HOME"))
	log.Println("ENV WORKSPACE:", os.Getenv("WORKSPACE"))
	if *dropExisting {
		log.Println("WARNING Domain Tables will be dropped and recreated.")
	}
	if hasErr {
		log.Println("Got errors:")
		for _, msg := range errMsg {
			log.Println("**", msg)
		}
		log.Panic(errMsg)
	}
	//let's do it
	err = doJob()
	if err != nil {
		log.Panic(err)
	}
}
