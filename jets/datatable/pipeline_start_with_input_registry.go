package datatable

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Start process based on matching criteria:
//   - find pipelines that are ready to start with the input_registry key.
//   - Pipeline must have automated flag on
//
// Note: the argument inputSessionId is the inputRegistryKey sessionId
func (ctx *DataTableContext) StartPipelinesForInputRegistryV2(inputRegistryKey, sourcePeriodKey int,
	inputSessionId, client, objectType, fileKey, token string) error {
	return ctx.startPipelinesForInputRegistryV2(inputRegistryKey, sourcePeriodKey, inputSessionId,
		client, objectType, fileKey, token, false)
}

// pipelineStartedFor reports whether pipeline config pcKey already has a run that
// takes input_registry row irKey, as its main input or a merged one.
func pipelineStartedFor(dbpool *pgxpool.Pool, pcKey, irKey int) (bool, error) {
	var started bool
	err := dbpool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM jetsapi.pipeline_execution_status
		  WHERE pipeline_config_key = $1
		    AND (main_input_registry_key = $2 OR $2 = ANY(merged_input_registry_keys)))`,
		pcKey, irKey).Scan(&started)
	return started, err
}

// startPipelinesForInputRegistryV2 is StartPipelinesForInputRegistryV2. With
// skipStarted, a pipeline that already has a run taking inputRegistryKey is not
// started again: the registration is being resumed, and the invocation that left
// it unfinished started that run.
//
// **Each pipeline is started on its own.** One that does not start (its process
// refused, as a state machine JetStore does not have; a database error; a state
// machine that did not start after its run was inserted) is logged, naming the
// pipeline, and the others are still started. The error returned names every
// pipeline that did not start, nil when all did. Until 2026-12-20 the runs were
// inserted by one InsertRows call, which stopped at the first row that failed,
// so a pipeline that did not start left every pipeline after it with no run,
// and the error named the first alone. No pipeline a registration starts
// depends on another it starts: each reads inputs already registered, a run's
// outputs start the pipelines that read them when the run registers them
// (RegisterDomainTables), and getPipelineConfig gave no order before it was
// ordered by key, on the same day, for the log and the tests.
func (ctx *DataTableContext) startPipelinesForInputRegistryV2(inputRegistryKey, sourcePeriodKey int,
	inputSessionId, client, objectType, fileKey, token string, skipStarted bool) error {

	log.Printf("%s StartPipelinesForInputRegistryV2 called with inputRegistryKey %d", inputSessionId, inputRegistryKey)

	processInputKeys, err := getProcessInputKeys(ctx.Dbpool, inputRegistryKey)
	if err != nil {
		return fmt.Errorf("while getProcessInputKeys for inputRegistryKey = %d: %v", inputRegistryKey, err)
	}
	if len(processInputKeys) == 0 {
		logNoProcessInput(ctx.Dbpool, inputRegistryKey, inputSessionId, objectType, fileKey)
		return nil
	}

	pipelinesConfig, err := getPipelineConfig(ctx.Dbpool, processInputKeys)
	if err != nil {
		return fmt.Errorf("while getPipelineConfig for processInputKeys in %v: %v", processInputKeys, err)
	}
	if len(pipelinesConfig) == 0 {
		log.Printf("WARNING %s no pipeline started for file_key %q (input_registry %d, client %q, domain key %q): "+
			"process_input %v match it, but no pipeline_config with automated = 1 takes them as its main or merged input",
			inputSessionId, fileKey, inputRegistryKey, client, objectType, processInputKeys)
		return nil
	}

	payload := make([]map[string]any, 0)
	// The pipelines that did not start, each with its reason.
	var failures []error
	notStarted := func(pcKey int, processName string, err error) {
		err = fmt.Errorf("pipeline config %d (%s) did not start: %w", pcKey, processName, err)
		log.Printf("WARNING %s for input_registry %d, file_key %q: %v", inputSessionId, inputRegistryKey, fileKey, err)
		failures = append(failures, err)
	}
	// The pipelines that take this input and were not started, for the log line
	// when none was: already started (a resumed registration), or waiting for
	// another of their inputs to be registered for the source period.
	var alreadyStarted, waiting []string
	baseSessionId := time.Now().UnixMilli()
pipelineConfigLoop:
	for i := range pipelinesConfig {
		pc := &pipelinesConfig[i]
		if skipStarted {
			started, err := pipelineStartedFor(ctx.Dbpool, pc.key, inputRegistryKey)
			if err != nil {
				notStarted(pc.key, pc.processName, fmt.Errorf("while checking for a run of it: %v", err))
				continue pipelineConfigLoop
			}
			if started {
				log.Printf("%s pipeline config %d (%s) already has a run for input registry %d; not started again",
					inputSessionId, pc.key, pc.processName, inputRegistryKey)
				alreadyStarted = append(alreadyStarted, pc.processName)
				continue pipelineConfigLoop
			}
		}

		if len(pc.mergedProcessInputKeys) == 0 {
			// Start the pipeline using inputRegistryKey as mainInputKey
			// Reserve a session_id
			sessionId, err := reserveSessionId(ctx.Dbpool, &baseSessionId)
			if err != nil {
				notStarted(pc.key, pc.processName, err)
				continue pipelineConfigLoop
			}
			data := map[string]any{
				"pipeline_config_key":        strconv.Itoa(pc.key),
				"process_name":               pc.processName,
				"client":                     client,
				"main_object_type":           objectType,
				"main_input_registry_key":    inputRegistryKey,
				"merged_input_registry_keys": "{}",
				"input_session_id":           inputSessionId,
				"session_id":                 sessionId,
				"source_period_key":          sourcePeriodKey,
				"status":                     "submitted",
				"user_email":                 "system",
			}
			if len(fileKey) > 0 {
				data["main_input_file_key"] = fileKey
				data["file_key"] = fileKey
			}
			payload = append(payload, data)

		} else {

			// Look for latest input registry matching pipeline main and merge input registry
			// Prepare a lookup process_input -> input_registry, init the lookup with inputRegistryKey
			pi2ir := make(map[int]int)
			for _, piKey := range processInputKeys {
				pi2ir[piKey] = inputRegistryKey
			}
			// Get the input_registry keys for process_input keys that are not in processInputKeys (ie corresponding to inputRegistryKey)
			var qpiKeys []int
			if _, ok := pi2ir[pc.mainProcessInputKey]; !ok {
				qpiKeys = append(qpiKeys, pc.mainProcessInputKey)
			}
			for _, piKey := range pc.mergedProcessInputKeys {
				if _, ok := pi2ir[piKey]; !ok {
					qpiKeys = append(qpiKeys, piKey)
				}
			}
			piirPairs, err := getLatestInputRegistryKeys(ctx.Dbpool, sourcePeriodKey, qpiKeys)
			if err != nil {
				notStarted(pc.key, pc.processName, err)
				continue pipelineConfigLoop
			}
			for _, piir := range piirPairs {
				pi2ir[piir[0]] = piir[1]
			}
			// Start the process if we got value for all inputs of pc
			mergeIrs := make([]int, 0)
			mainIr, ok := pi2ir[pc.mainProcessInputKey]
			if !ok {
				waiting = append(waiting, fmt.Sprintf("%s (process_input %d)", pc.processName, pc.mainProcessInputKey))
				continue pipelineConfigLoop
			}
			for _, piKey := range pc.mergedProcessInputKeys {
				if irKey, ok := pi2ir[piKey]; ok {
					mergeIrs = append(mergeIrs, irKey)
				} else {
					waiting = append(waiting, fmt.Sprintf("%s (process_input %d)", pc.processName, piKey))
					continue pipelineConfigLoop
				}
			}
			// Submit the pipeline
			// Reserve a session_id
			sessionId, err := reserveSessionId(ctx.Dbpool, &baseSessionId)
			if err != nil {
				notStarted(pc.key, pc.processName, err)
				continue pipelineConfigLoop
			}
			// Get the FileKey for the main input
			fileKey, err := getFileKeyForInputRegistry(ctx.Dbpool, mainIr)
			if err != nil {
				notStarted(pc.key, pc.processName, err)
				continue pipelineConfigLoop
			}
			data := map[string]any{
				"pipeline_config_key":        strconv.Itoa(pc.key),
				"process_name":               pc.processName,
				"client":                     client,
				"main_object_type":           objectType,
				"main_input_registry_key":    mainIr,
				"merged_input_registry_keys": mergeIrs,
				"input_session_id":           nil,
				"session_id":                 sessionId,
				"source_period_key":          sourcePeriodKey,
				"status":                     "submitted",
				"user_email":                 "system",
			}
			if len(fileKey) > 0 {
				data["main_input_file_key"] = fileKey
				data["file_key"] = fileKey
			}
			payload = append(payload, data)
		}
	}
	if len(payload) == 0 && len(failures) == 0 {
		// Not a warning: a pipeline with several inputs waits for the last of
		// them, and a resumed registration does not start a pipeline twice.
		log.Printf("%s no pipeline started for file_key %q (input_registry %d, domain key %q): "+
			"waiting for another input of source period %d: %v; already started: %v",
			inputSessionId, fileKey, inputRegistryKey, objectType, sourcePeriodKey, waiting, alreadyStarted)
		return nil
	}
	// Start the pipelines by inserting into pipeline_execution_status, one
	// InsertRows call each, so that one that does not start stops no other.
	for _, data := range payload {
		dataTableAction := DataTableAction{
			Action:      "insert_rows",
			FromClauses: []FromClause{{Schema: "jetsapi", Table: "pipeline_execution_status"}},
			Data:        []map[string]any{data},
		}
		if _, _, err := ctx.InsertRows(&dataTableAction, token); err != nil {
			pcKey, _ := strconv.Atoi(fmt.Sprint(data["pipeline_config_key"]))
			notStarted(pcKey, fmt.Sprint(data["process_name"]), err)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%d of %d pipeline(s) for input_registry %d did not start: %w",
			len(failures), len(pipelinesConfig)-len(alreadyStarted)-len(waiting), inputRegistryKey,
			errors.Join(failures...))
	}
	return nil
}

// logNoProcessInput logs, as a warning, that the registered input
// inputRegistryKey started nothing because no process_input row matches it.
// A pipeline is found through process_input, which must name the input's client,
// org, table_name, source_type and object_type, and the object_type an input is
// registered under is a domain key of its source_config, not the file's object
// type. A process_input naming the file's object type matched nothing and the
// start said nothing, so the line names the input as registered and the
// process_input rows of its client and org, the one a reader compares it with.
// It only logs: a failure to read either is logged and the start is unchanged.
func logNoProcessInput(dbpool *pgxpool.Pool, inputRegistryKey int, inputSessionId, domainKey, fileKey string) {
	var client, org, objectType, tableName, sourceType sql.NullString
	err := dbpool.QueryRow(context.TODO(),
		`SELECT client, org, object_type, table_name, source_type FROM jetsapi.input_registry WHERE key = $1`,
		inputRegistryKey).Scan(&client, &org, &objectType, &tableName, &sourceType)
	if err != nil {
		log.Printf("WARNING %s no pipeline started for file_key %q (input_registry %d, domain key %q): "+
			"no process_input row matches it (and reading the input_registry row failed: %v)",
			inputSessionId, fileKey, inputRegistryKey, domainKey, err)
		return
	}
	candidates := make([]string, 0)
	rows, err := dbpool.Query(context.TODO(),
		`SELECT key, object_type, table_name, source_type FROM jetsapi.process_input
		 WHERE client = $1 AND org = $2 ORDER BY key`, client, org)
	if err == nil {
		for rows.Next() {
			var key int
			var piObjectType, piTableName, piSourceType sql.NullString
			if err = rows.Scan(&key, &piObjectType, &piTableName, &piSourceType); err != nil {
				break
			}
			candidates = append(candidates, fmt.Sprintf("%d: object_type %q, table_name %q, source_type %q",
				key, piObjectType.String, piTableName.String, piSourceType.String))
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	others := fmt.Sprintf("process_input rows for this client and org: %v", candidates)
	if err != nil {
		others = fmt.Sprintf("reading the process_input rows for this client and org failed: %v", err)
	}
	log.Printf("WARNING %s no pipeline started for file_key %q (input_registry %d): no process_input row matches "+
		"client %q, org %q, object_type %q, table_name %q, source_type %q; process_input.object_type must name "+
		"the domain key the file is registered under, not the file's object type; %s",
		inputSessionId, fileKey, inputRegistryKey, client.String, org.String, objectType.String,
		tableName.String, sourceType.String, others)
}

func getProcessInputKeys(dbpool *pgxpool.Pool, inputRegistryKey int) ([]int, error) {
	// -- find the process input that match the input_registry key
	stmt := `SELECT distinct pi.key 
		FROM jetsapi.process_input pi, jetsapi.input_registry ir 
		WHERE 
			pi.client = ir.client AND 
			pi.org = ir.org AND 
			pi.object_type = ir.object_type AND
			pi.table_name  = ir.table_name AND
			pi.source_type = ir.source_type AND
			ir.key = $1`
	var piKey int
	rows, err := dbpool.Query(context.TODO(), stmt, inputRegistryKey)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var results []int
	for rows.Next() {
		// scan the row
		if err = rows.Scan(&piKey); err != nil {
			return nil, err
		}
		results = append(results, piKey)
	}
	return results, rows.Err()
}

type pipelineConfig struct {
	key                    int
	processName            string
	mainProcessInputKey    int
	mergedProcessInputKeys []int
}

func getPipelineConfig(dbpool *pgxpool.Pool, processInputKeys []int) ([]pipelineConfig, error) {
	// -- find the pipeline config using these process_input_key
	kstr := make([]string, len(processInputKeys))
	for i, key := range processInputKeys {
		kstr[i] = strconv.Itoa(key)
	}
	piKeysString := strings.Join(kstr, ",")
	var buf strings.Builder
	buf.WriteString(`SELECT distinct key, process_name, main_process_input_key, merged_process_input_keys
	  FROM jetsapi.pipeline_config
	  WHERE automated = 1
    AND (main_process_input_key IN (`)
	buf.WriteString(piKeysString)
	buf.WriteString(") OR merged_process_input_keys && ARRAY[")
	buf.WriteString(piKeysString)
	buf.WriteString("]) ORDER BY key;")
	// log.Printf("***getPipelineConfigKeys: %s\n", buf.String())

	rows, err := dbpool.Query(context.TODO(), buf.String())
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var results []pipelineConfig
	for rows.Next() {
		// scan the row
		var process_name string
		var key, main_process_input_key int
		var merged_process_input_keys []int
		if err = rows.Scan(&key, &process_name, &main_process_input_key, &merged_process_input_keys); err != nil {
			return nil, err
		}
		results = append(results, pipelineConfig{
			key:                    key,
			processName:            process_name,
			mainProcessInputKey:    main_process_input_key,
			mergedProcessInputKeys: merged_process_input_keys,
		})
	}
	return results, rows.Err()
}

// Get the file_key for the input_registry key, if any
func getFileKeyForInputRegistry(dbpool *pgxpool.Pool, inputRegistryKey int) (string, error) {
	stmt := `SELECT file_key FROM jetsapi.input_registry WHERE key = $1`
	var fileKey sql.NullString
	err := dbpool.QueryRow(context.TODO(), stmt, inputRegistryKey).Scan(&fileKey)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	if fileKey.Valid {
		return fileKey.String, nil
	}
	return "", nil
}

// Return a slice of pair (piKey, irKey)
func getLatestInputRegistryKeys(dbpool *pgxpool.Pool, sourcePeriodKey int, processInputKeys []int) ([][2]int, error) {
	// 	-- Get latest input_registry for list of process_input keys:
	kstr := make([]string, len(processInputKeys))
	for i, key := range processInputKeys {
		kstr[i] = strconv.Itoa(key)
	}
	piKeysString := strings.Join(kstr, ",")
	// The latest live registration: one whose session was deleted (marked)
	// has no data left to merge.
	live, err := inputregistry.LiveRelation(context.TODO(), dbpool)
	if err != nil {
		return nil, err
	}
	var buf strings.Builder
	buf.WriteString(`SELECT max(ir.key), pi.key
  FROM jetsapi.process_input pi, ` + live + ` ir
  WHERE pi.key IN (`)
	buf.WriteString(piKeysString)
	buf.WriteString(`) 
	  AND pi.client = ir.client 
    AND pi.org = ir.org 
    AND pi.object_type = ir.object_type 
    AND pi.source_type = ir.source_type 
    AND pi.table_name = ir.table_name 
    AND ir.source_period_key = `)
	buf.WriteString(strconv.Itoa(sourcePeriodKey))
	buf.WriteString(" GROUP BY pi.key;")
	// log.Printf("***getLatestInputRegistryKeys: %s\n", buf.String())

	rows, err := dbpool.Query(context.TODO(), buf.String())
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var results [][2]int
	for rows.Next() {
		// scan the row
		var piKey, irKey int
		if err = rows.Scan(&irKey, &piKey); err != nil {
			return nil, err
		}
		results = append(results, [2]int{piKey, irKey})
	}
	return results, rows.Err()
}
