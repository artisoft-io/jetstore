package rete

import (
	"encoding/json"
	"fmt"
)

// Data model of a compiled rule set: what the compiler writes and the C++ engine's
// adaptor, the workspace and compute_pipes read. It is the part of this package kept
// when the Go engine was deleted (October 2026); the Go
// engine's ReteMetaStore was built from it, and the go-engine-final tag holds it.

type JetruleModel struct {
	MainRuleFileName string `json:"main_rule_file_name"`
	// SupportRuleFileNames []string                 `json:"support_rule_file_names"`
	CompilerDirectives map[string]string  `json:"compiler_directives,omitempty"`
	Resources          []*ResourceNode    `json:"resources,omitempty"`
	LookupTables       []*LookupTableNode `json:"lookup_tables,omitempty"`
	Jetrules           []*JetruleNode     `json:"jet_rules,omitempty"`
	ReteNodes          []*RuleTerm        `json:"rete_nodes,omitempty"`
	// Imports              map[string][]string      `json:"imports"`
	JetstoreConfig map[string]string `json:"jetstore_config,omitempty"`
	RuleSequences  []*RuleSequence   `json:"rule_sequences,omitempty"`
	Classes        []*ClassNode      `json:"classes,omitempty"`
	Tables         []*TableNode      `json:"tables,omitempty"`
	Triples        []*TripleNode     `json:"triples,omitempty"`
	HeadRuleTerm   *RuleTerm         `json:"head_rule_term,omitzero"`
	Antecedents    []*RuleTerm       `json:"antecedents,omitempty"`
	Consequents    []*RuleTerm       `json:"consequents,omitempty"`
}

func (j *JetruleModel) ToJson() ([]byte, error) {
	return json.Marshal(j)
}

func NewJetruleModel(mainRuleFileName string) *JetruleModel {
	return &JetruleModel{
		MainRuleFileName:   mainRuleFileName,
		CompilerDirectives: make(map[string]string),
		Resources:          []*ResourceNode{},
		LookupTables:       []*LookupTableNode{},
		Jetrules:           []*JetruleNode{},
		ReteNodes:          []*RuleTerm{},
		JetstoreConfig:     make(map[string]string),
		RuleSequences:      []*RuleSequence{},
		Classes:            []*ClassNode{},
		Tables:             []*TableNode{},
		Triples:            []*TripleNode{},
		Antecedents:        []*RuleTerm{},
		Consequents:        []*RuleTerm{},
	}
}

// ResourceNode represents a resource in the model
// Type can be one of JetStore's rdf types: resource, text, volatile_resource, var, int, keyword, double.
type ResourceNode struct {
	Id             string `json:"id,omitempty"`
	Inline         bool   `json:"inline,omitzero"`
	IsAntecedent   bool   `json:"is_antecedent,omitzero"`
	IsBinded       bool   `json:"is_binded,omitzero"`
	Key            int    `json:"key,omitzero"`
	SourceFileName string `json:"source_file_name,omitempty"`
	Type           string `json:"type,omitempty"`
	Value          string `json:"value,omitempty"`
	VarPos         int    `json:"var_pos,omitzero"`
	Vertex         int    `json:"vertex,omitzero"`
}

func (r *ResourceNode) SKey() string {
	return fmt.Sprintf("%s|%s", r.Type, r.Value)
}

func (r *ResourceNode) UniqueKey() string {
	return fmt.Sprintf("%s:%s:%s:%t:%d", r.Type, r.Id, r.Value, r.IsBinded, r.VarPos)
}

type LookupTableNode struct {
	Columns        []LookupTableColumn  `json:"columns,omitempty"`
	DataInfo       *LookupTableDataInfo `json:"data_file_info,omitzero"`
	CsvFile        string               `json:"csv_file,omitempty"`
	Key            []string             `json:"key,omitempty"`
	Name           string               `json:"name,omitempty"`
	Resources      []string             `json:"resources,omitempty"`
	SourceFileName string               `json:"source_file_name,omitempty"`
	Type           string               `json:"type,omitempty"`

	// ClientSupplied marks a lookup whose file the client's workspace supplies
	// rather than the workspace declaring it ($client_supplied in the .jr
	// declaration). It is the id of the file's entry in lookups/manifest.yaml,
	// the lookup overlay manifest, and empty for an ordinary lookup.
	// See jets/workspace/lookup_overlay_manifest.go.
	ClientSupplied string `json:"client_supplied,omitempty"`

	// Database names the database the lookup's rows are read from ($database in
	// the .jr declaration). Empty is lookup.db, which every compile builds;
	// LookupDatabaseReference is the reference database, built only at the
	// image build and read in place (jets/workspace/reference_db.go).
	Database string `json:"database,omitempty"`
}

// LookupDatabaseReference is the one value of LookupTableNode.Database: the
// reference database (reference.db), for tables too large to package into
// lookup.db and synchronise through the JetStore database.
const LookupDatabaseReference = "reference"

