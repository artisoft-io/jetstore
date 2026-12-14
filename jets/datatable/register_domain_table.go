package datatable

// This file contains the postgresql schema adaptor
// for creating domain table and their extensions

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Register Domain Table with input_registry
func (ca *StatusUpdate) RegisterDomainTables() error {
	// Register the domain tables - get the list of them from process_config table
	// Get the client & source_period_key from pipeline_execution_status table
	outTables := make([]string, 0)
	var client string
	var userEmail string
	var sessionId string
	var sourcePeriodKey int
	var err error
	_, globalDevMode := os.LookupEnv("JETSTORE_DEV_MODE")

	var mainInputFileKey string
	// The run's pipeline and process are joined to it, not with it, so that a
	// run naming a pipeline that no longer exists, or a pipeline naming a
	// process that does not, is reported as such rather than as no row.
	var pipelineConfigKey int
	var pipelineName, processName *string
	var tables []string
	err = ca.Dbpool.QueryRow(context.Background(),
		`SELECT pe.client, COALESCE(pc.output_tables, '{}'), pe.main_input_file_key, pe.session_id, pe.source_period_key, pe.user_email,
			pe.pipeline_config_key, plnc.process_name, pc.process_name
		FROM jetsapi.pipeline_execution_status pe
		LEFT JOIN jetsapi.pipeline_config plnc ON plnc.key = pe.pipeline_config_key
		LEFT JOIN jetsapi.process_config pc ON pc.process_name = plnc.process_name
		WHERE pe.key = $1`,
		ca.PeKey).Scan(&client, &tables, &mainInputFileKey, &sessionId, &sourcePeriodKey, &userEmail,
		&pipelineConfigKey, &pipelineName, &processName)
	switch {
	case err != nil:
		return fmt.Errorf("while getting output_tables from process config for run %d: %v", ca.PeKey, err)
	case pipelineName == nil:
		return fmt.Errorf("error: run %d of session %s names pipeline configuration %d, which no longer exists: "+
			"its domain tables are not registered", ca.PeKey, sessionId, pipelineConfigKey)
	case processName == nil:
		return fmt.Errorf("error: run %d of session %s: the process %s of its pipeline configuration %d does not exist: "+
			"its domain tables are not registered", ca.PeKey, sessionId, *pipelineName, pipelineConfigKey)
	}
	outTables = tables
	log.Printf("Registring Domain Tables with sessionId '%s' and sourcePeriodKey %d", sessionId, sourcePeriodKey)

	// Get the source period details
	sourcePeriod, err := LoadSourcePeriod(ca.Dbpool, sourcePeriodKey)
	if err != nil {
		return fmt.Errorf("while getting sourcePeriodKey from source_period: %v", err)
	}

	// Make a Domain Table "file_key"
	prefix := os.Getenv("JETS_s3_INPUT_PREFIX")

	// Register the domain tables
	ctx := NewDataTableContext(ca.Dbpool, globalDevMode, ca.UsingSshTunnel, nil, nil)
	token, err := user.CreateToken(userEmail)
	if err != nil {
		return fmt.Errorf("error creating jwt token: %v", err)
	}
	// fmt.Println("***@@@** Created token for user", userEmail, "token:", token)
	// fmt.Println("***@@@** Registrying outTables:", outTables, "from file key", mainInputFileKey)
	for i := range outTables {
		// Get the ObjectTypes associated with Domain Table from domain_keys_registry
		objectTypes, _, err := workspace.GetDomainKeysInfo(ca.Dbpool, outTables[i])
		if err != nil {
			return fmt.Errorf("while calling GetDomainKeysInfo for table %s: %v", outTables[i], err)
		}
		// fmt.Println("***@@@** Registrying for outTable:", outTables[i], "registring object_types:", *objectTypes)
		var domainTableFileKey string
		if len(mainInputFileKey) > 0 {
			domainTableFileKey = mainInputFileKey
		} else {
			domainTableFileKey = fmt.Sprintf("%s/client=%s/year=%d/month=%d/day=%d/%s",
				prefix, client, sourcePeriod.Year, sourcePeriod.Month, sourcePeriod.Day, outTables[i])
		}
		for j := range *objectTypes {
			var inputRegistryKey int
			// Register domain_table and session in input_registry
			// A row the session already registered is left as it is (a status
			// update run again); any other error fails the registration, and
			// with it the status update (CoordinateWork).
			stmt := `INSERT INTO jetsapi.input_registry 
			(client, object_type, file_key, table_name, source_type, session_id, source_period_key, user_email)
			VALUES ($1, $2, $3, $4, 'domain_table', $5, $6, $7)
			ON CONFLICT DO NOTHING
			RETURNING key`
			err = ca.Dbpool.QueryRow(context.Background(), stmt,
				client, (*objectTypes)[j], domainTableFileKey, outTables[i], sessionId, sourcePeriodKey, userEmail).Scan(&inputRegistryKey)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				log.Printf("%s output table %s, object type %s, is already registered in input_registry",
					sessionId, outTables[i], (*objectTypes)[j])
			case err != nil:
				return fmt.Errorf("while registering output table %s, object type %s, of session %s in input_registry: %v",
					outTables[i], (*objectTypes)[j], sessionId, err)
			default:
				// Check if automated processes are ready to start
				// log.Println("*** Register Domain Table w/ inputRegistryKey:", inputRegistryKey, "object_type", (*objectTypes)[j])
				err = ctx.StartPipelinesForInputRegistryV2(inputRegistryKey, sourcePeriodKey, sessionId, client, (*objectTypes)[j],
					domainTableFileKey, token)
				if err != nil {
					log.Println("while calling StartPipelinesForInputRegistryV2 (ignored):", err)
				}
			}
		}
	}

	return nil
}

