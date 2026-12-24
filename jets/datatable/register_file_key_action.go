package datatable

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type RegisterFileKeyAction struct {
	Action          string           `json:"action"`
	Data            []map[string]any `json:"data"`
	NoAutomatedLoad bool             `json:"noAutomatedLoad"`
	IsSchemaEvent   bool             `json:"isSchemaEvent"`

	// ResumeSessionId and OnSessionReserved let the register-key lambda resume a
	// registration an earlier invocation left unfinished (it timed out, or
	// failed). Neither is read from a request body, and both need exactly one row.
	//
	// OnSessionReserved is called with the input session reserved for the row,
	// before its input_registry rows are written, so the caller can record it.
	// ResumeSessionId names the session an earlier invocation recorded: the row is
	// registered under it rather than a new one, the input_registry rows already
	// written are reused, and only the pipelines with no run yet for those rows are
	// started.
	ResumeSessionId   string                 `json:"-"`
	OnSessionReserved func(sessionId string) `json:"-"`
}

// Function to match the case for client, org, and object_type based on jetstore
func (ctx *DataTableContext) updateFileKeyComponentCase(fileKeyObjectPtr *map[string]any) {
	fileKeyObject := *fileKeyObjectPtr
	var err error
	// log.Println("updateFileKeyComponentCase CALLED:",fileKeyObject)

	// Make sure we have expected values
	if fileKeyObject["org"] == nil {
		fileKeyObject["org"] = ""
	}
	if fileKeyObject["client"] == nil {
		fileKeyObject["client"] = ""
	}
	if fileKeyObject["object_type"] == nil {
		fileKeyObject["object_type"] = ""
	}

	// Check if vendor is used in place of org
	if fileKeyObject["vendor"] != nil && len(fileKeyObject["org"].(string)) == 0 {
		fileKeyObject["org"] = fileKeyObject["vendor"]
	}

	// File key components: client, org, object_type are case insensitive
	// Get proper case from registry tables
	client := fileKeyObject["client"].(string)
	org := fileKeyObject["org"].(string)
	objectType := fileKeyObject["object_type"].(string)

	if len(client) > 0 {
		if len(org) == 0 {
			var clientCase string
			stmt := "SELECT client FROM jetsapi.client_registry WHERE $1 = lower(client)"
			err = ctx.Dbpool.QueryRow(context.Background(), stmt, strings.ToLower(client)).Scan(&clientCase)
			if err == nil {
				// update client with proper case
				fileKeyObject["client"] = clientCase
			} else {
				// log.Printf("updateFileKeyComponentCase: client %s not found in client_registry\n", client)
			}
		} else {
			var clientCase, orgCase string
			stmt := "SELECT client, org FROM jetsapi.client_org_registry WHERE $1 = lower(client) AND $2 = lower(org)"
			err = ctx.Dbpool.QueryRow(context.Background(), stmt, strings.ToLower(client), strings.ToLower(org)).Scan(&clientCase, &orgCase)
			if err == nil {
				// update client, org with proper case
				fileKeyObject["client"] = clientCase
				fileKeyObject["org"] = orgCase
			} else {
				// log.Printf("updateFileKeyComponentCase: client %s, org %s not found in client_org_registry\n", client, org)
			}
		}
	}
	if len(objectType) > 0 {
		var objectCase string
		stmt := "SELECT object_type FROM jetsapi.object_type_registry WHERE $1 = lower(object_type)"
		err = ctx.Dbpool.QueryRow(context.Background(), stmt, strings.ToLower(objectType)).Scan(&objectCase)
		if err == nil {
			// update object_type with proper case
			fileKeyObject["object_type"] = objectCase
		} else {
			// log.Printf("updateFileKeyComponentCase: object_type %s not found in object_type_registry\n", objectType)
		}
	}
	log.Println("updateFileKeyComponentCase UPDATED:", fileKeyObject)
}

var jetsS3SchemaTriggers string = os.Getenv("JETS_s3_SCHEMA_TRIGGERS")