// IsReference reports whether the lookup's rows are in the reference database.
func (n *LookupTableNode) IsReference() bool {
	return n != nil && n.Database == LookupDatabaseReference
}

type LookupTableColumn struct {
	Name    string `json:"name,omitempty"`
	Type    string `json:"type,omitempty"`
	IsArray bool   `json:"as_array,omitzero"`
}

// LookupTableDataInfo contain the information of the lookup table data.
// Originally this was the `lookup.db` and is a sqlite3 file.
// Which is the default when data_file_info is not specified.
// Other option will be in a jetstore binary format (TODO).
type LookupTableDataInfo struct {
	DbFileName    string `json:"db_file_name,omitempty"`
	Format        string `json:"format,omitempty"`
	IndexFileName string `json:"index_file_name,omitempty"`
}

// JetruleNode provides a rule view of the rete network
// AuthoredLabel is generated pre-optimization using the original variable names
// NormalizedLabel is a normalized version of the rule using the ID of the variables
// Label is text version of the rule using the original variable names
// Properties is a map of properties defined in the rule header
// Optimization is a boolean property that indicates if the rule should be optimized (default true)
// Salience is an integer property that indicates the salience of the rule (default 100)
// Antecedents is a list of antecedents (if part of the rule)
// Consequents is a list of consequents (then part of the rule)
// IsValid indicates if the rule passed validation, if not it won't be used in the rete network
type JetruleNode struct {
	Name            string            `json:"name,omitempty"`
	Properties      map[string]string `json:"properties,omitempty"`
	Optimization    bool              `json:"optimization,omitzero"`
	Salience        int               `json:"salience,omitzero"`
	Antecedents     []*RuleTerm       `json:"antecedents,omitempty"`
	Consequents     []*RuleTerm       `json:"consequents,omitempty"`
	AuthoredLabel   string            `json:"authoredLabel,omitempty"`
	SourceFileName  string            `json:"source_file_name,omitempty"`
	NormalizedLabel string            `json:"normalizedLabel,omitempty"`
	Label           string            `json:"label,omitempty"`
	IsValid         bool              `json:"is_valid,omitzero"`
}

// RuleTerm Type is either antecedent or consequent.
// BetaRelationVars is the full list of variable IDs that are used in beta relations.
// PrunedVars is the list of variable IDs that are not needed by current and descendent nodes.
// BetaVarNodes is the net list (BetaRelationVars minus PrunedVars) of BetaVarNode
// that provides information about the variables in the beta relation.
// ChildrenVertexes is a list of vertexes of the child nodes.
// Rules is a list of rule names that are associated with this node (for antecedents only).
// Salience is a list of salience values that are associated with this node (for antecedents only).
// ConsequentSeq is the sequence number of the consequent in the rule (for consequents only).
// ConsequentForRule is the name of the rule that this consequent belongs to (for consequents only).
// ConsequentSalience is the salience of the rule that this consequent belongs to (for consequents only).
// SubjectKey, PredicateKey, ObjectKey are the keys of the resources in the model.
// ObjectExpr is an expression node that represents the object if it is an expression.
// Filter is an expression node that represents the filter applied to the antecedent.
type RuleTerm struct {
	Type               string          `json:"type,omitempty"`
	IsNot              bool            `json:"isNot,omitzero"`
	NormalizedLabel    string          `json:"normalizedLabel,omitempty"`
	Vertex             int             `json:"vertex,omitzero"`
	ParentVertex       int             `json:"parent_vertex,omitzero"`
	BetaRelationVars   []string        `json:"beta_relation_vars,omitempty"`
	PrunedVars         []string        `json:"pruned_var,omitempty"`
	BetaVarNodes       []*BetaVarNode  `json:"beta_var_nodes,omitempty"`
	ChildrenVertexes   []int           `json:"children_vertexes,omitempty"`
	Rules              []string        `json:"rules,omitempty"`
	Salience           []int           `json:"salience,omitempty"`
	ConsequentSeq      int             `json:"consequent_seq,omitzero"`
	ConsequentForRule  string          `json:"consequent_for_rule,omitempty"`
	ConsequentSalience int             `json:"consequent_salience,omitzero"`
	SubjectKey         int             `json:"subject_key,omitzero"`
	PredicateKey       int             `json:"predicate_key,omitzero"`
	ObjectKey          int             `json:"object_key,omitzero"`
	ObjectExpr         *ExpressionNode `json:"obj_expr,omitempty"`
	Filter             *ExpressionNode `json:"filter,omitempty"`
}

func (rt *RuleTerm) UniqueKey() string {
	return fmt.Sprintf("%s:%02d:%02d", rt.Type, rt.Vertex, rt.ConsequentSeq)
}