// Register File Input Source in input_registry table.
// This is used by the Jets_Loader process to register the input files.
func (ca *StatusUpdate) RegisterFileInputSource() error {
	// Get key information from cpipes env
	env := ca.CpipesEnv
	if env == nil {
		return fmt.Errorf("cpipes env is nil in RegisterFileInputSource")
	}
	var client any = env["$CLIENT"]
	var org any = env["$ORG"]
	var objType any = env["$OBJECT_TYPE"]
	var originSessionId any = env["$ORIGIN_SESSIONID"]
	var originDomainKeys any = env["$ORIGIN_DOMAIN_KEYS"]
	var fileKey any = ca.FileKey
	var sourcePeriodKey any = env["$ORIGIN_SOURCE_PERIOD_KEY"]
	var tableName any = env["${STAGING_TABLE_NAME}"]
	var sessionId any = env["$SESSIONID"]
	var originSchemaProviderJson any = env["$ORIGIN_SCHEMA_PROVIDER_JSON"]
	var err error

	if originSchemaProviderJson == nil {
		originSchemaProviderJson = ""
	}
	log.Printf("Registering file input source in input_registry: client=%s, org=%s, object_type=%s, file_key=%s, source_period_key=%v, table_name=%s, session_id=%s",
		client, org, objType, fileKey, sourcePeriodKey, tableName, originSessionId)

	if client == nil || org == nil || objType == nil || originSessionId == nil || sourcePeriodKey == nil || tableName == nil {
		return fmt.Errorf("missing required cpipes env variables amongst" +
			" $CLIENT, $ORG, $OBJECT_TYPE, $ORIGIN_SESSIONID, $ORIGIN_DOMAIN_KEYS, $ORIGIN_SOURCE_PERIOD_KEY, ${STAGING_TABLE_NAME}" +
			" to register file input source")
	}

	// Create DataTableContext and check if any pending process can start (since this is skipped in update_status.go for Jets_Loader))
	// Check for pending tasks ready to start
	ctx := NewDataTableContext(ca.Dbpool, ca.UsingSshTunnel, ca.UsingSshTunnel, nil, nil)
	// token, err := user.CreateToken("system")
	// if err != nil {
	// 	return fmt.Errorf("error creating jwt token for system user: %v", err)
	// }

	err = ctx.StartPendingTasks()
	if err != nil {
		ca.reportWarning(fmt.Sprint(sessionId), reportedevent.PendingTasksNotStarted,
			fmt.Sprintf("while starting pending task in RegisterFileInputSource: %v", err), nil)
		err = nil
	}

	// Insert into input_registry
	stmt := `INSERT INTO jetsapi.input_registry 
		(client, org, object_type, file_key, source_period_key, table_name, source_type, session_id,
		user_email, schema_provider_json) 
		VALUES ($1, $2, $3, $4, $5, $6, 'file', $7, 'system', $8) 
		RETURNING key`
	domainKeys, err := originDomainKeysOf(originDomainKeys, objType)
	if err != nil {
		log.Println(err)
		return err
	}
	for _, domainKey := range domainKeys {
		var inputRegistryKey int
		if domainKey == "jets:hashing_override" {
			// skip this special domain key
			continue
		}
		log.Println("Write to input_registry for cpipes input files object type (aka domain_key):", domainKey, "client:", client, "org:", org, "session_id (originSessionId):", originSessionId)
		err = ca.Dbpool.QueryRow(context.Background(), stmt,
			client, org, domainKey, fileKey, sourcePeriodKey, tableName, originSessionId, originSchemaProviderJson).Scan(&inputRegistryKey)
		if err != nil {
			err = fmt.Errorf("error registrying inserting in jetsapi.input_registry table with session_id %v: %v", originSessionId, err)
			log.Println(err)
			return err
		}
		log.Println("Registered input_registry entry with key:", inputRegistryKey, "for file_key:", fileKey, "and domain_key:", domainKey)
		// No need to check for any process that are ready to kick off since we're loading thew file of an existing input_registry entry
		//*TODO remove this block
		// err = ctx.StartPipelinesForInputRegistryV2(inputRegistryKey, sourcePeriodKey.(int), originSessionId.(string),
		// 	client.(string), domainKey, fileKey.(string), token)
		// if err != nil {
		// 	err = fmt.Errorf("while calling StartPipelinesForInputRegistryV2: %v", err)
		// 	return err
		// }
	}

	// Register the origin session in session_registry. The rows above, the
	// input_loader_status row and the loaded staging rows all carry it, and the
	// loader run registers only a session of its own, so without this the origin
	// session is seen by no retention purge. RegisterFileKeys does the
	// same for an automated file, but its error is not ignored here: a load whose
	// session cannot be registered fails the status update, as a failed
	// input_registry insert does.
	err = registerOriginSession(ca.Dbpool, client, originSessionId, sourcePeriodKey)
	if err != nil {
		err = fmt.Errorf("while registering origin session %v in jetsapi.session_registry: %v", originSessionId, err)
		log.Println(err)
		return err
	}
	return nil
}

