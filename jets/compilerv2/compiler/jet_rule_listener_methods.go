package compiler

import (
	"fmt"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/compilerv2/parser"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/stack"
)

// This file contains the overrides for the listener methods to build the model

// =====================================================================================
// Compiler Directives
// -------------------------------------------------------------------------------------
// ExitJetCompilerDirectiveStmt is called when production jetCompilerDirectiveStmt is exited.
func (s *JetRuleListener) ExitJetCompilerDirectiveStmt(ctx *parser.JetCompilerDirectiveStmtContext) {
	if ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		name := ctx.GetVarName().GetText()
		value := ctx.GetDeclValue().GetText()
		if name == "source_file" {
			s.currentRuleFileName = UnquoteString(value)
			s.noteIncludedFile(s.currentRuleFileName)
		} else {
			value = UnquoteString(value)
			s.jetRuleModel.CompilerDirectives[name] = value
			if name == "extract_resources_from_rules" {
				s.autoAddResources = value == "true"
			}
		}
	}
}

// noteIncludedFile records fileName as included by the main rule file, once,
// unless it is the main rule file. The reader writes a source_file directive
// where each file starts and again where a file resumes after an import, so a
// name seen before is a file resuming, not a second include.
func (s *JetRuleListener) noteIncludedFile(fileName string) {
	if fileName == "" || fileName == s.mainRuleFileName || slices.Contains(s.includedFiles, fileName) {
		return
	}
	s.includedFiles = append(s.includedFiles, fileName)
}

// =====================================================================================
// JetStore Config
// -------------------------------------------------------------------------------------

// MaxRuleExecRefused is the compile error for $max_rule_exec in a main rule file's
// config block. The compiler stored it in jetstore_config and the rule file's
// .config.json, and no engine or pipeline read it, so a rule author who set it had no
// limit and no message (2026-11-27). The limit it names is the C++ engine's visits of
// a rule's vertex, which ReteSession::initialize reads from jets:max_vertex_visits on
// jets:iState; without it a session stops at 10,000 visits. The token stays in the
// grammar so that this message, and not a syntax error, is what the author reads.
const MaxRuleExecRefused = "$max_rule_exec is refused: nothing reads it. " +
	"The limit it names is jets:max_vertex_visits on jets:iState; set it with " +
	"triple(jets:iState, jets:max_vertex_visits, 1000000); in the rule file, " +
	"or as jets:max_vertex_visits in the process's rule configuration"

// ExitJetstoreConfigItem is called when production jetstoreConfigItem is exited.
func (s *JetRuleListener) ExitJetstoreConfigItem(ctx *parser.JetstoreConfigItemContext) {
	if ctx.MaxRuleExec() != nil {
		s.LogErrorAt(ctx.GetStart().GetLine(), MaxRuleExecRefused)
		return
	}
	if ctx.GetConfigKey() != nil && (ctx.GetRdfTypeList() != nil || ctx.GetConfigValue() != nil) {
		key := ctx.GetConfigKey().GetText()
		if ctx.GetRdfTypeList() != nil {
			var values []string
			for _, rt := range ctx.GetRdfTypeList() {
				values = append(values, rt.GetText())
			}
			s.jetRuleModel.JetstoreConfig[key] = strings.Join(values, ",")
		} else if ctx.GetConfigValue() != nil {
			s.jetRuleModel.JetstoreConfig[key] = ctx.GetConfigValue().GetText()
		}
	}
}

// =====================================================================================
// Class Definition
// -------------------------------------------------------------------------------------
// EnterDefineClassStmt is called when production defineClassStmt is entered.
func (s *JetRuleListener) EnterDefineClassStmt(ctx *parser.DefineClassStmtContext) {
	if ctx.GetClassName() != nil {
		name := EscR(ctx.GetClassName().GetText())
		s.AddR(name)
		s.currentClass = &rete.ClassNode{
			Type:             "class",
			Name:             name,
			BaseClasses:      []string{},
			DataProperties:   []rete.PropertyNode{},
			ObjectProperties: []rete.PropertyNode{},
			SourceFileName:   s.currentRuleFileName,
		}
	}
}

