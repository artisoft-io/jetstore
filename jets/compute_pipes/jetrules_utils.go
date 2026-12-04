package compute_pipes

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Utility functions for jetrules transformation pipes operator

var workspaceControl *rete.WorkspaceControl
var workspaceControlMx sync.Mutex

// ruleEngineCache is a map mainRuleName -> *ReteMetaStoreFactory
// var ruleEngineCache *sync.Map = new(sync.Map) // not used
// inputMappingCache is a map tableName -> inputMappingEntry. A sync.Map is safe
// for concurrent use, and ClearJetrulesCaches empties it in place.
var inputMappingCache sync.Map

// inputMappingEntry is a mapping table's rows as read for one pipeline execution.
// A mapping is database data, edited in the UI without a new workspace version,
// so a cache cleared only on a workspace sync (ClearJetrulesCaches) kept the rows
// a warm process had read before the edit for every later run. An entry now
// serves only the execution that read it: the nodes of a run, building one
// map_record per partition, read the table once, and the next run reads it again.
type inputMappingEntry struct {
	peKey int
	items []InputMappingExpr
}

var dataPropertyInfoMap map[string]*rete.PropertyNode
var dataPropertyInfoMx sync.Mutex

var domainTablesMap map[string]*rete.TableNode
var domainTablesMx sync.Mutex

var domainClassesMap map[string]*rete.ClassNode
var domainClassesMx sync.Mutex

// ruleEngineConfig is a map of config properties defined in the jetrules .config.json file for a given mainRule file
// this is endexed by main rule file
var ruleEngineConfig map[string]map[string]string
var ruleEngineConfigMx sync.Mutex

func init() {
	ruleEngineConfig = make(map[string]map[string]string)
}

// Function to clear local caches, needed for when workspace have been updated and need to force the lambda to
// reload the worspace metadata from jetstore db (syncComputePipesWorkspace).
// Each cache is cleared under its own lock, or in place for the sync.Map, so a
// reader running at the same time sees the cache before or after the clear.
func ClearJetrulesCaches() {
	workspaceControlMx.Lock()
	workspaceControl = nil
	workspaceControlMx.Unlock()
	// ruleEngineCache = new(sync.Map)
	inputMappingCache.Clear()
	dataPropertyInfoMx.Lock()
	dataPropertyInfoMap = nil
	dataPropertyInfoMx.Unlock()
	domainTablesMx.Lock()
	domainTablesMap = nil
	domainTablesMx.Unlock()
	domainClassesMx.Lock()
	domainClassesMap = nil
	domainClassesMx.Unlock()
	ruleEngineConfigMx.Lock()
	ruleEngineConfig = make(map[string]map[string]string)
	ruleEngineConfigMx.Unlock()
}

// syncWorkspaceFiles is workspace.SyncComputePipesWorkspace, a variable so that a
// test can stand in for the database.
var syncWorkspaceFiles = workspace.SyncComputePipesWorkspace

// syncComputePipesWorkspace syncs the workspace files from the database
// (workspace.SyncComputePipesWorkspace) and returns whether it did. When it did,
// it clears the caches read from the old files (ClearJetrulesCaches), so that
// every caller in the process reads the workspace it synced: the workspace
// control, the domain tables, classes and data properties, and the rule engine
// configs. Every sync in this package goes through it, the start's and the
// coordinator's. Until 2026-11-29 only the coordinator cleared the caches, so a
// start in a warm process read what it had cached before the sync.
func syncComputePipesWorkspace(dbpool *pgxpool.Pool) (bool, error) {
	didSync, err := syncWorkspaceFiles(dbpool)
	if didSync {
		ClearJetrulesCaches()
	}
	return didSync, err
}

