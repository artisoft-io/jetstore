package jetrules_native_adaptor

import (
	"sync"

	"github.com/artisoft-io/jetstore/jets/bridge"
	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// This file contains the adaptor code to implement JetrulesInterface for the Native rule engine.

// Implementation types for cpipes facade types
type JetRulesFactoryNative struct {
	// referenceDb is the reference database the engines read, "" for the engine's
	// default (JETS_REFERENCE_DB, else the image's /jets_reference/reference.db)
	referenceDb string
}

func NewJetRulesFactory() compute_pipes.JetRulesFactory {
	return &JetRulesFactoryNative{}
}

// WithReferenceDb is a factory whose engines read the reference database at path
// rather than the default one; "" is the default. The rules unit-test harness uses
// it for a test that names its own reference database.
func (factory *JetRulesFactoryNative) WithReferenceDb(path string) compute_pipes.JetRulesFactory {
	return &JetRulesFactoryNative{referenceDb: path}
}

type JetRuleEngineNative struct {
	factory      *JetRulesFactoryNative
	jetResources *compute_pipes.JetResources
	processName  string
	js           *bridge.JetStore
	isDebug      bool

	// jetResourcesOnce guards jetResources, which the sessions of a pool share
	jetResourcesOnce sync.Once
}

type RdfNodeNative struct {
	node *bridge.Resource
	// err is why the engine did not create the node (NodeCreationError), and
	// node is nil; nil for a node it created
	err error
}

type JetResourceManagerNative struct {
	js *bridge.JetStore // metadata resources
	// session-based resources, made through the RDF session: through the rete
	// session they fell back to js until the first rete session existed, and the
	// meta graph is locked by then
	rdfs *bridge.RDFSession
}

type JetRdfSessionNative struct {
	re            *JetRuleEngineNative
	rdfSession    *bridge.RDFSession
	rs            *bridge.ReteSession
	insertCounter int
	isDebug       bool
}

type JetReteSessionNative struct {
	rdfSession          *bridge.RDFSession
	reteSession         *bridge.ReteSession
	rdfSessionHdl       *JetRdfSessionNative
	ruleset             string
	executeErrorCounter int
	executeCounter      int
}

type TripleIteratorNative struct {
	null     *bridge.Resource
	iterator *bridge.RSIterator
}

func NewTripleIteratorNative(itor *bridge.RSIterator, null *bridge.Resource) *TripleIteratorNative {
	t3Itor := &TripleIteratorNative{
		iterator: itor,
		null:     null,
	}
	return t3Itor
}