// ExitSubClassOfStmt is called when production subClassOfStmt is exited.
func (s *JetRuleListener) ExitSubClassOfStmt(ctx *parser.SubClassOfStmtContext) {
	if ctx.GetBaseClassName() != nil {
		baseClass := EscR(ctx.GetBaseClassName().GetText())
		s.AddR(baseClass)
		s.currentClass.BaseClasses = append(s.currentClass.BaseClasses, baseClass)
	}
}

// ExitAsTableStmt is called when production asTableStmt is exited.
func (s *JetRuleListener) ExitAsTableStmt(ctx *parser.AsTableStmtContext) {
	if ctx.GetAsTable() != nil {
		asTable := strings.ToUpper(ctx.GetAsTable().GetText())
		s.currentClass.AsTable = asTable == "TRUE"
	}
}

// ExitDefineClassStmt is called when production defineClassStmt is exited.
func (s *JetRuleListener) ExitDefineClassStmt(ctx *parser.DefineClassStmtContext) {
	if s.currentClass != nil {
		s.jetRuleModel.Classes = append(s.jetRuleModel.Classes, s.currentClass)
		s.currentClass = nil
	}
}

// ExitDataPropertyDefinitions is called when production dataPropertyDefinitions is exited.
func (s *JetRuleListener) ExitDataPropertyDefinitions(ctx *parser.DataPropertyDefinitionsContext) {
	if ctx.GetDataPName() != nil && ctx.GetDataPType() != nil {
		name := EscR(ctx.GetDataPName().GetText())
		s.AddR(name)
		dp := rete.PropertyNode{
			Type:      ctx.GetDataPType().GetText(),
			Name:      name,
			ClassName: s.currentClass.Name,
			AsArray:   ctx.GetArray() != nil,
			Deleted:   ctx.GetDeleted() != nil,
		}
		s.currentClass.DataProperties = append(s.currentClass.DataProperties, dp)
	}
}

// ExitObjectPropertyDefinitions is called when production objectPropertyDefinitions is exited.
func (s *JetRuleListener) ExitObjectPropertyDefinitions(ctx *parser.ObjectPropertyDefinitionsContext) {
	if ctx.GetObjectPName() != nil {
		name := EscR(ctx.GetObjectPName().GetText())
		s.AddR(name)
		dp := rete.PropertyNode{
			Type:      "resource",
			Name:      name,
			ClassName: s.currentClass.Name,
			AsArray:   ctx.GetArray() != nil,
			IsObject:  true,
			Deleted:   ctx.GetDeleted() != nil,
		}
		s.currentClass.ObjectProperties = append(s.currentClass.ObjectProperties, dp)
	}
}

// =====================================================================================
// Rule Sequence Definition
// -------------------------------------------------------------------------------------
// EnterDefineRuleSeqStmt is called when production defineRuleSeqStmt is entered.
func (s *JetRuleListener) EnterDefineRuleSeqStmt(ctx *parser.DefineRuleSeqStmtContext) {
	s.currentRuleSequence = &rete.RuleSequence{}
}

// ExitRuleSetDefinitions is called when production ruleSetDefinitions is exited.
func (s *JetRuleListener) ExitRuleSetDefinitions(ctx *parser.RuleSetDefinitionsContext) {
	if ctx.GetRsName() != nil && s.currentRuleSequence != nil {
		s.currentRuleSequence.RuleSets =
			append(s.currentRuleSequence.RuleSets, UnquoteString(ctx.GetRsName().GetText()))
	}
}