// pre-loading jetrules caches
func LoadJetrulesCaches() {
	c1, err := GetWorkspaceControl()
	if err != nil {
		// **Return rather than carry on with a nil `c1`.** The next line indexes
		// `c1.RuleSets[0]`, so this used to log the error and then panic on the
		// dereference — turning a readable "could not load workspace control"
		// into a nil-pointer stack trace from a pre-load nobody is watching.
		log.Printf("Error while pre-loading workspace control: %v", err)
		return
	}
	log.Printf("Pre-loaded workspace control with %d rulesets", len(c1.RuleSets))
	if len(c1.RuleSets) > 0 {
		if _, err = GetRuleEngineConfig(c1.RuleSets[0], "test"); err != nil {
			log.Printf("Error while pre-loading rule engine config: %v", err)
		} else {
			log.Printf("Pre-loaded rule engine config")
		}
	}
	c2, err := GetWorkspaceDomainTables()
	if err != nil {
		log.Printf("Error while pre-loading domain tables: %v", err)
	} else {
		log.Printf("Pre-loaded domain tables with %d entries", len(c2))
	}
	c3, err := GetWorkspaceDataProperties()
	if err != nil {
		log.Printf("Error while pre-loading data properties: %v", err)
	} else {
		log.Printf("Pre-loaded data properties with %d entries", len(c3))
	}
	c4, err := GetWorkspaceDomainClasses()
	if err != nil {
		log.Printf("Error while pre-loading domain classes: %v", err)
	} else {
		log.Printf("Pre-loaded domain classes with %d entries", len(c4))
	}
}

// Locked for the whole function, like the three domain caches below. The outer
// test of the double-checked lock this used to be was an unsynchronised read of
// the pointer, which `-race` reports when the pool's workers ask together
// (`TestRuleEngineConfigIsSafeForConcurrentWorkers`). It built into a local and
// published on success, so it never returned a half-built value; the race was
// the read itself.
func GetWorkspaceControl() (*rete.WorkspaceControl, error) {
	workspaceControlMx.Lock()
	defer workspaceControlMx.Unlock()
	if workspaceControl == nil {
		fpath := fmt.Sprintf("%s/%s/workspace_control.json", WorkspaceHome(), WorkspacePrefix())
		log.Println("Loading workspace control from:", fpath)
		wc, err := rete.LoadWorkspaceControl(fpath)
		if err != nil {
			return nil, fmt.Errorf("while loading workspace control from %s: %v", fpath, err)
		}
		workspaceControl = wc
	}
	return workspaceControl, nil
}

// Assert source period info (date, period, type) to rdf graph
func AssertSourcePeriodInfo(re JetRuleEngine, config *JetrulesSpec, env map[string]any) (err error) {
	rm := re.GetMetaResourceManager()
	jr := re.JetResources()
	// ${PERIOD_ID_TYPE}
	if config.CurrentSourcePeriod == 0 || config.CurrentSourcePeriodType == "" {
		config.CurrentSourcePeriod, config.CurrentSourcePeriodType = GetCurrentSourcePeriod(env)
	}
	err = re.Insert(jr.Jets__istate, jr.Jets__currentSourcePeriod, rm.NewIntLiteral(config.CurrentSourcePeriod))
	if err != nil {
		return
	}
	if config.CurrentSourcePeriodDate == "" {
		config.CurrentSourcePeriodDate, _ = env["$DATE_FILE_KEY"].(string)
	}
	if config.CurrentSourcePeriodDate != "" {
		err = re.Insert(jr.Jets__istate, jr.Jets__currentSourcePeriodDate, rm.NewDateLiteral(config.CurrentSourcePeriodDate))
		if err != nil {
			return
		}
	}
	if config.CurrentSourcePeriodType != "" {
		err = re.Insert(jr.Jets__istate, jr.Jets__sourcePeriodType, rm.NewTextLiteral(config.CurrentSourcePeriodType))
		if err != nil {
			return
		}
	}
	return
}

// Assert rule config to meta graph from the pipeline configuration
func AssertMetadataSource(re JetRuleEngine, config *JetrulesSpec, env map[string]any) error {
	for i := range config.MetadataInputSources {
		sourceSpec := &config.MetadataInputSources[i]
		metadataSource, err := NewCsvSourceS3(sourceSpec, env)
		if err != nil {
			return err
		}
		log.Println("Loading metadata source from:", metadataSource.fileKey.key)
		err = metadataSource.ReadFileToMetaGraph(re, config)
		// log.Println("DONE Loading metadata source from:", metadataSource.fileKey.key,"with err:",err)
		if err != nil {
			return err
		}
	}
	return nil
}

