package jetrules_native_adaptor

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"time"

	"github.com/artisoft-io/jetstore/jets/bridge"
	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file contains the adaptor code to implement JetrulesInterface for the Native rule engine.

// function for compute_pipes.JetRulesFactory
// -------------------------------------------

func (factory *JetRulesFactoryNative) JetRulesName() string {
	return "JetRules Native Engine"
}

func (factory *JetRulesFactoryNative) ClearCache() bool {
	// No cache to clear for Native rules engine
	return true
}

func (factory *JetRulesFactoryNative) NewJetRuleEngine(_ *pgxpool.Pool, processName string, isDebug bool) (compute_pipes.JetRuleEngine, error) {

	jsHdhle, err := bridge.LoadJetRulesWithReferenceDb(processName, workspace.WorkspaceDbPath(), workspace.LookupDbPath(),
		factory.referenceDb)
	if err != nil {
		return nil, fmt.Errorf("while loading the rule engine for process %s: %w", processName, err)
	}
	// Load the meta graph triples for the native engine
	wc, err := compute_pipes.GetWorkspaceControl()
	if err != nil {
		jsHdhle.ReleaseJetRules()
		return nil, fmt.Errorf("while loading workspace control: %v", err)
	}
	// The handle loads every rule set of the workspace, and one that reads a table
	// of the reference database does not load when the file cannot be opened, while
	// the others do: the process fails here, as it did at load until 2026-12-08, only
	// when one of its own rule sets is that one. A name the workspace does not have
	// is refused when a session is asked for, as before.
	ruleSets := wc.RuleFileNames(processName)
	if len(ruleSets) == 0 {
		ruleSets = []string{processName}
	}
	for _, rs := range ruleSets {
		if err := jsHdhle.CheckRuleSet(rs); err != nil && !errors.Is(err, bridge.ErrRuleSetNotFound) {
			jsHdhle.ReleaseJetRules()
			return nil, fmt.Errorf("while loading the rule engine for process %s: %w", processName, err)
		}
	}
	isRuleset := 1
	if wc.IsRuleSequence(processName) {
		isRuleset = 0
	}
	_, err = jsHdhle.LoadProcessMetaTriples(processName, isRuleset)
	if err != nil {
		// The handle holds the workspace.db connections, release it rather than drop it
		jsHdhle.ReleaseJetRules()
		return nil, fmt.Errorf("while loading meta triples for process %s: %v", processName, err)
	}
	ruleEngine := &JetRuleEngineNative{
		processName: processName,
		factory:     factory,
		js:          jsHdhle,
		isDebug:     isDebug,
	}
	return ruleEngine, nil
}

// function for compute_pipes.JetRuleEngine
// -------------------------------------------

func (engine *JetRuleEngineNative) MainRuleFile() string {
	return engine.processName
}

// JetResources is built once, by the first caller. Every session of a pool calls it,
// from its own goroutine, on the one engine they share.
func (engine *JetRuleEngineNative) JetResources() *compute_pipes.JetResources {
	engine.jetResourcesOnce.Do(func() {
		engine.jetResources = compute_pipes.NewJetResources(engine.GetMetaResourceManager())
	})
	return engine.jetResources
}

func (engine *JetRuleEngineNative) Insert(s, p, o compute_pipes.RdfNode) error {
	sNative, pNative, oNative, err := toSPO(s, p, o)
	if err != nil {
		return err
	}
	_, err = engine.js.InsertRuleConfig(sNative, pNative, oNative)
	return err
}

func (engine *JetRuleEngineNative) GetMetaResourceManager() compute_pipes.JetResourceManager {
	return &JetResourceManagerNative{
		js: engine.js,
	}
}

func (engine *JetRuleEngineNative) NewRdfSession() (compute_pipes.JetRdfSession, error) {
	rdfSession, err := engine.js.NewRDFSession()
	if err != nil {
		return nil, err
	}
	return &JetRdfSessionNative{
		re:         engine,
		rdfSession: rdfSession,
	}, nil
}

func (engine *JetRuleEngineNative) Release() error {
	engine.factory.ClearCache()
	return engine.js.ReleaseJetRules()
}

// function for compute_pipes.JetResourceManager
// -------------------------------------------

