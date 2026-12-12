package compiler

import (
	"strings"

	"github.com/artisoft-io/jetstore/jets/compilerv2/parser"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/stack"
)

// This file contains the object model for the JetRule compiler
// to support the resource parsing, transforming, and validating
// The domain object model is in rete package (see rete_meta_store_model.go)

// JetRuleListener to build the tree
// currentRuleVarByValue is a map of variable Value (original name) to ResourceNode,
// rule level for first encounter of the variable, aka isBinded = false.
// currentRuleBindedVarByValue is a map of variable Value (original name) to ResourceNode,
// rule level for subsequent encounters of the variable, aka isBinded = true.
type JetRuleListener struct {
	*parser.BaseJetRuleListener
	// Input
	mainRuleFileName string
	basePath         string

	// Parse Tree Output
	outJsonFileName string
	jetRuleModel    *rete.JetruleModel

	// WorkspaceResourceManager
	autoAddResources bool
	resourceManager  *ResourceManager
	classesByName    map[string]*rete.ClassNode
	// The buffer's declarations by name, read before the walk (declarations.go),
	// for a name used before the walk reaches its declaration
	declarations map[string]*rete.ResourceNode

	// Internal state
	currentRuleFileName       string
	currentClass              *rete.ClassNode
	currentRuleSequence       *rete.RuleSequence
	currentLookupTableColumns []rete.LookupTableColumn
	currentRuleProperties     map[string]string
	currentRuleAntecedents    []*rete.RuleTerm
	currentRuleConsequents    []*rete.RuleTerm
	currentJetruleNode        *rete.JetruleNode
	currentRuleVarByValue     map[string]*rete.ResourceNode
	// stack to build expressions in Antecedents and Consequents
	inProgressExpr *stack.Stack[rete.ExpressionNode]
	// Collected temp var nodes, collected from currentRuleVarByValue
	collectedTempVarNodes []*rete.ResourceNode
	// The files the main rule file includes, directly or through another
	// included file, in the order the reader put them in the buffer: each
	// source_file directive names one, and a name other than the main rule
	// file's is appended the first time it is seen. workspace.db records them
	// in main_support_files.
	includedFiles []string

	// Logs
	parseLog *strings.Builder
	errorLog *strings.Builder
	// Structured form of what errorLog carries as text; see diagnostic.go.
	// Shared with the ANTLR error listener, which is the only producer that
	// has a position to record.
	diagnostics *diagnosticSink
	trace       bool
	// ruleFileReader maps a buffer line to the authored file and line, and
	// currentLine is the buffer line of the parse node entered last; together
	// they let LogErrorAt say where a semantic error is. Nil when a buffer is
	// compiled directly.
	ruleFileReader *RuleFileReader
	currentLine    int

	// The cost order (jet_rule_listener_cost_order.go). statisticsFile is empty
	// when the workspace has no statistics; statistics is nil when it has them
	// and not for this rule set. Either way rules are ordered by score.
	statisticsFile string
	statistics     RuleSetStatistics
	costTrace      bool
	costReport     costOrderReport
}

func NewJetRuleListener(basePath string, mainRuleFileName string) *JetRuleListener {
	outJsonFileName := strings.TrimSuffix(mainRuleFileName, ".jetrule") + ".json"
	l := &JetRuleListener{
		mainRuleFileName:      mainRuleFileName,
		basePath:              basePath,
		outJsonFileName:       outJsonFileName,
		jetRuleModel:          rete.NewJetruleModel(mainRuleFileName),
		resourceManager:       NewResourceManager(),
		classesByName:         make(map[string]*rete.ClassNode),
		currentRuleVarByValue: make(map[string]*rete.ResourceNode),
		collectedTempVarNodes: make([]*rete.ResourceNode, 0),
		parseLog:              &strings.Builder{},
		errorLog:              &strings.Builder{},
		diagnostics:           &diagnosticSink{},
	}
	l.AddR("jets:client")
	l.AddR("jets:completed")
	l.AddR("jets:currentSourcePeriod")
	l.AddR("jets:currentSourcePeriodDate")
	l.AddR("jets:entity_property")
	l.AddR("jets:exception")
	l.AddR("jets:from")
	l.AddR("jets:InputRecord")
	l.AddR("jets:iState")
	l.AddR("jets:key")
	l.AddR("jets:length")
	l.AddR("jets:lookup_multi_rows")
	l.AddR("jets:lookup_row")
	l.AddR("jets:loop")
	l.AddR("jets:max_vertex_visits")
	l.AddR("jets:operator")
	l.AddR("jets:org")
	l.AddR("jets:range_value")
	l.AddR("jets:replace_chars")
	l.AddR("jets:replace_with")
	l.AddR("jets:row_id")
	l.AddR("jets:ruleTag")
	l.AddR("jets:source_period_sequence")
	l.AddR("jets:sourcePeriodType")
	l.AddR("jets:State")
	l.AddR("jets:value_property")
	l.AddR("rdf:type")
	return l
}

// ResourceManager manages the resources in the model
// during the model compilation process performed by the JetRuleListener
// Resources are stored in a map with key as "type|value" to ensure uniqueness (does not applies to ?var)
// ResourceById is a map of resources by their Id; a resource with no Id, an inline
// literal, is not in it
// ResourceByKey is a map of resources by their Key
// see jet_rule_listener_utility.go for usage
type ResourceManager struct {
	NextKey       int
	Resources     map[string]*rete.ResourceNode
	ResourceById  map[string]*rete.ResourceNode
	ResourceByKey map[int]*rete.ResourceNode
}

func NewResourceManager() *ResourceManager {
	return &ResourceManager{
		NextKey:       1,
		Resources:     make(map[string]*rete.ResourceNode),
		ResourceById:  make(map[string]*rete.ResourceNode),
		ResourceByKey: make(map[int]*rete.ResourceNode),
	}
}

// RuleTermWrapper is a wrapper around rete.RuleTerm to add
// additional fields used during compilation only
// These fields are not serialized to JSON.
// RuleTerm is the underlying RuleTerm.
// Parent is the parent antecedent node. (used during compilation only, not serialized)
// Descendents is the list of descendent antecedent nodes (for antecedents only, used
// during compilation only).
type RuleTermWrapper struct {
	RuleTerm               *rete.RuleTerm
	Parent                 *RuleTermWrapper
	Descendents            []*RuleTermWrapper
	BindedVars             map[string]bool // map of variable keys that are binded in this term (incl. inherited from parent)
	RequiredDescendentVars map[string]bool // map of variable keys that are required to be binded in descendents
}