// Assert rule config to meta graph from the pipeline configuration
func AssertRuleConfiguration(re JetRuleEngine, config *JetrulesSpec, env map[string]any) (err error) {
	var object RdfNode
	rm := re.GetMetaResourceManager()
	for _, rc := range config.RuleConfig {

		// determine the subject of rc (look for jets:key or use a uuid)
		var subjectTxt string
		s, ok := rc["jets:key"]
		if ok {
			subjectTxt, _, err = ExtractRdfNodeInfoJson(s)
			if err != nil {
				return
			}
		} else {
			subjectTxt = uuid.New().String()
		}
		subject := rm.NewResource(subjectTxt)

		for predicateTxt := range rc {
			value, rdfType, err2 := ExtractRdfNodeInfoJson(rc[predicateTxt])
			if err2 != nil {
				return err2
			}
			predicate := rm.NewResource(predicateTxt)
			object, err = ParseRdfNodeValue(re.GetMetaResourceManager(), value, rdfType)
			if err != nil {
				return
			}
			// Assert the triple
			err = re.Insert(subject, predicate, object)
			if err != nil {
				return
			}
		}
	}
	return
}

// Function to extract value and type from json struct
func ExtractRdfNodeInfoJson(e any) (value, rdfType string, err error) {
	switch obj := e.(type) {
	case string:
		value = obj
		rdfType = "text"
		return
	case map[string]any:
		// log.Println("*** Domain Key is a struct of composite keys", value)
		for k, v := range obj {
			switch vv := v.(type) {
			case string:
				switch k {
				case "value":
					value = vv
				case "type":
					rdfType = vv
				default:
					err = fmt.Errorf("rule_config_json contains invalid key %s", k)
					return
				}
			default:
				err = fmt.Errorf("rule_config_json contains %v which is of a type that is not supported", vv)
				return
			}
		}
		return
	default:
		err = fmt.Errorf("rule_config_json contains %v which is of a type that is not supported", obj)
		return
	}
}

func ComputeRowHash(row []any, sourcePeriod int) string {
	// Compute a hash for the row, to be used as jets:key when it's not provided in the input data
	// The hash is computed on the concatenation of the string representation of the values in the row and the source period, to avoid having the same hash for the same row in different source periods
	hasher := fnv.New64a()
	// Add sourcePeriod in row_hash calculation so if same record in input
	// for 2 different period, they get different jets:key
	hasher.Write([]byte(strconv.Itoa(sourcePeriod)))
	for _, v := range row {
		if v == nil {
			continue
		}
		switch vv := v.(type) {
		case string:
			hasher.Write([]byte(vv))
		case int:
			hasher.Write([]byte(strconv.Itoa(vv)))
		case float64:
			hasher.Write([]byte(strconv.FormatFloat(vv, 'f', -1, 64)))
		case uint:
			hasher.Write([]byte(strconv.FormatUint(uint64(vv), 10)))
		case time.Time:
			if vv.Hour() == 0 && vv.Minute() == 0 && vv.Second() == 0 {
				// Date, format as 2006-01-02
				hasher.Write([]byte(vv.Format("2006-01-02")))
			} else {
				// Datetime, format as 2006-01-02T15:04:05
				hasher.Write([]byte(vv.Format("2006-01-02T15:04:05")))
			}
		case int64:
			hasher.Write([]byte(strconv.FormatInt(vv, 10)))
		case uint64:
			hasher.Write([]byte(strconv.FormatUint(vv, 10)))
		case int32:
			hasher.Write([]byte(strconv.FormatInt(int64(vv), 10)))
		case uint32:
			hasher.Write([]byte(strconv.FormatUint(uint64(vv), 10)))
		case float32:
			hasher.Write([]byte(strconv.FormatFloat(float64(vv), 'f', -1, 32)))
		default:
			hasher.Write([]byte(fmt.Sprintf("%v", vv)))
		}
	}
	return fmt.Sprintf("%016x", hasher.Sum64())
}