// A literal or resource the engine did not create. Each New* below is a
// compute_pipes.JetResourceManager method, which returns a node and no error, so the
// error cannot be returned from it without changing the interface and its callers,
// some 250 in compute_pipes, the rules test harness, the benchmark and their tests.
// Until 2026-11-27 each discarded it (node, _ = ...) and returned a node holding
// nothing: its Type was "" and its Value nil, an Insert with it failed with the
// engine's bare return code, and nothing said which value or why. The bridge fails
// such a call for a meta literal or resource made
// after the first RDF session opened (the meta graph is locked by then, and only an
// existing one is returned) and for a date it cannot read.
//
// Now the error is logged with the value, once, when the node is made, and the node
// carries it: Err() returns it (compute_pipes.NodeErr reads it, and ParseRdfNodeValue
// and NewRdfNode return it); Insert, Erase and Retract return it; Contains and
// ContainsSP are false; GetObject is nil; and FindSPO, FindSP and FindS match nothing.

// NodeCreationError is the error a node the engine did not create carries.
type NodeCreationError struct {
	Kind  string // "text literal", "resource", ...
	Value string // the value asked for, as text, cut at maxLoggedValue
	Err   error  // the bridge's error
}

const maxLoggedValue = 200

func (e *NodeCreationError) Error() string {
	return fmt.Sprintf("the rule engine did not create the %s %s: %v", e.Kind, e.Value, e.Err)
}

func (e *NodeCreationError) Unwrap() error { return e.Err }

// newNode wraps what the bridge returned: the node, or the error and the value.
func newNode(node *bridge.Resource, err error, kind string, value any) *RdfNodeNative {
	if err == nil {
		return &RdfNodeNative{node: node}
	}
	text := fmt.Sprintf("%v", value)
	if r := []rune(text); len(r) > maxLoggedValue {
		text = string(r[:maxLoggedValue]) + "..."
	}
	if _, isText := value.(string); isText {
		text = fmt.Sprintf("%q", text)
	}
	cerr := &NodeCreationError{Kind: kind, Value: text, Err: err}
	log.Printf("jetrules native: %v", cerr)
	return &RdfNodeNative{err: cerr}
}

func (rm *JetResourceManagerNative) RdfNull() compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewNull()
		return newNode(node, err, "null", "null")
	}
	node, err := rm.js.NewNull()
	return newNode(node, err, "null", "null")
}

func (rm *JetResourceManagerNative) CreateBNode(key int) compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewBlankNode(key)
		return newNode(node, err, "blank node", key)
	}
	node, err := rm.js.NewBlankNode(key)
	return newNode(node, err, "blank node", key)
}

func (rm *JetResourceManagerNative) NewDateLiteral(date string) compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewDateLiteral(date)
		return newNode(node, err, "date literal", date)
	}
	node, err := rm.js.NewDateLiteral(date)
	return newNode(node, err, "date literal", date)
}

func (rm *JetResourceManagerNative) NewDateDetails(year, month, day int) compute_pipes.RdfNode {
	value := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewDateDetails(year, month, day)
		return newNode(node, err, "date literal", value)
	}
	node, err := rm.js.NewDateDetails(year, month, day)
	return newNode(node, err, "date literal", value)
}

func (rm *JetResourceManagerNative) NewDatetimeLiteral(date string) compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewDatetimeLiteral(date)
		return newNode(node, err, "datetime literal", date)
	}
	node, err := rm.js.NewDatetimeLiteral(date)
	return newNode(node, err, "datetime literal", date)
}

func (rm *JetResourceManagerNative) NewDatetimeDetails(year, month, day, hour, min, sec int) compute_pipes.RdfNode {
	value := fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d", year, month, day, hour, min, sec)
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewDatetimeDetails(year, month, day, hour, min, sec)
		return newNode(node, err, "datetime literal", value)
	}
	node, err := rm.js.NewDatetimeDetails(year, month, day, hour, min, sec)
	return newNode(node, err, "datetime literal", value)
}

func (rm *JetResourceManagerNative) NewDoubleLiteral(x float64) compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewDoubleLiteral(x)
		return newNode(node, err, "double literal", x)
	}
	node, err := rm.js.NewDoubleLiteral(x)
	return newNode(node, err, "double literal", x)
}