// SchemaEventFileKeyStem names the objects PutSchemaEventToS3 writes under
// JETS_s3_SCHEMA_TRIGGERS when a request names no file_key: the stem, the time
// in milliseconds and a UUID, e.g. jetstore_ui_event_1790905252288_<uuid>.json.
// Added 2026-10-01, made unique 2026-10-02.
//
// **Unique per row, and it was one fixed name until 2026-10-02.** Nothing
// downstream keys on the name -- the register-keys lambda registers what the
// object's content names -- but it downloads by key, without the version, into a
// buffer sized from the event: a second submission overwriting the fixed name
// inside that window registered the second body twice when the sizes matched and
// failed both when they did not. A unique name gives each notification exactly
// one body. It costs no storage the fixed name did not already: the bucket is
// versioned, so every overwrite kept the old body as a noncurrent version.
const SchemaEventFileKeyStem = "jetstore_ui_event"

// newSchemaEventFileKey makes one default object name; a variable so a test can
// fix it.
var newSchemaEventFileKey = func() string {
	return fmt.Sprintf("%s_%d_%s.json", SchemaEventFileKeyStem, time.Now().UnixMilli(), uuid.NewString())
}

// putSchemaEventUpload is awsi.UploadBufToS3, held in a variable so that a test
// can observe the key and body without reaching S3.
var putSchemaEventUpload = awsi.UploadBufToS3

// schemaEventUpload is one row of a put_schema_event_to_s3 request, resolved.
type schemaEventUpload struct {
	key  string
	body []byte
}

// Submit Schema Event to S3 (which will call RegisterFileKEys as side effect)
//
// **Until 2026-10-01 a row without both an event and a file_key was skipped and
// the action returned 200 having written nothing**. The React *Put Schema Event*
// dialog sends no file key, by design, so that
// silence would have been the dialog's normal outcome. Now:
//
//   - a missing, null or empty file_key means a new name, newSchemaEventFileKey;
//   - a missing, null, non-string or empty event is a 400, as is a request with no
//     rows, because there is nothing to submit and saying so is the point;
//   - every row is checked before any is uploaded, so a 400 never follows a
//     partial write.
//
// The object lands at JETS_s3_SCHEMA_TRIGGERS + "/" + file_key in JETS_BUCKET,
// which is the prefix the register-keys lambda's notification filters on. An
// unset prefix is a 500 rather than an upload to "/<file_key>" at the bucket
// root, which no trigger watches.
func (ctx *DataTableContext) PutSchemaEventToS3(action *RegisterFileKeyAction, token string) (*map[string]any, int, error) {
	if len(action.Data) == 0 {
		return nil, http.StatusBadRequest, errors.New("put_schema_event_to_s3: the request carries no schema event")
	}
	uploads := make([]schemaEventUpload, 0, len(action.Data))
	for irow := range action.Data {
		schemaProviderJson, _ := action.Data[irow]["event"].(string)
		if len(strings.TrimSpace(schemaProviderJson)) == 0 {
			return nil, http.StatusBadRequest,
				fmt.Errorf("put_schema_event_to_s3: row %d: the schema event is empty", irow)
		}
		fileKey := ""
		switch v := action.Data[irow]["file_key"].(type) {
		case nil:
		case string:
			if len(v) > 0 {
				fileKey = v
			}
		default:
			return nil, http.StatusBadRequest,
				fmt.Errorf("put_schema_event_to_s3: row %d: file_key must be a string, got %T", irow, v)
		}
		if fileKey == "" {
			fileKey = newSchemaEventFileKey()
		}
		uploads = append(uploads, schemaEventUpload{
			key:  fmt.Sprintf("%s/%s", jetsS3SchemaTriggers, fileKey),
			body: []byte(schemaProviderJson),
		})
	}
	if len(jetsS3SchemaTriggers) == 0 {
		return nil, http.StatusInternalServerError,
			errors.New("put_schema_event_to_s3: JETS_s3_SCHEMA_TRIGGERS is not set")
	}
	written := make([]string, 0, len(uploads))
	for _, u := range uploads {
		if err := putSchemaEventUpload("", u.key, u.body); err != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("while calling UploadBufToS3: %v", err)
		}
		log.Printf("put_schema_event_to_s3: wrote %s", u.key)
		written = append(written, u.key)
	}
	return &map[string]any{"file_keys": written}, http.StatusOK, nil
}

// registerFileKeyRow is one row of a register_keys request, read and checked.
type registerFileKeyRow struct {
	fileKeyObject      map[string]any
	schemaProviderJson string
	requestId          any
	// objectSize is the size of the S3 object the row names, from its "size"
	// entry, and 0 when it has none. It is what the part-file gate reads.
	objectSize int64
}