// ExitDefineRuleSeqStmt is called when production defineRuleSeqStmt is exited.
func (s *JetRuleListener) ExitDefineRuleSeqStmt(ctx *parser.DefineRuleSeqStmtContext) {
	if s.currentRuleSequence != nil {
		if ctx.GetRuleseqName() != nil {
			s.currentRuleSequence.Name = ctx.GetRuleseqName().GetText()
			s.jetRuleModel.RuleSequences = append(s.jetRuleModel.RuleSequences, s.currentRuleSequence)
		}
		s.currentRuleSequence = nil
	}
}

// =====================================================================================
// Literals
// -------------------------------------------------------------------------------------
// ExitInt32LiteralStmt is called when production int32Literal is exited.
func (s *JetRuleListener) ExitInt32LiteralStmt(ctx *parser.Int32LiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: ctx.GetDeclValue().GetText(),
		})
	}
}

// exitUInt32LiteralStmt is called when production uint32Literal is exited.
func (s *JetRuleListener) ExitUInt32LiteralStmt(ctx *parser.UInt32LiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: ctx.GetDeclValue().GetText(),
		})
	}
}

// ExitInt64LiteralStmt is called when production int64Literal is exited.
func (s *JetRuleListener) ExitInt64LiteralStmt(ctx *parser.Int64LiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: ctx.GetDeclValue().GetText(),
		})
	}
}

// ExitUInt64LiteralStmt is called when production uint64Literal is exited.
func (s *JetRuleListener) ExitUInt64LiteralStmt(ctx *parser.UInt64LiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: ctx.GetDeclValue().GetText(),
		})
	}
}

// exitDoubleLiteralStmt is called when production doubleLiteral is exited.
func (s *JetRuleListener) ExitDoubleLiteralStmt(ctx *parser.DoubleLiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: ctx.GetDeclValue().GetText(),
		})
	}
}

// exitStringLiteralStmt is called when production stringLiteral is exited.
func (s *JetRuleListener) ExitStringLiteralStmt(ctx *parser.StringLiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: UnquoteString(ctx.GetDeclValue().GetText()),
		})
	}
}

// exitDateLiteralStmt is called when production dateLiteral is exited.
func (s *JetRuleListener) ExitDateLiteralStmt(ctx *parser.DateLiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: UnquoteString(ctx.GetDeclValue().GetText()),
		})
	}
}

// exitDatetimeLiteralStmt is called when production datetimeLiteral is exited.
func (s *JetRuleListener) ExitDatetimeLiteralStmt(ctx *parser.DatetimeLiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: UnquoteString(ctx.GetDeclValue().GetText()),
		})
	}
}

// exitBooleanLiteralStmt is called when production booleanLiteral is exited.
//
// The value is stripped of its quotes, as every other typed declaration's is.
// It was not until 2026-10-11, so `bool x = "false";` reached the engines as
// "\"false\"", which C++ read as true and Go as false.
func (s *JetRuleListener) ExitBooleanLiteralStmt(ctx *parser.BooleanLiteralStmtContext) {
	if ctx.GetVarType() != nil && ctx.GetVarName() != nil && ctx.GetDeclValue() != nil {
		value := UnquoteString(ctx.GetDeclValue().GetText())
		if !s.checkBoolLiteral(ctx.GetStart().GetLine(), value) {
			return
		}
		s.AddResource(&rete.ResourceNode{
			Type:  ctx.GetVarType().GetText(),
			Id:    ctx.GetVarName().GetText(),
			Value: value,
		})
	}
}