// NewIntLiteral makes an int32 literal when data fits in 32 bits, as it always
// did, and an int64 literal when it does not, which the bridge's int32 call
// truncated. Only a value that does not fit
// changes: C++ holds int32 and int64 as different resources, so a rule's
// constant 5 matches an int32 5 and not an int64 one, and every value that fits
// keeps its type.
func (rm *JetResourceManagerNative) NewIntLiteral(data int) compute_pipes.RdfNode {
	var node *bridge.Resource
	var err error
	fits := data >= math.MinInt32 && data <= math.MaxInt32
	switch {
	case rm.rdfs != nil && fits:
		node, err = rm.rdfs.NewIntLiteral(data)
	case rm.rdfs != nil:
		node, err = rm.rdfs.NewLongLiteral(int64(data))
	case fits:
		node, err = rm.js.NewIntLiteral(data)
	default:
		node, err = rm.js.NewLongLiteral(data)
	}
	return newNode(node, err, "int literal", data)
}

// NewUIntLiteral makes a uint32 literal when data fits in 32 bits and a uint64
// one when it does not, for NewIntLiteral's reason.
func (rm *JetResourceManagerNative) NewUIntLiteral(data uint) compute_pipes.RdfNode {
	var node *bridge.Resource
	var err error
	fits := data <= math.MaxUint32
	switch {
	case rm.rdfs != nil && fits:
		node, err = rm.rdfs.NewUIntLiteral(data)
	case rm.rdfs != nil:
		node, err = rm.rdfs.NewULongLiteral(uint64(data))
	case fits:
		node, err = rm.js.NewUIntLiteral(data)
	default:
		node, err = rm.js.NewULongLiteral(data)
	}
	return newNode(node, err, "uint literal", data)
}

func (rm *JetResourceManagerNative) NewResource(name string) compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewResource(name)
		return newNode(node, err, "resource", name)
	}
	node, err := rm.js.NewResource(name)
	return newNode(node, err, "resource", name)
}

func (rm *JetResourceManagerNative) NewTextLiteral(data string) compute_pipes.RdfNode {
	if rm.rdfs != nil {
		node, err := rm.rdfs.NewTextLiteral(data)
		return newNode(node, err, "text literal", data)
	}
	node, err := rm.js.NewTextLiteral(data)
	return newNode(node, err, "text literal", data)
}

// function for compute_pipes.JetRdfSession
// -----------------------------------------

func (ses *JetRdfSessionNative) GetResourceManager() compute_pipes.JetResourceManager {
	return &JetResourceManagerNative{
		js:   ses.re.js,
		rdfs: ses.rdfSession,
	}
}

func (ses *JetRdfSessionNative) JetResources() *compute_pipes.JetResources {
	return ses.re.JetResources()
}

func (ses *JetRdfSessionNative) NewReteSession(ruleset string) (compute_pipes.JetReteSession, error) {
	reteSession, err := ses.re.js.NewReteSession(ses.rdfSession, ruleset)
	if err != nil {
		return nil, err
	}
	ses.rs = reteSession
	hdl := &JetReteSessionNative{
		rdfSession:  ses.rdfSession,
		reteSession: reteSession,
		ruleset:     ruleset,
	}
	hdl.rdfSessionHdl = ses
	return hdl, nil
}

func toSPO(s, p, o compute_pipes.RdfNode) (*bridge.Resource, *bridge.Resource, *bridge.Resource, error) {
	var u, v, w *bridge.Resource
	if s != nil {
		u2, ok := s.Hdle().(*RdfNodeNative)
		if !ok {
			return nil, nil, nil, fmt.Errorf("toSPO: invalid subject node")
		}
		if u2 != nil && u2.err != nil {
			return nil, nil, nil, fmt.Errorf("subject: %w", u2.err)
		}
		u = u2.node
	}
	if p != nil {
		v2, ok := p.Hdle().(*RdfNodeNative)
		if !ok {
			return nil, nil, nil, fmt.Errorf("toSPO: invalid predicate node")
		}
		if v2 != nil && v2.err != nil {
			return nil, nil, nil, fmt.Errorf("predicate: %w", v2.err)
		}
		v = v2.node
	}
	if o != nil {
		w2, ok := o.Hdle().(*RdfNodeNative)
		if !ok {
			return nil, nil, nil, fmt.Errorf("toSPO: invalid object node")
		}
		if w2 != nil && w2.err != nil {
			return nil, nil, nil, fmt.Errorf("object: %w", w2.err)
		}
		w = w2.node
	}
	return u, v, w, nil
}