// sizeOf reads a size as int64. ok is false for a type it does not read, which
// the caller treats as absent, as the size case always has.
func sizeOf(v any) (size int64, ok bool, err error) {
	switch vv := v.(type) {
	case int:
		return int64(vv), true, nil
	case int32:
		return int64(vv), true, nil
	case int64:
		return vv, true, nil
	case float64:
		return int64(vv), true, nil
	case float32:
		return int64(vv), true, nil
	case string:
		size, err = strconv.ParseInt(vv, 10, 64)
		return size, err == nil, err
	}
	return 0, false, nil
}

// registerFileKeysReads is every key of a request row that readRegisterFileKeyRow
// reads; it drops the others without a word. Keep the two in step:
// TestRegisterFileKeysReadsWhatItSays checks each key here changes what a row
// reads as.
var registerFileKeysReads = map[string]bool{
	"client": true, "vendor": true, "org": true, "object_type": true,
	"file_key": true, "year": true, "month": true, "day": true,
	"size": true, "file_size": true, "schema_provider_json": true, "request_id": true,
}

// RegisterFileKeysReads reports whether RegisterFileKeys reads key from a row of
// its request. A row's other keys are dropped without a word, so a caller adding
// a key can check that it will be read (the register-key lambda warns of
// a key its site hook adds that is not).
func RegisterFileKeysReads(key string) bool {
	return registerFileKeysReads[key]
}

// readRegisterFileKeyRow copies the keys RegisterFileKeys reads from one row of
// the request, converting them to the types it uses. An error is the request's
// fault and is a 400. It writes nothing, so that RegisterFileKeys can read every
// row before it writes any.
func readRegisterFileKeyRow(irow int, data map[string]any) (*registerFileKeyRow, error) {
	var err error
	r := &registerFileKeyRow{
		// fileKeyObject with defaults
		fileKeyObject: map[string]any{
			"org":        "",
			"year":       1970,
			"month":      1,
			"day":        1,
			"request_id": nil,
		},
	}
	fileKeyObject := r.fileKeyObject
	var specFileSize int64
	var hasObjectSize, hasSpecFileSize bool
	// Get the value from the incoming obj, convert to correct types
	for k, v := range data {
		switch k {
		case "client", "vendor", "org", "object_type":
			// These are read as strings without a check further down, in
			// updateFileKeyComponentCase and when starting pipelines, so a
			// non-string is refused here rather than panicking there. Nil is
			// what an absent value is, and keeps the default.
			switch v.(type) {
			case nil, string:
				fileKeyObject[k] = v
			default:
				return nil, fmt.Errorf("register_file_keys: row %d: %s must be a string, got %T", irow, k, v)
			}
		case "file_key":
			fileKeyObject[k] = v
		case "year", "month", "day":
			// A request decoded from JSON carries numbers as float64, which had
			// no case here and was silently replaced by the 1970-01-01 default
			// before a review. Nil keeps the default; anything ToInt cannot
			// read is a 400, as a non-numeric string already was.
			if v == nil {
				continue
			}
			fileKeyObject[k], err = utils.ToInt(v)
			if err != nil {
				return nil, fmt.Errorf("while converting %s (%v) to int: %v", k, v, err)
			}
		case "size", "file_size":
			// size is the S3 object's, from the event that named it; file_size is
			// a schema event's, SchemaProviderSpec.FileSize. file_size had no case
			// and was dropped until a fix.
			n, ok, err := sizeOf(v)
			if err != nil {
				return nil, fmt.Errorf("while converting %s (%v) to int64: %v", k, v, err)
			}
			if k == "size" {
				r.objectSize, hasObjectSize = n, ok
			} else {
				specFileSize, hasSpecFileSize = n, ok
			}
		case "schema_provider_json":
			// Checked: a non-string, which a register-key hook can
			// write, panicked the lambda here. Nil is an absent value.
			switch vv := v.(type) {
			case nil:
			case string:
				r.schemaProviderJson = vv
			default:
				return nil, fmt.Errorf("register_file_keys: row %d: schema_provider_json must be a string, got %T", irow, v)
			}
		case "request_id":
			// Per row: a row with no request_id must not inherit the previous
			// row's.
			r.requestId = v
			fileKeyObject[k] = v
		}
	}
	// The recorded file_size is the spec's when it gives one, else the object's.
	// A part-file source's sentinel replaces it with the folder's total further
	// on, whichever it was.
	switch {
	case hasSpecFileSize:
		fileKeyObject["file_size"] = specFileSize
	case hasObjectSize:
		fileKeyObject["file_size"] = r.objectSize
	}
	return r, nil
}