// =====================================================================================
// Resource Definitions
// -------------------------------------------------------------------------------------
// exitNamedResourceStmt is called when production namedResourceStmt is exited.
func (s *JetRuleListener) ExitNamedResourceStmt(ctx *parser.NamedResourceStmtContext) {
	if ctx.GetResCtx() == nil || ctx.GetResName() == nil {
		return
	}
	id := EscR(ctx.GetResName().GetText())
	var typ, value string
	switch {
	case ctx.GetResCtx().GetResVal() != nil:
		value = UnquoteString(ctx.GetResCtx().GetResVal().GetText())
		if after, ok := strings.CutPrefix(value, "_0:"); ok {
			value = after
			typ = "volatile_resource"
		} else {
			typ = "resource"
		}
	case ctx.GetResCtx().GetKws() != nil:
		value = ctx.GetResCtx().GetKws().GetText()
		typ = "symbol"
	}
	if len(value) == 0 {
		return
	}
	s.AddResource(&rete.ResourceNode{
		Type:           typ,
		Id:             id,
		Value:          value,
		SourceFileName: s.currentRuleFileName,
	})
}

// exitVolatileResourceStmt is called when production volatileResourceStmt is exited.
func (s *JetRuleListener) ExitVolatileResourceStmt(ctx *parser.VolatileResourceStmtContext) {
	var id, value string
	if ctx.GetResName() != nil {
		id = ctx.GetResName().GetText()
	}
	if ctx.GetResVal() != nil {
		value = UnquoteString(ctx.GetResVal().GetText())
		// A volatile resource is named by its value, and the engine refuses one
		// with no name: every rule set of the workspace failed to load until 2026-12.
		if len(value) == 0 {
			s.LogErrorAt(ctx.GetStart().GetLine(), fmt.Sprintf("volatile_resource %s has an empty value", id))
			return
		}
	}
	s.AddResource(&rete.ResourceNode{
		Type:           "volatile_resource",
		Id:             id,
		Value:          value,
		SourceFileName: s.currentRuleFileName,
	})
}

// =====================================================================================
// Lookup Table Definitions
// -------------------------------------------------------------------------------------
// enterLookupTableStmt is called when production lookupTableStmt is entered.
func (s *JetRuleListener) EnterLookupTableStmt(ctx *parser.LookupTableStmtContext) {
	s.currentLookupTableColumns = []rete.LookupTableColumn{}
}

// exitColumnDefinitions is called when production columnDefinitions is exited.
func (s *JetRuleListener) ExitColumnDefinitions(ctx *parser.ColumnDefinitionsContext) {
	if ctx.GetColumnName() != nil && ctx.GetColumnType() != nil {
		name := UnquoteString(ctx.GetColumnName().GetText())
		// Validate that name can be used as an identifier in rules
		if !s.IsValidIdentifier(name) {
			s.logErrorf("** error: invalid column name for lookup table: %s\n", name)
			return
		}
		s.AddR(name)
		col := rete.LookupTableColumn{
			Name:    name,
			Type:    ctx.GetColumnType().GetText(),
			IsArray: ctx.GetArray() != nil,
		}
		s.currentLookupTableColumns = append(s.currentLookupTableColumns, col)
	}
}