// notCreated is whether err is a node the engine did not create, which a find
// matches nothing for, without asking the engine about a handle it never made.
func notCreated(err error) bool {
	var cerr *NodeCreationError
	return errors.As(err, &cerr)
}

func (ses *JetRdfSessionNative) Insert(s, p, o compute_pipes.RdfNode) error {
	sNative, pNative, oNative, err := toSPO(s, p, o)
	if err != nil {
		return err
	}
	c, err := ses.rdfSession.Insert(sNative, pNative, oNative)
	ses.insertCounter += c
	return err
}

func (ses *JetRdfSessionNative) Erase(s, p, o compute_pipes.RdfNode) (bool, error) {
	sNative, pNative, oNative, err := toSPO(s, p, o)
	if err != nil {
		return false, err
	}
	var b int
	b, err = ses.rdfSession.Erase(sNative, pNative, oNative)
	return b > 0, err
}

// Retract deletes an asserted fact, as the interface method says: it is the
// session's erase, which removes the triple from the asserted and the inferred
// graphs and tells the rete.
func (ses *JetRdfSessionNative) Retract(s, p, o compute_pipes.RdfNode) (bool, error) {
	sNative, pNative, oNative, err := toSPO(s, p, o)
	if err != nil {
		return false, err
	}
	b, err := ses.rdfSession.Erase(sNative, pNative, oNative)
	return b > 0, err
}

func (ses *JetRdfSessionNative) Contains(s, p, o compute_pipes.RdfNode) bool {
	sNative, pNative, oNative, err := toSPO(s, p, o)
	if err != nil {
		return false
	}
	b, err := ses.rdfSession.Contains(sNative, pNative, oNative)
	if err != nil {
		log.Printf("Error in Contains: %v", err)
		return false
	}
	return b > 0
}

func (ses *JetRdfSessionNative) ContainsSP(s, p compute_pipes.RdfNode) bool {
	sNative, pNative, _, err := toSPO(s, p, nil)
	if err != nil {
		return false
	}
	b, err := ses.rdfSession.ContainsSP(sNative, pNative)
	if err != nil {
		log.Printf("Error in ContainsSP: %v", err)
		return false
	}
	return b > 0
}

func (ses *JetRdfSessionNative) GetObject(s, p compute_pipes.RdfNode) compute_pipes.RdfNode {
	sNative, pNative, _, err := toSPO(s, p, nil)
	if err != nil {
		return nil
	}
	node, err := ses.rdfSession.GetObject(sNative, pNative)
	if err != nil {
		return nil
	}
	return &RdfNodeNative{
		node: node,
	}
}

func (ses *JetRdfSessionNative) FindSPO(s, p, o compute_pipes.RdfNode) compute_pipes.TripleIterator {
	sNative, pNative, oNative, err := toSPO(s, p, o)
	if notCreated(err) {
		return &TripleIteratorNative{}
	}
	if err != nil {
		return nil
	}
	itor, err := ses.rdfSession.Find(sNative, pNative, oNative)
	if err != nil {
		return nil
	}
	// The null comes from the RDF session, not ses.rs: ses.rs is nil until the
	// first NewReteSession, and the four Find methods dereferenced it until
	// 2026-10-20, so a Find before any rete session panicked.
	null, _ := ses.rdfSession.NewNull()
	return NewTripleIteratorNative(itor, null)
}

func (ses *JetRdfSessionNative) FindSP(s, p compute_pipes.RdfNode) compute_pipes.TripleIterator {
	sNative, pNative, _, err := toSPO(s, p, nil)
	if notCreated(err) {
		return &TripleIteratorNative{}
	}
	if err != nil {
		return nil
	}
	itor, err := ses.rdfSession.Find_sp(sNative, pNative)
	if err != nil {
		return nil
	}
	null, _ := ses.rdfSession.NewNull()
	return NewTripleIteratorNative(itor, null)
}

func (ses *JetRdfSessionNative) FindS(s compute_pipes.RdfNode) compute_pipes.TripleIterator {
	sNative, _, _, err := toSPO(s, nil, nil)
	if notCreated(err) {
		return &TripleIteratorNative{}
	}
	if err != nil {
		return nil
	}
	itor, err := ses.rdfSession.Find_s(sNative)
	if err != nil {
		return nil
	}
	null, _ := ses.rdfSession.NewNull()
	return NewTripleIteratorNative(itor, null)
}