// fileKeySkip is a row of a register_keys request that registered no input, and
// why. RegisterFileKeys returns them under "skipped".
type fileKeySkip struct {
	Row     int    `json:"row"`
	FileKey string `json:"file_key,omitempty"`
	Reason  string `json:"reason"`
}

// The reasons a row registers no input. A row skipped for any of the first four
// writes nothing. A row with no client, no source_config, whose source_config
// has no domain key to register, or whose name its source_config excludes, is
// staged in file_key_staging, so it is listed among the files that arrived, and
// nothing else is written for it.
//
// A row with no client is one whose file key has no client= component, or an
// empty one, and whose request names none. It was skipped as no_source_config
// until 2026-12-13, when source_config, input_registry and pipeline_config
// started refusing an empty client (jets_schema.json); a source_config of
// client "" could have registered it under client "" before.
const (
	skipNoFileKey       = "no_file_key"            // the row names no file
	skipPartFile        = "part_file"              // a part file of a part-file source; its sentinel registers the folder
	skipSentinelName    = "sentinel_name_mismatch" // not the sentinel JETS_SENTINEL_FILE_NAME names
	skipMissingColumn   = "missing_column"         // a file_key_staging column has no value
	skipNoClient        = "no_client"              // its file key names no client (no client= component, or an empty one)
	skipNoSourceConfig  = "no_source_config"       // no source_config for its client, org and object_type
	skipNoDomainKeys    = "no_domain_keys"         // its source_config has no domain key to register
	skipExcludedFileKey = "excluded_file_key"      // its name contains a substring of its source_config's exclude_file_names_json
)

// maxReportedSkips bounds the "skipped" list, since a sync of a bucket skips
// every part file in it; "skipped_count" is the total.
const maxReportedSkips = 100