// originDomainKeysOf returns the domain keys a loaded file is registered under:
// $ORIGIN_DOMAIN_KEYS, the source_config.domain_keys startLoader read, or the
// file's object type when there are none.
//
// In process (dev mode) the value is the []string startLoader put in the env.
// Through the state machine the status-update lambda receives the env decoded
// from JSON, so it is a []any of strings. Only []string was accepted,
// so on the cluster every load fell back to the object type alone and a source
// with several domain keys was registered under one of them. A nil, empty or
// otherwise typed value falls back as before; a list holding a non-string is an
// error, as is a fallback with no string object type, rather than a panic.
func originDomainKeysOf(originDomainKeys, objType any) ([]string, error) {
	var domainKeys []string
	switch v := originDomainKeys.(type) {
	case nil:
	case []string:
		domainKeys = v
	case []any:
		domainKeys = make([]string, 0, len(v))
		for i, e := range v {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("$ORIGIN_DOMAIN_KEYS[%d] is a %T, expecting a string", i, e)
			}
			domainKeys = append(domainKeys, s)
		}
	default:
		// Any other type fell back to the object type before the domain keys fix, and still
		// does: only the JSON-decoded list was a known producer's value.
		log.Printf("Warning: $ORIGIN_DOMAIN_KEYS is a %T, expecting a list of strings; using $OBJECT_TYPE", originDomainKeys)
	}
	if len(domainKeys) > 0 {
		return domainKeys, nil
	}
	s, ok := objType.(string)
	if !ok {
		return nil, fmt.Errorf("$OBJECT_TYPE is a %T, expecting a string", objType)
	}
	return []string{s}, nil
}

// registerOriginSession registers a loaded file's origin session with source
// type file. The cpipes env values arrive as any: in-process they carry their Go
// types, and through the state machine they are decoded from JSON, so the source
// period key is then a float64.
func registerOriginSession(dbpool *pgxpool.Pool, client, originSessionId, sourcePeriodKey any) error {
	clientStr, ok := client.(string)
	if !ok {
		return fmt.Errorf("$CLIENT is a %T, expecting a string", client)
	}
	var sessionId string
	switch v := originSessionId.(type) {
	case string:
		sessionId = v
	default:
		n, err := utils.ToInt(v)
		if err != nil {
			return fmt.Errorf("$ORIGIN_SESSIONID: %v", err)
		}
		sessionId = strconv.Itoa(n)
	}
	periodKey, err := utils.ToInt(sourcePeriodKey)
	if err != nil {
		return fmt.Errorf("$ORIGIN_SOURCE_PERIOD_KEY: %v", err)
	}
	return schema.RegisterSession(dbpool, "file", clientStr, sessionId, periodKey)
}