func (ses *JetRdfSessionNative) Find() compute_pipes.TripleIterator {
	itor, err := ses.rdfSession.FindAll()
	if err != nil {
		return nil
	}
	null, _ := ses.rdfSession.NewNull()
	return NewTripleIteratorNative(itor, null)
}

func (ses *JetRdfSessionNative) EncodeRdfSession() string {
	if ses.rdfSession == nil {
		return ""
	}

	enc, err := ses.encodeSession()
	if err != nil {
		enc = map[string]any{"error": err.Error()}
	}
	r, _ := json.Marshal(enc)
	return string(r)
}

// Returns map[string]any which is
//
//	   {
//	     "rdf_types": string (json of [][]string),
//		    "entity_key_by_type": map[string]string (json of [][]string),
//	     "entity_details_by_key": map[string]string (json of [][]string),
//	   }
//
// rdf_type: JetModel ([][]string): List of rdf:type, single column model
// entity_key_by_type: Map[rdf:type]JetModel: JetModel is list of jet:key, single column model
// entity_details_by_key: Map[jets:key]EncodedJetModel,
// where EncodedJetModel is encoded json of JetModel ([][]string): List of ["property", "value", "value.type"] of obj w/ jets:key, 2 columns JetModel
// If there is an error, it returns a map with only one key "error" and the error message as value.
func (ses *JetRdfSessionNative) encodeSession() (map[string]any, error) {
	if ses.rdfSession == nil {
		return nil, fmt.Errorf("EncodeRdfSession (native): error rdfSession cannot be nil")
	}

	// Set of rdf:type
	rdfTypeSet := make(map[string]bool)

	// Set of entity
	entitySet := make(map[string]*bridge.Resource)

	// Map of rdf:key by rdf:type: map[rdf:type][]rdf:key
	entityKeyByType := make(map[string]*[][]string)

	ri := ses.re.JetResources()
	// Create the rdf_type (rdfTypeSet) and entity_key_by_type (entityKeyByType) data structures
	ctor, err := ses.rdfSession.Find(nil, ri.Rdf__type.Hdle().(*RdfNodeNative).node, nil)
	if err != nil {
		return nil, fmt.Errorf("while calling Find(nil, ri.rdf__type, nil) on rdfSession: %v", err)
	}
	for !ctor.IsEnd() {
		entity := ctor.GetSubject()
		entityName, _ := entity.AsText()

		rdfType, _ := ctor.GetObject().AsText()
		rdfTypeSet[rdfType] = true
		entitySet[entityName] = entity
		entities := entityKeyByType[rdfType]
		if entities == nil {
			entities = &[][]string{}
			entityKeyByType[rdfType] = entities
		}
		*entities = append(*entities, []string{entityName})
		ctor.Next()
	}
	ctor.ReleaseIterator()

	// Now create the entity_details_by_key: Map[jets:key]*[][]string
	entityDetailsByKey := make(map[string]*[][]string)
	for entityKey, entity := range entitySet {
		ctor, err := ses.rdfSession.Find_s(entity)
		if err != nil {
			return nil, fmt.Errorf("while calling Find_s(entity) on rdfSession: %v", err)
		}
		for !ctor.IsEnd() {
			propertyName, _ := ctor.GetPredicate().AsText()
			value := ctor.GetObject()
			valueType := value.GetTypeName()
			model := entityDetailsByKey[entityKey]
			if model == nil {
				model = &[][]string{}
				entityDetailsByKey[entityKey] = model
			}
			*model = append(*model, []string{propertyName, value.AsTextSilent(), valueType})
			ctor.Next()
		}
		ctor.ReleaseIterator()
	}

	// Put all the results in the output map
	results := make(map[string]any)

	// Package rdfTypeSet
	rdfTypesResult := make([][]string, 0)
	for rdfType := range rdfTypeSet {
		rdfTypesResult = append(rdfTypesResult, []string{rdfType})
	}
	sort.Slice(rdfTypesResult, func(i, j int) bool {
		return rdfTypesResult[i][0] < rdfTypesResult[j][0]
	})
	r, err := json.Marshal(rdfTypesResult)
	if err != nil {
		return nil, err
	}
	results["rdf_types"] = string(r)

	// Package entityKeyByType
	entityKeyByTypeResult := make(map[string]string)
	for rdfType, keys := range entityKeyByType {
		sort.Slice(*keys, func(i, j int) bool {
			return (*keys)[i][0] < (*keys)[j][0]
		})
		r, err := json.Marshal(*keys)
		if err != nil {
			return nil, err
		}
		entityKeyByTypeResult[rdfType] = string(r)
	}
	results["entity_key_by_type"] = entityKeyByTypeResult

	// Package entityDetailsByKey
	entityDetailsByKeyResult := make(map[string]string)
	for key, details := range entityDetailsByKey {
		sort.Slice(*details, func(i, j int) bool {
			if (*details)[i][0] == (*details)[j][0] {
				if (*details)[i][1] == (*details)[j][1] {
					return (*details)[i][2] < (*details)[j][2]
				}
				return (*details)[i][1] < (*details)[j][1]
			}
			return (*details)[i][0] < (*details)[j][0]
		})
		r, err := json.Marshal(*details)
		if err != nil {
			return nil, err
		}
		entityDetailsByKeyResult[key] = string(r)
	}
	results["entity_details_by_key"] = entityDetailsByKeyResult
	return results, nil
}