// Register file_key with file_key_staging table and handling schema events as well.
//
// Every row is read and checked before any is written: a request whose
// row N was refused with a 400 had already written rows 0 to N-1, started their
// pipelines, and left the caller no way to tell which.
func (ctx *DataTableContext) RegisterFileKeys(registerFileKeyAction *RegisterFileKeyAction, token string) (*map[string]any, int, error) {
	sqlStmt, ok := sqlInsertStmts["file_key_staging"]
	if !ok {
		return nil, http.StatusInternalServerError, errors.New("error cannot find file_key_staging stmt")
	}
	resuming := registerFileKeyAction.ResumeSessionId != ""
	if (resuming || registerFileKeyAction.OnSessionReserved != nil) && len(registerFileKeyAction.Data) != 1 {
		return nil, http.StatusBadRequest, errors.New("a registration resumed or recorded by session must have exactly one row")
	}
	rows := make([]*registerFileKeyRow, 0, len(registerFileKeyAction.Data))
	for irow := range registerFileKeyAction.Data {
		r, err := readRegisterFileKeyRow(irow, registerFileKeyAction.Data[irow])
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		rows = append(rows, r)
	}
	sentinelFileName := os.Getenv("JETS_SENTINEL_FILE_NAME")
	baseSessionId := time.Now().UnixMilli()
	var sessionId, stmt string
	var allOk bool
	row := make([]any, len(sqlStmt.ColumnKeys))
	registered := 0
	skipped := make([]fileKeySkip, 0)
	skippedCount := 0
	skip := func(irow int, fileKey any, reason string) {
		skippedCount++
		fk, _ := fileKey.(string)
		if reason != skipPartFile {
			log.Printf("RegisterFileKeys: row %d (%s) registers no input: %s", irow, fk, reason)
		}
		if len(skipped) < maxReportedSkips {
			skipped = append(skipped, fileKeySkip{Row: irow, FileKey: fk, Reason: reason})
		}
	}
NextKey:
	for irow, r := range rows {
		fileKeyObject := r.fileKeyObject
		schemaProviderJson := r.schemaProviderJson
		requestId := r.requestId
		ctx.updateFileKeyComponentCase(&fileKeyObject)

		// Inserting source_period, do retry logic in case of a race condition
		retry := 0
	do_retry:
		source_period_key, err := InsertSourcePeriod(
			ctx.Dbpool,
			fileKeyObject["year"].(int),
			fileKeyObject["month"].(int),
			fileKeyObject["day"].(int))
		if err != nil {
			if retry < 4 {
				time.Sleep(500 * time.Millisecond)
				retry++
				goto do_retry
			}
			return nil, http.StatusInternalServerError, fmt.Errorf("while calling InsertSourcePeriod: %v", err)
		}
		fileKeyObject["source_period_key"] = source_period_key

		// Get source_config info
		client := fileKeyObject["client"]
		org := fileKeyObject["org"]
		objectType := fileKeyObject["object_type"]
		var tableName string
		var isPartFile int
		var inputRegistryKey int
		var domainKeys []string
		var excludeFileNames *string
		excluded := false

		// Defence in depth: an absent or empty file_key skips the row rather than
		// panicking on the type assertion. A schema event carries file_key from
		// SchemaProviderSpec.FileKey, which is omitempty, so an unset one is absent
		// from the map and an empty one would register the bucket root.
		fileKey, hasFileKey := fileKeyObject["file_key"].(string)
		if !hasFileKey || len(fileKey) == 0 {
			skip(irow, nil, skipNoFileKey)
			continue NextKey
		}
		// exclude_file_names_json is read through to_jsonb of the row, as
		// jets/agentic/feedprofile reads its columns, so registration keeps working
		// against a database the migration has not yet given the column.
		stmt = `SELECT table_name, is_part_files, domain_keys, to_jsonb(sc) ->> 'exclude_file_names_json'
			FROM jetsapi.source_config sc WHERE client=$1 AND org=$2 AND object_type=$3`
		allOk = true
		// A file of no client has no source_config (source_config refuses an
		// empty client): it is staged and registers nothing, as no_client.
		noClient := client == ""
		err = pgx.ErrNoRows
		if !noClient {
			err = ctx.Dbpool.QueryRow(context.Background(), stmt, client, org, objectType).Scan(&tableName, &isPartFile, &domainKeys, &excludeFileNames)
		}
		// No row is a file JetStore has no source_config for, which is staged and
		// registers nothing; any other error is the database's (the
		// error was not checked once, so it was treated as no row).
		hasSourceConfig := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, http.StatusInternalServerError, fmt.Errorf("while reading source_config: %v", err)
		}
		if hasSourceConfig {
			// process - entry found
			domainKeys = uniqueDomainKeys(domainKeys, client, org, objectType)
			// A file whose name the source excludes is staged under the key it
			// arrived with and registers nothing. Checked on the key as the row
			// names it, before a sentinel's key becomes its folder's.
			if excludeFileNames != nil {
				excluded, err = excludedFileName(fileKey, *excludeFileNames)
				if err != nil {
					log.Printf("WARNING source_config for client %v, org %v, object_type %v: %v; excluding nothing",
						client, org, objectType, err)
					err = nil
				}
			}
			// log.Printf("*** source_config found: %v, is part file: %v\n", isPartFile)
			// A part file of a part-file source is still skipped as one, excluded
			// or not, and is not staged. An excluded file the size of a sentinel
			// is not taken for one: it is staged under its own key, not its
			// folder's, and skipped as excluded.
			if isPartFile == 1 && (r.objectSize > 1 || !excluded) {
				// Multi Part File
				// The gate reads the S3 object's size and never the spec's file_size:
				// a schema event has no size, so it is 0 and takes the
				// sentinel branch, which is what a schema event wants, whatever
				// file_size it carries.
				if r.objectSize > 1 {
					skip(irow, fileKey, skipPartFile)
					continue NextKey
				} else {
					// Check if we restrict sentinel files by name
					if len(sentinelFileName) > 0 && !registerFileKeyAction.IsSchemaEvent &&
						!strings.HasSuffix(fileKey, sentinelFileName) {
						// case of accepting only sentinel file with specific name, this one does not have it
						skip(irow, fileKey, skipSentinelName)
						continue NextKey
					}
					// Current key is for sentinel file, remove sentinel file name from file_key
					idx := strings.LastIndex(fileKey, "/")
					if idx >= 0 && idx < len(fileKey)-1 {
						// Removing file name
						fileKey = (fileKey)[0:idx]
						fileKeyObject["file_key"] = fileKey
					}
					// Get the size of the folder as the file_size
					s3Objs, err := awsi.ListS3Objects("", &fileKey)
					if err == nil {
						var size int64
						for _, obj := range s3Objs {
							size += obj.Size
						}
						fileKeyObject["file_size"] = size
					} else {
						log.Printf("Warning, got error while getting s3 folder size: %v\n", err)
					}
				}
			}
		}
		// Insert file key info in table file_key_staging
		// make sure we have a value for each column
		for jcol, colKey := range sqlStmt.ColumnKeys {
			row[jcol], ok = fileKeyObject[colKey]
			if !ok {
				if colKey == "file_size" {
					// put the default so it won't error out
					row[jcol] = int64(0)
				} else {
					allOk = false
					// log.Printf("***RegisterFileKey: Missing column %s in fileKeyObject", colKey)
				}
			}
		}
		if allOk {
			// Insert file key info in table file_key_staging
			_, err = ctx.Dbpool.Exec(context.Background(), sqlStmt.Stmt, row...)
			if err != nil {
				return nil, http.StatusInternalServerError, fmt.Errorf("while inserting file keys in file_key_staging table: %v", err)
			}
		} else {
			skip(irow, fileKey, skipMissingColumn)
			continue NextKey
		}
		// A file with nothing to register is staged and goes no further: a
		// session reserved and registered for it would hold no input.
		inputKeys := make([]string, 0, len(domainKeys))
		for _, domainKey := range domainKeys {
			// skip this special domain key
			if domainKey != "jets:hashing_override" {
				inputKeys = append(inputKeys, domainKey)
			}
		}
		switch {
		case noClient:
			skip(irow, fileKey, skipNoClient)
			continue NextKey
		case !hasSourceConfig:
			skip(irow, fileKey, skipNoSourceConfig)
			continue NextKey
		case excluded:
			skip(irow, fileKey, skipExcludedFileKey)
			continue NextKey
		case len(inputKeys) == 0:
			skip(irow, fileKey, skipNoDomainKeys)
			continue NextKey
		}
		// Reserve a session_id, or take the one an unfinished registration of the
		// same event reserved.
		if resuming {
			sessionId = registerFileKeyAction.ResumeSessionId
			log.Printf("RegisterFileKeys: resuming the registration of %s under session %s", fileKey, sessionId)
		} else {
			sessionId, err = reserveSessionId(ctx.Dbpool, &baseSessionId)
			if err != nil {
				return nil, http.StatusInternalServerError, err
			}
			if registerFileKeyAction.OnSessionReserved != nil {
				registerFileKeyAction.OnSessionReserved(sessionId)
			}
		}
		// Register the session before writing input_registry and starting
		// pipelines. Starting a pipeline can wait up to about 17 minutes
		// on the state machine lock (lockStateMachine), far past the register-key
		// lambda's timeout, and the registration used to come after that wait, so
		// a timeout left input_registry rows under a session nothing registered.
		// Nothing on the start path reads the input session's session_registry
		// row -- a started pipeline reserves and checks its own session -- so the
		// order changes no start. The error is still only logged, as it was.
		err = schema.RegisterSession(ctx.Dbpool, "file", client.(string), sessionId, source_period_key)
		if err != nil {
			log.Println("WARNING while registering session_id, ignoring err:", err)
			err = nil
		}
		// Insert into input registry
		// Note: Get the jetsapi.source_config.domain_keys (aka indexes for joining tables) to use as the object_type
		// of the input_registry table
		for _, domainKey := range inputKeys {
			log.Println(sessionId, "Write to input_registry for cpipes input files object type (aka domain_key):", domainKey, "client:", client, "org:", org)
			log.Println("Write to input_registry for cpipes with schemaProviderJson:", schemaProviderJson)
			stmt = `INSERT INTO jetsapi.input_registry 
							(client, org, object_type, file_key, source_period_key, table_name, 
							 source_type, session_id, user_email, schema_provider_json, request_id
							)	VALUES ($1, $2, $3, $4, $5, $6, 'file', $7, 'system', $8, $9) 
							ON CONFLICT DO NOTHING
							RETURNING key`
			err = ctx.Dbpool.QueryRow(context.Background(), stmt,
				client, org, domainKey, fileKey, source_period_key, tableName, sessionId, schemaProviderJson, requestId).Scan(&inputRegistryKey)
			if resuming && errors.Is(err, pgx.ErrNoRows) {
				// Written by the unfinished registration: reuse its row. Read
				// from the table, marked rows included: a session deleted while
				// its registration was unfinished had its row marked deleted,
				// and resuming the registration revives it, as the insert
				// recreated a row its deletion had removed before rows were
				// marked rather than deleted.
				var deleted bool
				err = ctx.Dbpool.QueryRow(context.Background(),
					`SELECT key, `+inputregistry.DeletedExpr("ir")+` FROM jetsapi.input_registry ir
					 WHERE client = $1 AND org = $2 AND object_type = $3 AND table_name = $4 AND session_id = $5`,
					client, org, domainKey, tableName, sessionId).Scan(&inputRegistryKey, &deleted)
				if err == nil && deleted {
					_, err = ctx.Dbpool.Exec(context.Background(),
						`UPDATE jetsapi.input_registry SET deleted_at = NULL WHERE key = $1`, inputRegistryKey)
				}
			}
			if err != nil {
				return nil, http.StatusInternalServerError, fmt.Errorf("error inserting in jetsapi.input_registry table: %v", err)
			}
			if !registerFileKeyAction.NoAutomatedLoad {
				// Check for any process that are ready to kick off. A pipeline
				// that does not start is not the registration's failure: the file
				// is registered and the others are started, so the error is logged
				// and the answer is unchanged, as RegisterDomainTables does.
				err = startPipelinesForInputRegistry(ctx, inputRegistryKey, source_period_key, sessionId, client.(string), domainKey, fileKey, token, resuming)
				if err != nil {
					log.Printf("WARNING %s while starting the pipelines for file_key %q (input_registry %d, domain key %q), ignored: %v",
						sessionId, fileKey, inputRegistryKey, domainKey, err)
					err = nil
				}
			}
		}
		registered++
	}
	// Still a 200 when nothing registered: a sync or a request of many keys
	// skips some by design. RegisterSchemaEvent, whose one row must register,
	// reads "registered".
	return &map[string]any{
		"registered":    registered,
		"skipped":       skipped,
		"skipped_count": skippedCount,
	}, http.StatusOK, nil
}