// GetCurrentSourcePeriod returns the current source period and its type from the environment map
// Expecting the following keys in the env map:
// - ${PERIOD_ID_TYPE} : the type of the period, e.g. "month_period", "day_period", "hour_period"
// - ${MONTH_PERIOD} or ${DAY_PERIOD} or ${HOUR_PERIOD} : the current source period value, depending on the type
func GetCurrentSourcePeriod(env map[string]any) (int, string) {
	currentSourcePeriod := 0
	sourcePeriodType := ""
	pt, ok := env["${PERIOD_ID_TYPE}"].(string)
	if !ok {
		return currentSourcePeriod, sourcePeriodType
	}
	switch pt {
	case "${MONTH_PERIOD}", "month_period":
		sourcePeriodType = "month_period"
	case "${DAY_PERIOD}", "day_period":
		sourcePeriodType = "day_period"
	case "${HOUR_PERIOD}", "hour_period":
		sourcePeriodType = "hour_period"
	}

	switch vv := env[pt].(type) {
	case int:
		currentSourcePeriod = vv
	case float64:
		currentSourcePeriod = int(vv)
	case string:
		currentSourcePeriod, _ = strconv.Atoi(vv)
	}
	return currentSourcePeriod, sourcePeriodType
}

type RuleEngineConfig struct {
	MainRuleFile   string            `json:"main_rule_file_name,omitempty"`
	JetStoreConfig map[string]string `json:"jetstore_config,omitempty"`
}

// Read the jetrules .config.json of mainRuleFile and cache its jetstore_config.
// The caller must hold ruleEngineConfigMx.
func loadRuleEngineConfig(mainRuleFile string) (map[string]string, error) {
	var err error
	ruleConfig := &RuleEngineConfig{}
	fileName := strings.TrimSuffix(mainRuleFile, ".jr") + ".config.json"
	basePath := filepath.Join(WorkspaceHome(), WorkspacePrefix())
	filePath := filepath.Join("build", fileName)
	filePath, err = utils.ConfineFilePath(basePath, filePath)
	if err != nil {
		return nil, fmt.Errorf("while confining file path for %s: %v", filePath, err)
	}

	log.Println("Reading Rule Engine config definitions from:", fileName)
	file, err := os.ReadFile(filePath)
	if err != nil {
		err = fmt.Errorf("while reading config.json file (GetRuleEngineConfig):%v", err)
		log.Println(err)
		return nil, err
	}
	err = json.Unmarshal(file, ruleConfig)
	if err != nil {
		err = fmt.Errorf("while unmarshaling config.json (GetRuleEngineConfig):%v", err)
		log.Println(err)
		return nil, err
	}
	ruleEngineConfig[mainRuleFile] = ruleConfig.JetStoreConfig
	return ruleConfig.JetStoreConfig, nil
}

// Get a property of the jetrules .config.json of mainRuleFile.
//
// **The lock is held across the lookup and the load.** The lookup used to be an
// unsynchronised read of `ruleEngineConfig` while `loadRuleEngineConfig` wrote
// it under the lock, so two jetrules pool workers starting together — each reads
// `$max_looping` before its first rule set (`jetrules_pool_worker.go`) — could
// read the map while another wrote it, and the Go runtime aborts the process
// with `fatal error: concurrent map read and map write`. Seen 2026-10-09 on the
// local harness of a client workspace with `pool_size` 10, two runs of six; the traced runs
// had forced `pool_size` 1, which is why it was not seen before. The inner map
// is never written once published, so reading `config[property]` after the
// lock is released is safe.
func GetRuleEngineConfig(mainRuleFile, property string) (string, error) {
	ruleEngineConfigMx.Lock()
	config, ok := ruleEngineConfig[mainRuleFile]
	if !ok {
		var err error
		config, err = loadRuleEngineConfig(mainRuleFile)
		if err != nil {
			ruleEngineConfigMx.Unlock()
			return "", err
		}
	}
	ruleEngineConfigMx.Unlock()
	return config[property], nil
}

// Function to get domain classes info from the local workspace
func GetWorkspaceDomainClasses() (map[string]*rete.ClassNode, error) {
	// Locked for the whole function, and the map published only once it is full.
	// See the note on GetWorkspaceDomainTables.
	domainClassesMx.Lock()
	defer domainClassesMx.Unlock()
	if domainClassesMap != nil {
		return domainClassesMap, nil
	}
	log.Println("Load Domain Classes from local Workspace")
	fpath := fmt.Sprintf("%s/%s/build/classes.json", workspaceHome, wsPrefix)
	log.Println("Reading Domain Classes definitions from:", fpath)
	loaded := make(map[string]*rete.ClassNode)
	file, err := os.ReadFile(fpath)
	if err != nil {
		err = fmt.Errorf("while reading classes.json file (GetWorkspaceDomainClasses):%v", err)
		log.Println(err)
		return nil, err
	}
	if err = json.Unmarshal(file, &loaded); err != nil {
		err = fmt.Errorf("while unmarshaling classes.json (GetWorkspaceDomainClasses):%v", err)
		log.Println(err)
		return nil, err
	}
	domainClassesMap = loaded
	return domainClassesMap, nil
}