func (ses *JetRdfSessionNative) Release() error {
	if ses.rdfSession != nil {
		ses.rdfSession.ReleaseRDFSession()
		ses.rdfSession = nil
	}
	return nil
}

// function for compute_pipes.JetReteSession
// -------------------------------------------

func (ses *JetReteSessionNative) ExecuteRules() error {

	if ses.rdfSessionHdl.re.isDebug {
		log.Printf("Calling ExecuteRules, inserted %d triples :: %s", ses.rdfSessionHdl.insertCounter, ses.ruleset)
	}
	msg, err := ses.reteSession.ExecuteRules()
	if err != nil {
		ses.executeErrorCounter++
		err = fmt.Errorf("%s: %v", msg, err)
		log.Printf("Error in ExecuteRules: %v", err)
		return err
	}
	ses.executeCounter++
	return nil
}

func (ses *JetReteSessionNative) Release() error {
	if ses.reteSession != nil {
		ses.reteSession.ReleaseReteSession()
		ses.reteSession = nil
	}
	return nil
}

// function for compute_pipes.TripleIterator
// -------------------------------------------

// A TripleIteratorNative with no iterator is empty: the find of a node the engine
// did not create.
func (i *TripleIteratorNative) Next() bool {
	if i.iterator == nil {
		return false
	}
	return i.iterator.Next()
}

func (i *TripleIteratorNative) Value() [3]compute_pipes.RdfNode {
	if i.iterator == nil || i.iterator.IsEnd() {
		return [3]compute_pipes.RdfNode{
			&RdfNodeNative{node: i.null},
			&RdfNodeNative{node: i.null},
			&RdfNodeNative{node: i.null},
		}
	}
	return [3]compute_pipes.RdfNode{
		&RdfNodeNative{node: i.iterator.GetSubject()},
		&RdfNodeNative{node: i.iterator.GetPredicate()},
		&RdfNodeNative{node: i.iterator.GetObject()},
	}
}

func (it *TripleIteratorNative) IsEnd() bool {
	return it.iterator == nil || it.iterator.IsEnd()
}

func (it *TripleIteratorNative) GetSubject() compute_pipes.RdfNode {
	if it.iterator == nil {
		return &RdfNodeNative{}
	}
	return &RdfNodeNative{
		node: it.iterator.GetSubject(),
	}
}

func (it *TripleIteratorNative) GetPredicate() compute_pipes.RdfNode {
	if it.iterator == nil {
		return &RdfNodeNative{}
	}
	return &RdfNodeNative{
		node: it.iterator.GetPredicate(),
	}
}

// PredicateKey is NodeKey of GetPredicate without making the node
// (compute_pipes.PredicateKeyer): one call into the engine, no allocation.
func (it *TripleIteratorNative) PredicateKey() any {
	if it.iterator == nil {
		return nil
	}
	return it.iterator.PredicateKey()
}

func (it *TripleIteratorNative) GetObject() compute_pipes.RdfNode {
	if it.iterator == nil {
		return &RdfNodeNative{}
	}
	return &RdfNodeNative{
		node: it.iterator.GetObject(),
	}
}