// uniqueDomainKeys returns keys without its repeats, keeping the first of each.
// A source_config naming a domain key twice failed late: the second
// input_registry insert met the table's unique constraint, ON CONFLICT DO NOTHING
// returned no row, and the request was a 500 after the first was registered and
// its pipelines started.
func uniqueDomainKeys(keys []string, client, org, objectType any) []string {
	seen := make(map[string]bool, len(keys))
	unique := make([]string, 0, len(keys))
	for _, k := range keys {
		if seen[k] {
			log.Printf("WARNING source_config for client %v, org %v, object_type %v names domain key %q more than once; registering it once",
				client, org, objectType, k)
			continue
		}
		seen[k] = true
		unique = append(unique, k)
	}
	return unique
}

// startPipelinesForInputRegistry is the call RegisterFileKeys makes to start the
// pipelines a registered file is ready for. skipStarted, when a registration is
// resumed, leaves out the pipelines that already have a run for the input.
func startPipelinesForInputRegistry(ctx *DataTableContext, inputRegistryKey, sourcePeriodKey int,
	inputSessionId, client, objectType, fileKey, token string, skipStarted bool) error {
	if startPipelinesOverride != nil {
		return startPipelinesOverride(ctx, inputRegistryKey, sourcePeriodKey, inputSessionId,
			client, objectType, fileKey, token, skipStarted)
	}
	return ctx.startPipelinesForInputRegistryV2(inputRegistryKey, sourcePeriodKey, inputSessionId,
		client, objectType, fileKey, token, skipStarted)
}