// exitLookupTableColumn is called when production lookupTableColumn is exited.
func (s *JetRuleListener) ExitLookupTableStmt(ctx *parser.LookupTableStmtContext) {
	// Note $table_name (TableName) is not used, all lookups are csv-based ($csv_file)
	// so for now enforcing that ctx.CsvLocation().GetCsvFileName() != nil
	if ctx.CsvLocation() == nil || ctx.CsvLocation().GetCsvFileName() == nil || ctx.GetTblKeys() == nil {
		s.parseLog.WriteString("** Warning: lookup table must have $csv_file and keys defined\n")
		return
	}
	var keys []string
	for _, key := range ctx.GetTblKeys().GetSeqCtx().GetSlist() {
		keys = append(keys, UnquoteString(key.GetText()))
	}

	name := ctx.GetLookupName().GetText()
	s.AddR(name)
	lookupTbl := &rete.LookupTableNode{
		Type:           "lookup",
		Name:           name,
		CsvFile:        UnquoteString(ctx.CsvLocation().GetCsvFileName().GetText()),
		Key:            keys,
		Columns:        s.currentLookupTableColumns,
		SourceFileName: s.currentRuleFileName,
	}
	// $client_supplied: the client's workspace supplies the file, pinned by
	// this entry of lookups/manifest.yaml. The packager checks the file and the
	// entry (jets/workspace/lookup_overlay_manifest.go); here it is only read.
	if cs := ctx.ClientSupplied(); cs != nil && cs.GetManifestId() != nil {
		lookupTbl.ClientSupplied = UnquoteString(cs.GetManifestId().GetText())
	}
	// $database: the database the rows are read from. Only the reference
	// database can be named; lookup.db is the default and is not named.
	if db := ctx.LookupDatabase(); db != nil && db.GetDbName() != nil {
		dbName := UnquoteString(db.GetDbName().GetText())
		if dbName != rete.LookupDatabaseReference {
			s.logErrorf("** error: lookup table %s: $database is %q; the only database a lookup may name is %q (the reference database); omit $database for lookup.db\n",
				name, dbName, rete.LookupDatabaseReference)
		} else {
			lookupTbl.Database = dbName
		}
	}
	s.jetRuleModel.LookupTables = append(s.jetRuleModel.LookupTables, lookupTbl)
	s.currentLookupTableColumns = nil
}

// =====================================================================================
// JetRule Definitions
// -------------------------------------------------------------------------------------
// enterJetRuleStmt is called when production jetRuleStmt is entered.
func (s *JetRuleListener) EnterJetRuleStmt(ctx *parser.JetRuleStmtContext) {
	s.currentRuleProperties = make(map[string]string)
	s.currentRuleVarByValue = make(map[string]*rete.ResourceNode)
	s.currentJetruleNode = &rete.JetruleNode{}
}

// exitJetRuleStmt is called when production jetRuleStmt is exited.
func (s *JetRuleListener) ExitJetRuleStmt(ctx *parser.JetRuleStmtContext) {
	// Rule name is required
	if ctx.GetRuleName() == nil {
		s.logErrorf("** error: rule without a name encountered, skipping\n")
		return
	}
	s.currentJetruleNode.Name = ctx.GetRuleName().GetText()
	s.currentJetruleNode.Properties = s.currentRuleProperties
	s.currentJetruleNode.Antecedents = s.currentRuleAntecedents
	s.currentJetruleNode.Consequents = s.currentRuleConsequents
	s.currentJetruleNode.SourceFileName = s.currentRuleFileName

	// Post process the rule properties
	s.PostProcessJetruleProperties(s.currentJetruleNode)

	// Validate the rule and optimize it if valid
	s.currentJetruleNode.IsValid = s.ValidateJetruleNode(s.currentJetruleNode)

	// Add rule AuthoredLabel, Label, and NormalizedLabel
	s.PostProcessJetruleNode(s.currentJetruleNode)

	// Optimize the rule only if valid and optimization is enabled
	// will update Label and NormalizedLabel accordingly
	s.OptimizeJetruleNode(s.currentJetruleNode)

	// Reset current rule state
	s.currentRuleProperties = nil
	s.currentRuleAntecedents = nil
	s.currentRuleConsequents = nil
	s.currentRuleVarByValue = nil

	// Append to the model
	s.jetRuleModel.Jetrules = append(s.jetRuleModel.Jetrules, s.currentJetruleNode)
	s.currentJetruleNode = nil
}

// exitRuleProperties is called when production ruleProperties is exited.
func (s *JetRuleListener) ExitRuleProperties(ctx *parser.RulePropertiesContext) {
	if ctx.GetKey() == nil || ctx.GetValCtx() == nil {
		return
	}
	key := ctx.GetKey().GetText()
	var value string
	switch {
	case ctx.GetValCtx().GetVal() != nil:
		value = ctx.GetValCtx().GetVal().GetText()
	case ctx.GetValCtx().GetIntval() != nil:
		value = ctx.GetValCtx().GetIntval().GetText()
	}
	s.currentRuleProperties[key] = value
}