// Function to get domain tables info from the local workspace
// **The map is published only when it is full, and the whole function holds the
// lock.** Task: the cold start of 2026-08-31.
//
// This was a double-checked lock with the check on the wrong side of the work:
//
//	if domainTablesMap == nil {          // unsynchronised read
//	    mx.Lock(); defer mx.Unlock()
//	    if domainTablesMap == nil {
//	        domainTablesMap = make(...)  // PUBLISHED EMPTY, then filled
//
// A second goroutine reaching the outer test after that assignment and before
// the unmarshal sees a non-nil map, never takes the lock, and returns an **empty
// cache with a nil error** — so the caller reports "not found in the local
// workspace" about a workspace that is perfectly fine. `GetWorkspaceControl`
// three functions up has always done it correctly, building into a local and
// assigning on success; these three did not.
//
// **Latent for as long as these caches have existed, and armed by turning on the
// image-workspace skip.** `actions_coordinate_cp.go` pre-loads all three via
// `LoadJetrulesCaches` when `didSync` is true, single-threaded, before any worker
// goroutine exists — and that serialisation is what hid this. The skip path
// returns `didSync == false` (`SyncComputePipesWorkspace`), so once the lambda
// started taking its workspace from the image the first load moved into the
// worker pool and six goroutines raced. The log is unambiguous: pool size 6, and
// exactly 5 "cache contains 0 entries" — one winner, five losers.
//
// Locking the whole function rather than repairing the double check: the load
// happens once per execution environment and a mutex acquire is nothing against
// the file read it guards, so the cheap version buys nothing and is what went
// wrong here.
func GetWorkspaceDomainTables() (map[string]*rete.TableNode, error) {
	domainTablesMx.Lock()
	defer domainTablesMx.Unlock()
	if domainTablesMap != nil {
		return domainTablesMap, nil
	}
	loaded := make(map[string]*rete.TableNode)
	fpath := fmt.Sprintf("%s/%s/build/tables.json", workspaceHome, wsPrefix)
	// log.Println("*** Loading Domain Tables definitions from:", fpath)
	file, err := os.ReadFile(fpath)
	if err != nil {
		err = fmt.Errorf("while reading tables.json file (GetWorkspaceDomainTables):%v", err)
		log.Println(err)
		return nil, err
	}
	if err = json.Unmarshal(file, &loaded); err != nil {
		err = fmt.Errorf("while unmarshaling tables.json (GetWorkspaceDomainTables):%v", err)
		log.Println(err)
		return nil, err
	}
	domainTablesMap = loaded
	return domainTablesMap, nil
}

// Function to get the domain properties info from the local workspace
func GetWorkspaceDataProperties() (map[string]*rete.PropertyNode, error) {
	dataPropertyInfoMx.Lock()
	defer dataPropertyInfoMx.Unlock()
	if dataPropertyInfoMap != nil {
		return dataPropertyInfoMap, nil
	}
	loaded := make(map[string]*rete.PropertyNode)
	fpath := fmt.Sprintf("%s/%s/build/properties.json", workspaceHome, wsPrefix)
	// log.Println("Reading Data Properties definitions from:", fpath)
	file, err := os.ReadFile(fpath)
	if err != nil {
		err = fmt.Errorf("while reading properties.json file (GetWorkspaceDataProperties):%v", err)
		log.Println(err)
		return nil, err
	}
	if err = json.Unmarshal(file, &loaded); err != nil {
		err = fmt.Errorf("while unmarshaling properties.json (GetWorkspaceDataProperties):%v", err)
		log.Println(err)
		return nil, err
	}
	dataPropertyInfoMap = loaded
	// log.Printf("*** Data Properties Loaded with %d property definitions", len(dataPropertyInfoMap))
	return dataPropertyInfoMap, nil
}