func (it *TripleIteratorNative) Release() error {
	if it.iterator != nil {
		return it.iterator.ReleaseIterator()
	}
	return nil
}

// function for compute_pipes.RdfNode
// -------------------------------------------

func (n *RdfNodeNative) Hdle() any {
	return n
}

// ObserveVertices is compute_pipes.VertexObserver: what each vertex of the rule
// set's network holds, read from the C++ session (get_vertex_observations).
func (rs *JetReteSessionNative) ObserveVertices() ([]compute_pipes.VertexObservation, error) {
	obs, err := rs.reteSession.ObserveVertices()
	if err != nil {
		return nil, err
	}
	out := make([]compute_pipes.VertexObservation, len(obs))
	for i, o := range obs {
		out[i] = compute_pipes.VertexObservation{Vertex: o.Vertex, RowsNow: o.RowsNow, RowsPeak: o.RowsPeak,
			Inferred: o.Inferred, Retracted: o.Retracted}
	}
	return out, nil
}

var _ compute_pipes.VertexObserver = (*JetReteSessionNative)(nil)

// IsNil is true for the null node, and for a node that holds nothing: GetObject
// returns one when the session has no object (bridge GetObject's nil, nil), which
// IsNil once dereferenced.
func (n *RdfNodeNative) IsNil() bool {
	if n == nil || n.node == nil {
		return true
	}
	return n.node.GetType() == 0
}

func (n *RdfNodeNative) Type() string {
	if n == nil || n.node == nil {
		return "null"
	}
	return n.node.GetTypeName()
}

func (n *RdfNodeNative) Value() any {
	if n == nil || n.node == nil {
		return nil
	}
	if n.node.GetType() == 1 {
		// a blank node, as the Go adaptor gives it
		key, err := n.node.GetBlankNodeKey()
		if err != nil {
			log.Printf("Error getting value from RdfNodeNative: %v", err)
			return nil
		}
		return rdf.BlankNode{Key: key}
	}
	value, err := n.node.AsInterface("")
	if err != nil {
		log.Printf("Error getting value from RdfNodeNative: %v", err)
		return nil
	}
	switch n.node.GetType() {
	case 9: // date
		switch v := value.(type) {
		case time.Time:
			value = rdf.LDate{
				Date: &v,
			}
		case *time.Time:
			value = rdf.LDate{
				Date: v,
			}
		case string:
			value = v
			// value, err = rdf.ParseDate(v)
			// if err != nil {
			// 	log.Printf("Error parsing date value from string '%s': %v", v, err)
			// 	return nil
			// }
		default:
			log.Printf("Error converting date value from %T to rdf.LDate", value)
			return nil
		}
	case 10: // datetime
		switch v := value.(type) {
		case time.Time:
			value = rdf.LDatetime{
				Datetime: &v,
			}
		case *time.Time:
			value = rdf.LDatetime{
				Datetime: v,
			}
		case string:
			value = v
			// value, err = rdf.ParseDatetime(v)
			// if err != nil {
			// 	log.Printf("Error parsing datetime value from string '%s': %v", v, err)
			// 	return nil
			// }
		default:
			log.Printf("Error converting datetime value from %T to rdf.LDatetime", value)
			return nil
		}
	}
	return value
}

func (n *RdfNodeNative) String() string {
	if n == nil || n.node == nil {
		return ""
	}
	v, _ := n.node.AsText()
	return v
}

// Err is the error of a node the engine did not create, nil otherwise
// (compute_pipes.NodeErrer).
func (n *RdfNodeNative) Err() error {
	if n == nil {
		return nil
	}
	return n.err
}

// Equals compares the engine's handles: every read allocates a new
// *bridge.Resource, so comparing those was false for the same node.
func (n *RdfNodeNative) Equals(other compute_pipes.RdfNode) bool {
	if other == nil {
		return false
	}
	otherNodeNative, ok := other.Hdle().(*RdfNodeNative)
	if !ok || n == nil || otherNodeNative == nil || n.node == nil || otherNodeNative.node == nil {
		return false
	}
	return n.node.SameAs(otherNodeNative.node)
}

// NodeKey is the node's identity key (compute_pipes.NodeKeyer): the engine's
// handle, equal exactly when Equals is true. Nil for no node.
func (n *RdfNodeNative) NodeKey() any {
	if n == nil || n.node == nil {
		return nil
	}
	return n.node.Key()
}