// Expression Definitions
// -------------------------------------------------------------------------------------
// exitBinaryExprTerm is called when production binaryExprTerm is exited.
func (s *JetRuleListener) ExitBinaryExprTerm(ctx *parser.BinaryExprTermContext) {
	// Pop the top two expressions from the stack
	rhs, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	lhs, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	// Create a new binary expression node
	binaryExpr := rete.ExpressionNode{
		Type: "binary",
		Op:   ctx.GetOp().GetText(),
		Lhs:  lhs,
		Rhs:  rhs,
	}
	// Push the new binary expression onto the stack
	s.inProgressExpr.Push(&binaryExpr)
}

// exitBinaryExprTerm2 is called when production binaryExprTerm2 is exited.
func (s *JetRuleListener) ExitBinaryExprTerm2(ctx *parser.BinaryExprTerm2Context) {
	// Pop the top two expressions from the stack
	rhs, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	lhs, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	// Create a new binary expression node
	binaryExpr := rete.ExpressionNode{
		Type: "binary",
		Op:   ctx.GetOp().GetText(),
		Lhs:  lhs,
		Rhs:  rhs,
	}
	// Push the new binary expression onto the stack
	s.inProgressExpr.Push(&binaryExpr)
}

// exitUnaryExprTerm is called when production unaryExprTerm is exited.
func (s *JetRuleListener) ExitUnaryExprTerm(ctx *parser.UnaryExprTermContext) {
	// Pop the top expression from the stack
	expr, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	// Create a new unary expression node
	unaryExpr := rete.ExpressionNode{
		Type: "unary",
		Op:   ctx.GetOp().GetText(),
		Arg:  expr,
	}
	// Push the new unary expression onto the stack
	s.inProgressExpr.Push(&unaryExpr)
}

// exitUnaryExprTerm2 is called when production unaryExprTerm2 is exited.
func (s *JetRuleListener) ExitUnaryExprTerm2(ctx *parser.UnaryExprTerm2Context) {
	// Pop the top expression from the stack
	expr, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	// Create a new unary expression node
	unaryExpr := rete.ExpressionNode{
		Type: "unary",
		Op:   ctx.GetOp().GetText(),
		Arg:  expr,
	}
	// Push the new unary expression onto the stack
	s.inProgressExpr.Push(&unaryExpr)
}

// exitSelfExprTerm is called when production selfExprTerm is exited.
func (s *JetRuleListener) ExitSelfExprTerm(ctx *parser.SelfExprTermContext) {
	// Nothing here since it correspond to a pop and then a push of the same expression
}

// exitUnaryExprTerm3 is called when production unaryExprTerm3 is exited.
func (s *JetRuleListener) ExitUnaryExprTerm3(ctx *parser.UnaryExprTerm3Context) {
	// Pop the top expression from the stack
	expr, ok := s.inProgressExpr.Pop()
	if !ok {
		return
	}
	// Create a new unary expression node
	unaryExpr := rete.ExpressionNode{
		Type: "unary",
		Op:   ctx.GetOp().GetText(),
		Arg:  expr,
	}
	// Push the new unary expression onto the stack
	s.inProgressExpr.Push(&unaryExpr)
}

// exitObjectAtomExprTerm is called when production objectAtomExprTerm is exited.
// This is the leaf node of the expression tree, it represents a variable or a resource
func (s *JetRuleListener) ExitObjectAtomExprTerm(ctx *parser.ObjectAtomExprTermContext) {
	// NodeTxt := StripQuotes(ctx.GetIdent().GetText()) -- that was bug to remove double quotes
	NodeTxt := ctx.GetIdent().GetText()
	kws := ""
	if ctx.GetIdent().GetKws() != nil {
		kws = ctx.GetIdent().GetKws().GetText()
	}

	// Create a new identifier (resource / volatile_resource) expression node
	r := s.ParseObjectAtom(NodeTxt, kws)
	if r == nil {
		return
	}
	varNode := rete.ExpressionNode{
		Type:  "identifier",
		Value: r.Key,
	}
	// Push the new identifier expression onto the stack
	s.inProgressExpr.Push(&varNode)
}