// startPipelinesOverride, when set, replaces the pipeline start, so a test can
// observe what is already written when the start begins. It is nil in
// production and production code must not set it. A hook rather than a variable
// holding the call, because the call reaches RegisterFileKeys again (through
// startLoader and RegisterSchemaEvent), which Go refuses as an initialization
// cycle.
var startPipelinesOverride func(ctx *DataTableContext, inputRegistryKey, sourcePeriodKey int,
	inputSessionId, client, objectType, fileKey, token string, skipStarted bool) error

func ReserveSessionId(dbpool *pgxpool.Pool) (string, error) {
	baseSessionId := time.Now().UnixMilli()
	return reserveSessionId(dbpool, &baseSessionId)
}

// Reserve a session_id by inserting a row in table jetsapi.session_reservation
// returns the string version of baseSessionId if it successfully reserve it,
// otherwize baseSessionId + 1 until it succeed (will make 1000 attemps before giving up)
// baseSessionId is updated to match the returned session_id + 1
func reserveSessionId(dbpool *pgxpool.Pool, baseSessionId *int64) (string, error) {
	stmt := "INSERT INTO jetsapi.session_reservation (session_id) VALUES ($1)"
	retry := 0
do_retry:
	sessionId := strconv.FormatInt(*baseSessionId, 10)
	_, err := dbpool.Exec(context.Background(), stmt, sessionId)
	if err != nil {
		if retry < 1000 {
			time.Sleep(500 * time.Millisecond)
			retry++
			*baseSessionId += 1
			goto do_retry
		}
		return "", fmt.Errorf("error: failed to reserve a session id")
	}
	*baseSessionId += 1
	return sessionId, nil
}