func GetMultiValueDataProperties(className string) ([]string, error) {
	cache, err := GetWorkspaceDomainTables()
	if err != nil {
		return nil, fmt.Errorf("while getting domain tables from local workspace: %v", err)
	}
	tableInfo := cache[className]
	if tableInfo == nil {
		return nil, fmt.Errorf("error: domain table for class %s is not found in the local workspace, cache contains %d entries", className, len(cache))
	}
	multiValueProperties := make([]string, 0)
	for i := range tableInfo.Columns {
		p := tableInfo.Columns[i]
		// `!p.IsObject` is belt and braces now rather than the rule. It used to
		// be the only thing standing between an object property and this set,
		// and it was the wrong thing: excluding a multi-valued object property
		// here made it look single-valued, and its data was dropped. Object
		// properties no longer reach a flat record at all
		// (`GetDomainProperties`), so nothing gets here to be excluded.
		if p.AsArray && !p.IsObject {
			multiValueProperties = append(multiValueProperties, p.ColumnName)
		}
	}
	// log.Printf("*** Multi-value properties for class %s: %v", className, multiValueProperties)
	return multiValueProperties, nil
}

func GetObjectProperties(className string) ([]string, error) {
	cache, err := GetWorkspaceDomainTables()
	if err != nil {
		return nil, fmt.Errorf("while getting domain tables from local workspace: %v", err)
	}
	tableInfo := cache[className]
	if tableInfo == nil {
		return nil, fmt.Errorf("error: domain table for class %s is not found in the local workspace, cache contains %d entries", className, len(cache))
	}
	objectProperties := make([]string, 0)
	for i := range tableInfo.Columns {
		p := tableInfo.Columns[i]
		if p.IsObject {
			objectProperties = append(objectProperties, p.ColumnName)
		}
	}
	// log.Printf("*** Object properties for class %s: %v", className, objectProperties)
	return objectProperties, nil
}

func GetDataPropertyRdfType(className string) (map[string]string, error) {
	cache, err := GetWorkspaceDomainTables()
	if err != nil {
		return nil, fmt.Errorf("while getting domain tables from local workspace: %v", err)
	}
	tableInfo := cache[className]
	if tableInfo == nil {
		return nil, fmt.Errorf("error: domain table for class %s is not found in the local workspace, cache contains %d entries", className, len(cache))
	}
	property2RdfType := make(map[string]string)
	for i := range tableInfo.Columns {
		p := tableInfo.Columns[i]
		property2RdfType[p.ColumnName] = p.Type
	}
	return property2RdfType, nil
}

// Get the domain properties for className.
// If directPropertiesOnly is true, return only the direct properties
// of the class, not the inherited ones.
// When directPropertiesOnly is false, the return slice will have jets:key and rdf:type at position 0 and 1 resp.
func GetDomainProperties(className string, directPropertitesOnly bool) ([]string, error) {
	var columns []string
	// Get the columns from the local workspace
	if directPropertitesOnly {
		domainClassesMap, err := GetWorkspaceDomainClasses()
		if err != nil {
			return nil, fmt.Errorf("while getting domain classes from local workspace: %v", err)
		}
		classInfo := domainClassesMap[className]
		if classInfo == nil {
			return nil, fmt.Errorf("error: domain class %s is not found in the local workspace", className)
		}
		columns = make([]string, 0, len(classInfo.DataProperties))
		for i := range classInfo.DataProperties {
			columns = append(columns, classInfo.DataProperties[i].Name)
		}
	} else {
		domainTablesMap, err := GetWorkspaceDomainTables()
		if err != nil {
			return nil, fmt.Errorf("while getting domain tables from local workspace: %v", err)
		}
		tableInfo := domainTablesMap[className]
		if tableInfo == nil {
			return nil, fmt.Errorf("error: domain table/class %s is not found in the local workspace", className)
		}
		columns = make([]string, 0, len(tableInfo.Columns)+3)
		columns = append(columns, "jets:key")
		columns = append(columns, "rdf:type")
		columns = append(columns, "jets:source_period_sequence")
		for i := range tableInfo.Columns {
			col := &tableInfo.Columns[i]
			p := col.ColumnName
			switch {
			case p == "jets:key" || p == "rdf:type" || p == "jets:source_period_sequence":
				// skip reserved properties
			case col.IsObject:
				// **An object property is graph structure, not a column.** A flat
				// record carries data properties; the object properties are how
				// the graph is *traversed* when a channel asks for a serialised
				// one, and the serialisation lands in a data property — in
				// `patient_profile.pc.json` the `toon` encoding names
				// `cintel:Claim_Summary`, which is `type: text`, while the two
				// object properties are `type: resource`.
				//
				// Leaving them in is what produced
				// `property cintel:has_Medical_Events is not multi-value but has
				// multiple values ..., setting value to null`: the column reached
				// `extractLiteralValue`, where `GetMultiValueDataProperties`
				// excludes object properties from the multi-value set, so a
				// multi-valued one looked single-valued and its data was dropped.
				// Both halves date from the commit that introduced object
				// properties; see docs/src/content/docs/developer/compute-pipes/notes/.
				//
				// The *derived* list is filtered and `chSpec.Columns` is not — an
				// explicitly listed column is still honoured, which is the escape
				// hatch if one is ever wanted materialised.
			default:
				columns = append(columns, p)
			}
		}
	}
	return columns, nil
}