// Antecedent Definition
// -------------------------------------------------------------------------------------
// enterAntecedent is called when production antecedent is entered.
func (s *JetRuleListener) EnterAntecedent(ctx *parser.AntecedentContext) {
	// Reset the in-progress expression stack
	s.inProgressExpr = stack.NewStack[rete.ExpressionNode](5)
}

// exitAntecedent is called when production antecedent is exited.
func (s *JetRuleListener) ExitAntecedent(ctx *parser.AntecedentContext) {
	if ctx.GetS() == nil || ctx.GetP() == nil || ctx.GetO() == nil {
		return
	}
	kws := ""
	if ctx.GetO().GetKws() != nil {
		kws = ctx.GetO().GetKws().GetText()
	}
	// The text goes to ParseObjectAtom as written: it applies EscR to an
	// identifier, the only atom written prefix:"name". Until 2026-11-14 EscR was
	// applied here to the whole text, so a string literal or a cast holding :"
	// lost its quotes before it was read, and text("\"x:") was stored as \x:.
	terms := termReader{listener: s}
	S := terms.read("subject", ctx.GetS().GetText(), "")
	P := terms.read("predicate", ctx.GetP().GetText(), "")
	O := terms.read("object", ctx.GetO().GetText(), kws)
	// A nil atom is either one ParseObjectAtom refused and logged (a bool
	// literal outside the accepted spellings, say) or a term the parser
	// recovered from with a token missing, which is empty. It used to be
	// dereferenced here, so a refused literal was a panic as an antecedent's
	// object (found 2026-10-12). Until 2026-11-14 the empty term was dropped
	// with no message of its own: the syntax error failed the compile, but
	// nothing named the antecedent. It is now a located error, as in
	// ExitConsequent, and a term already refused is not reported twice.
	if S == nil || P == nil || O == nil {
		terms.logUnreadable(ctx.GetStart().GetLine(), "antecedent", ctx.GetText())
		s.inProgressExpr = nil
		return
	}
	ruleTerm := &rete.RuleTerm{
		Type:         "antecedent",
		IsNot:        ctx.GetN() != nil,
		SubjectKey:   S.Key,
		PredicateKey: P.Key,
		ObjectKey:    O.Key,
	}
	// Add filter
	if s.inProgressExpr.Len() > 0 {
		expr, ok := s.inProgressExpr.Pop()
		if ok {
			ruleTerm.Filter = expr
		}
	}
	// Validate the term
	s.ValidateRuleTerm(ruleTerm)

	// Clear the in-progress expression stack
	s.inProgressExpr = nil

	// Append to the current rule antecedents
	s.currentRuleAntecedents = append(s.currentRuleAntecedents, ruleTerm)
}

// Consequent Definition
// -------------------------------------------------------------------------------------
// enterConsequent is called when production consequent is entered.
func (s *JetRuleListener) EnterConsequent(ctx *parser.ConsequentContext) {
	// Reset the in-progress expression stack
	s.inProgressExpr = stack.NewStack[rete.ExpressionNode](5)
}