// SyncFileKeys ------------------------------------------------------
// 12/17/2023: Replacing all keys in file_key_staging to be able to reset keys from source_config that are Part File sources
func (ctx *DataTableContext) SyncFileKeys(registerFileKeyAction *RegisterFileKeyAction, token string) (*map[string]any, int, error) {
	// RegisterFileKeyAction.Data is not used in this action

	log.Println("Syncing File Keys with s3")

	// Get all keys from bucket
	var prefix *string
	if os.Getenv("JETS_s3_INPUT_PREFIX") != "" {
		p := os.Getenv("JETS_s3_INPUT_PREFIX")
		prefix = &p
	}

	keys, err := awsi.ListS3Objects("", prefix)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("while calling awsi.ListS3Objects: %v", err)
	}
	// make key lookup
	s3Lookup := make(map[string]*awsi.S3Object)
	for _, s3Obj := range keys {
		if strings.Contains(s3Obj.Key, "client=") &&
			strings.Contains(s3Obj.Key, "object_type=") {
			// log.Println("Got Key from S3:", s3Obj.Key)
			s3Lookup[s3Obj.Key] = s3Obj
		}
	}

	// Truncate jetsapi.file_key_staging
	log.Println("Truncating file_key_staging table")
	sqlstmt := `TRUNCATE jetsapi.file_key_staging`
	_, err = ctx.Dbpool.Exec(context.Background(), sqlstmt)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("while truncating file_key_staging table: %v", err)
	}

	// Put keys to database (without starting any processes)
	// Delegating to RegisterFileKeys for inserting into db
	log.Printf("Registring %d file keys with file_key_staging table", len(s3Lookup))
	registerFileKeyDelegateAction := &RegisterFileKeyAction{
		Action:          "register_keys",
		Data:            make([]map[string]any, 0),
		NoAutomatedLoad: true,
	}
	for s3Key, s3Obj := range s3Lookup {
		// fileKeyObject with defaults
		fileKeyObject := map[string]any{
			"org":   "",
			"year":  "1970",
			"month": "1",
			"day":   "1",
			"size":  s3Obj.Size,
		}
		// Split fileKey into components and then in it's elements
		fileKeyObject = utils.SplitFileKeyIntoComponents(fileKeyObject, &s3Key)
		fileKeyObject["file_key"] = s3Key
		// Updating object attribute with correct type
		fileKeyObject["year"] = fileKeyObject["year"].(int)
		fileKeyObject["month"] = fileKeyObject["month"].(int)
		fileKeyObject["day"] = fileKeyObject["day"].(int)
		registerFileKeyDelegateAction.Data = append(registerFileKeyDelegateAction.Data, fileKeyObject)
	}
	defer log.Println("DONE Syncing File Keys with s3")
	return ctx.RegisterFileKeys(registerFileKeyDelegateAction, token)
}