// ExpressionNode represents an expression in the model.
// Type can be "identifier", "unary", "binary".
// Op is the operator for unary and binary expressions.
// Arg is the argument for unary expressions.
// Lhs and Rhs are the left and right hand side for binary expressions.
// Value is the resource key for identifier.
// DbKey is the database key for the expression node (not serialized).
type ExpressionNode struct {
	Type  string          `json:"type,omitempty"`
	Op    string          `json:"op,omitempty"`
	Arg   *ExpressionNode `json:"arg,omitzero"`
	Lhs   *ExpressionNode `json:"lhs,omitempty"`
	Rhs   *ExpressionNode `json:"rhs,omitempty"`
	Value int             `json:"value,omitempty"`
	DbKey int             `json:"-"`
}

func (nd *ExpressionNode) UniqueKey(resourceKeyToDbKey map[int]int) string {
	var k1, k2 int
	switch nd.Type {
	case "unary":
		if nd.Arg != nil {
			k1 = nd.Arg.DbKey
		}
	case "binary":
		if nd.Lhs != nil {
			k1 = nd.Lhs.DbKey
		}
		if nd.Rhs != nil {
			k2 = nd.Rhs.DbKey
		}
	case "identifier":
		k1 = resourceKeyToDbKey[nd.Value]
	}
	return fmt.Sprintf("%s:%d:%d:%s", nd.Type, k1, k2, nd.Op)
}

// BetaVarNode provides information about a variable in a beta relation
// Type is always "var"
// Id is the variable ID (e.g. ?x1)
// IsBinded indicates if the variable is binded in the parent nodes
// VarPos is the position of the variable in the rule (1-based)
// Vertex is the vertex of the node where the variable is used
// SourceFileName is the source file where the variable is defined (not used)
type BetaVarNode struct {
	Type           string `json:"type,omitempty"`
	Id             string `json:"id,omitzero,omitempty"`
	IsBinded       bool   `json:"is_binded,omitzero"`
	VarPos         int    `json:"var_pos,omitzero"`
	Vertex         int    `json:"vertex,omitzero"`
	SourceFileName string `json:"source_file_name,omitempty"`
}

type ClassNode struct {
	Type             string         `json:"type,omitempty"`
	Name             string         `json:"name,omitempty"`
	BaseClasses      []string       `json:"base_classes,omitempty"`
	DataProperties   []PropertyNode `json:"data_properties,omitempty"`
	ObjectProperties []PropertyNode `json:"object_properties,omitempty"`
	SourceFileName   string         `json:"source_file_name,omitempty"`
	AsTable          bool           `json:"as_table,omitzero"`
	SubClasses       []string       `json:"sub_classes,omitempty"`
}

type PropertyNode struct {
	Type      string `json:"type,omitempty"`
	Name      string `json:"name,omitempty"`
	ClassName string `json:"class_name,omitempty"`
	AsArray   bool   `json:"as_array,omitzero"`
	IsObject  bool   `json:"is_object,omitzero"`
	// Deleted is a tombstone: the property's column is to be dropped from the
	// domain table. Written `deleted` in the `.jr` source. See TableColumnNode.
	Deleted bool `json:"deleted,omitzero"`
}

type TableNode struct {
	DomainClassKey int               `json:"domain_class_key,omitzero"`
	TableName      string            `json:"table_name,omitempty"`
	ClassName      string            `json:"class_name,omitempty"`
	Columns        []TableColumnNode `json:"columns,omitempty"`
	SourceFileName string            `json:"source_file_name,omitempty"`
}

type TableColumnNode struct {
	Type     string `json:"type,omitempty"`
	AsArray  bool   `json:"as_array,omitzero"`
	IsObject bool   `json:"is_object,omitzero"`
	// Deleted is a tombstone: this column is to be **dropped** from the domain
	// table, and is not one of the table's live columns.
	//
	// **It is about the column, not about the property**, which is what lets one
	// flag serve both cases. A data property that has been removed from the class
	// leaves a declaration behind carrying this, exactly as a removed column
	// leaves an entry in `jets_schema.json` carrying `"deleted": true`. An object
	// property carries it when a column exists from before the property was one —
	// object properties are not columns, so for them this can only ever mean
	// "drop the stale one".
	//
	// **Nothing is dropped without one.** A column that simply stops appearing in
	// the model is reported as deprecated and left alone: the alternative is
	// diffing the model against the database, where a bad config costs data.
	Deleted bool `json:"deleted,omitzero"`
	// PropertyName string `json:"property_name,omitempty"`
	ColumnName string `json:"column_name,omitempty"`
}

type TripleNode struct {
	Type           string        `json:"type,omitempty"`
	SubjectKey     int           `json:"subject_key,omitzero"`
	PredicateKey   int           `json:"predicate_key,omitzero"`
	ObjectKey      int           `json:"object_key,omitzero"`
	SourceFileName string        `json:"source_file_name,omitempty"`
	S              *ResourceNode `json:"-"`
	P              *ResourceNode `json:"-"`
	O              *ResourceNode `json:"-"`
}