// exitConsequent is called when production consequent is exited.
func (s *JetRuleListener) ExitConsequent(ctx *parser.ConsequentContext) {
	if ctx.GetS() == nil || ctx.GetP() == nil || ctx.GetO() == nil {
		return
	}
	// As in ExitAntecedent, the text goes to ParseObjectAtom as written.
	terms := termReader{listener: s}
	S := terms.read("subject", ctx.GetS().GetText(), "")
	P := terms.read("predicate", ctx.GetP().GetText(), "")
	// A subject or predicate that cannot be read is a located error. Until
	// 2026-11-14 a nil here was dereferenced, so a consequent the parser had
	// recovered from with a token missing, such as (?x 1), panicked the compiler
	// instead of reporting the syntax error.
	if S == nil || P == nil {
		terms.logUnreadable(ctx.GetStart().GetLine(), "consequent", ctx.GetText())
		s.inProgressExpr = nil
		return
	}
	ruleTerm := &rete.RuleTerm{
		Type:         "consequent",
		SubjectKey:   S.Key,
		PredicateKey: P.Key,
	}
	// Add object expression
	if s.inProgressExpr.Len() > 0 {
		expr, ok := s.inProgressExpr.Pop()
		if ok {
			ruleTerm.ObjectExpr = expr
		}
	}
	// Validate the term
	s.ValidateRuleTerm(ruleTerm)

	// Clear the in-progress expression stack
	s.inProgressExpr = nil

	// Append to the current rule consequents
	s.currentRuleConsequents = append(s.currentRuleConsequents, ruleTerm)
}

// =====================================================================================
// Triple
// -------------------------------------------------------------------------------------
// exitTripleStmt is called when production tripleStmt is exited.
func (s *JetRuleListener) ExitTripleStmt(ctx *parser.TripleStmtContext) {
	if ctx.GetS() == nil || ctx.GetP() == nil || ctx.GetO() == nil {
		return
	}
	kws := ""
	if ctx.GetO().GetKws() != nil {
		kws = ctx.GetO().GetKws().GetText()
	}
	// As in ExitAntecedent, the text goes to ParseObjectAtom as written.
	terms := termReader{listener: s}
	S := terms.read("subject", ctx.GetS().GetText(), "")
	P := terms.read("predicate", ctx.GetP().GetText(), "")
	O := terms.read("object", ctx.GetO().GetText(), kws)
	// As in ExitAntecedent: a nil is a literal already refused and logged, or
	// an empty term left by the parser's recovery, which is a located error
	// since 2026-11-14 and was dropped with no message of its own before.
	if S == nil || P == nil || O == nil {
		terms.logUnreadable(ctx.GetStart().GetLine(), "triple", ctx.GetText())
		return
	}
	triple := &rete.TripleNode{
		SubjectKey:     S.Key,
		PredicateKey:   P.Key,
		ObjectKey:      O.Key,
		S:              S,
		P:              P,
		O:              O,
		SourceFileName: s.currentRuleFileName,
	}
	// Append to the model
	s.jetRuleModel.Triples = append(s.jetRuleModel.Triples, triple)
}

// termReader reads the atoms of one antecedent, consequent or triple with
// ParseObjectAtom, and remembers the first that gave nil without logging
// anything. ParseObjectAtom logs a located error for every atom it refuses (a
// bool literal it cannot read, a cast it does not know), and gives nil without
// a word only for an empty term, which is what the parser leaves when it
// recovers from a missing token. Comparing the error log's length before and
// after each atom tells the two apart, so the term reports what was not
// reported already, and only that.
type termReader struct {
	listener *JetRuleListener
	// silent is the part ("subject", "predicate", "object") of the first atom
	// that gave nil and logged nothing, or "".
	silent string
}

func (t *termReader) read(part, txt, kws string) *rete.ResourceNode {
	before := t.listener.errorLog.Len()
	r := t.listener.ParseObjectAtom(txt, kws)
	if r == nil && t.silent == "" && t.listener.errorLog.Len() == before {
		t.silent = part
	}
	return r
}

// logUnreadable logs a located error naming the first atom of the term that
// gave nil without a message of its own. It logs nothing when every nil atom
// was already reported by ParseObjectAtom.
func (t *termReader) logUnreadable(line int, term, text string) {
	if t.silent == "" {
		return
	}
	t.listener.LogErrorAt(line, fmt.Sprintf("cannot read the %s of the %s %s", t.silent, term, text))
}