type InputMappingExpr struct {
	InputColumn           sql.NullString
	DataProperty          string
	CleansingFunctionName sql.NullString
	Argument              sql.NullString
	DefaultValue          sql.NullString
	ErrorMessage          sql.NullString
}

// GetInputMapping reads the mapping definitions of tableName from process_mapping
// for the pipeline execution peKey, cached for that execution only
// (inputMappingEntry): an entry read for another execution is read again.
func GetInputMapping(dbpool *pgxpool.Pool, peKey int, tableName string) ([]InputMappingExpr, error) {
	if v, ok := inputMappingCache.Load(tableName); ok {
		if e := v.(inputMappingEntry); e.peKey == peKey {
			return e.items, nil
		}
	}
	items, err := loadInputMapping(dbpool, tableName)
	if err != nil {
		return nil, err
	}
	inputMappingCache.Store(tableName, inputMappingEntry{peKey: peKey, items: items})
	return items, nil
}

// loadInputMapping reads a mapping table's rows from jetsapi.process_mapping, a
// variable so that a test can stand in for the database.
var loadInputMapping = func(dbpool *pgxpool.Pool, tableName string) ([]InputMappingExpr, error) {
	rows, err := dbpool.Query(context.Background(),
		`SELECT input_column, data_property, function_name, argument, default_value, error_message
		FROM jetsapi.process_mapping WHERE table_name=$1`, tableName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Loop through rows, using Scan to assign column data to struct fields.
	result := make([]InputMappingExpr, 0)
	for rows.Next() {
		var pm InputMappingExpr
		if err := rows.Scan(&pm.InputColumn, &pm.DataProperty, &pm.CleansingFunctionName,
			&pm.Argument, &pm.DefaultValue, &pm.ErrorMessage); err != nil {
			return nil, err
		}
		// validate that we don't have both a default and an error message
		if pm.ErrorMessage.Valid && pm.DefaultValue.Valid {
			if len(pm.DefaultValue.String) > 0 && len(pm.ErrorMessage.String) > 0 {
				log.Printf(
					"WARNING: Cannot have both a default value and an error message in table %s jetsapi.process_mapping\n",
					tableName)
			}
		}
		result = append(result, pm)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// read code value mapping json from source_config and convert it to map[string]string
func GetCodeValueMapping(dbpool *pgxpool.Pool, tableName string) (map[string]map[string]string, error) {
	var mappingJson sql.NullString
	// Get the code value json from source_config table
	stmt := "SELECT code_values_mapping_json FROM jetsapi.source_config WHERE table_name = $1"
	err := dbpool.QueryRow(context.Background(), stmt, tableName).Scan(&mappingJson)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if !mappingJson.Valid {
		return nil, nil
	}
	var codeValueMapping map[string]map[string]string
	if err := json.Unmarshal([]byte(mappingJson.String), &codeValueMapping); err != nil {
		return nil, err
	}
	return codeValueMapping, nil
}