// Register db_table Input Source in input_registry table.
// This is used by pipelines to rely on db_table input sources,
// generally for executing reports.
func (ca *StatusUpdate) RegisterDbTableInputSource(schemaProviderJson string) error {
	// Get key information from cpipes env
	env := ca.CpipesEnv
	if env == nil {
		return fmt.Errorf("cpipes env is nil in RegisterDbTableInputSource")
	}
	var client any = env["$CLIENT"]
	var org any = env["$ORG"]
	var objType any = env["${DB_TABLE_OBJ_TYPE}"]
	var fileKey any = ca.FileKey
	var year any = env["$YEAR"]
	var month any = env["$MONTH"]
	var day any = env["$DAY"]
	var tableName any = env["${TABLE_NAME}"]
	var sessionId any = env["$SESSIONID"]
	var sourcePeriodKey int
	var err error

	log.Printf("Registering db_table input source in input_registry: client=%s, org=%s, object_type=%s, file_key=%s, "+
		"year=%v, month=%v, day=%v, table_name=%s, session_id=%s",
		client, org, objType, fileKey, year, month, day, tableName, sessionId)

	if client == nil || org == nil || objType == nil || sessionId == nil ||
		year == nil || month == nil || day == nil || tableName == nil {
		return fmt.Errorf("missing required cpipes env variables amongst" +
			" $CLIENT, $ORG, ${DB_TABLE_OBJ_TYPE}, $SESSIONID, $YEAR, $MONTH, $DAY, ${STAGING_TABLE_NAME}" +
			" to register db_table input source")
	}

	// Insert into input_registry
	var inputRegistryKey int
	// Register db_table and session in input_registry
	stmt := `WITH sp AS (
			SELECT key FROM jetsapi.source_period WHERE year = $1 AND month = $2 AND day = $3
		), e AS(
			INSERT INTO jetsapi.input_registry 
				(client, org, object_type, file_key, table_name, source_type, session_id, source_period_key, user_email, schema_provider_json)	
				(SELECT $4, $5, $6, $7, $8, 'db_table', $9, sp.key, 'system', $10 FROM sp)
				ON CONFLICT DO NOTHING
				RETURNING key
		)
		SELECT *, (select key from sp) FROM e`
	err = ca.Dbpool.QueryRow(context.Background(), stmt,
		year, month, day, client, org, objType, fileKey, tableName, sessionId, schemaProviderJson).Scan(&inputRegistryKey, &sourcePeriodKey)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Nothing inserted: the row is already registered (a status update
		// run again), or the run's day has no source period.
		var periods int
		err = ca.Dbpool.QueryRow(context.Background(),
			"SELECT count(*) FROM jetsapi.source_period WHERE year = $1 AND month = $2 AND day = $3",
			year, month, day).Scan(&periods)
		if err != nil {
			return fmt.Errorf("while reading the source period of db_table %v of session %v: %v", tableName, sessionId, err)
		}
		if periods == 0 {
			return fmt.Errorf("error: db_table %v of session %v is not registered in input_registry: no source period "+
				"for year %v, month %v, day %v", tableName, sessionId, year, month, day)
		}
		log.Printf("%v db_table %v, object type %v, is already registered in input_registry", sessionId, tableName, objType)
	case err != nil:
		return fmt.Errorf("while registering db_table %v, object type %v, of session %v in input_registry: %v",
			tableName, objType, sessionId, err)
	default:
		log.Println("Registered input_registry entry for db_table with key:", inputRegistryKey, "for file_key:", fileKey, "and domain_key:", objType)
		// Check if automated processes are ready to start
		// log.Println("*** Register Domain Table w/ inputRegistryKey:", inputRegistryKey, "object_type", (*objectTypes)[j])
		ctx := NewDataTableContext(ca.Dbpool, ca.UsingSshTunnel, ca.UsingSshTunnel, nil, nil)
		token, err := user.CreateToken("system")
		if err != nil {
			return fmt.Errorf("error creating jwt token: %v", err)
		}
		// Through startPipelinesForInputRegistry, as RegisterFileKeys starts
		// its pipelines, so a test can see the chained run this starts.
		err = startPipelinesForInputRegistry(ctx, inputRegistryKey, sourcePeriodKey, sessionId.(string), client.(string),
			objType.(string), fileKey.(string), token, false)
		if err != nil {
			log.Println("WARNING while calling StartPipelinesForInputRegistryV2 (ignored):", err)
		}
	}

	return nil
}
