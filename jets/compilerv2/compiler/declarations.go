package compiler

import (
	"errors"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/artisoft-io/jetstore/jets/compilerv2/parser"
	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// DECLARATIONS ARE READ BEFORE THE RULES THAT USE THEM.
//
// The listener resolves a name in one walk of the buffer, which holds the main
// rule file and its imports in import order. A name used before the declaration
// that gives it a type and a value became a stand-in resource, the name as its
// own value, and the declaration that came later then failed with "resource Id
// conflict": whether a main rule file compiled depended on its import order, and
// where the stand-in's type and value happened to equal a literal's, the rule
// compiled against the stand-in without a word. Since 2026-12 the declarations
// (resource, volatile_resource and the typed literals) are collected first, by
// declarationCollector, and a name used before its declaration is added from it
// (declaredLater), as it would have been had the declaration come first. Two
// declarations of one name that disagree are still a conflict, reported at the
// second.
//
// The declarations are built by the functions below, which both walks call, so
// that what the collector records is what the listener adds.

// literalStmt is the shape of a typed literal declaration, `int limit = 10;`
type literalStmt[V interface{ GetText() string }] interface {
	GetVarType() antlr.Token
	GetVarName() parser.IDeclIdentifierContext
	GetDeclValue() V
}

// literalDeclaration is the resource a typed literal declaration declares, or
// nil when the parse left out a part of it. A quoted value is unquoted.
func literalDeclaration[V interface{ GetText() string }](ctx literalStmt[V], quoted bool) *rete.ResourceNode {
	value := ctx.GetDeclValue()
	if ctx.GetVarType() == nil || ctx.GetVarName() == nil || any(value) == nil {
		return nil
	}
	v := value.GetText()
	if quoted {
		v = UnquoteString(v)
	}
	return &rete.ResourceNode{
		Type:  ctx.GetVarType().GetText(),
		Id:    ctx.GetVarName().GetText(),
		Value: v,
	}
}

// namedResourceDeclaration is the resource `resource name = "value";` declares,
// a volatile resource when the value starts with _0:, and a symbol when the value
// is a keyword. Nil when the parse left out a part of it, which the parser has
// reported. A string value that is empty, "" or "_0:", gives a resource with an
// empty value, which names nothing: the listener refuses it where it is written,
// and the collector does not record it (an empty volatile_resource is refused
// the same way).
func namedResourceDeclaration(ctx *parser.NamedResourceStmtContext) *rete.ResourceNode {
	if ctx.GetResCtx() == nil || ctx.GetResName() == nil {
		return nil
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
		if len(value) == 0 {
			return nil
		}
	default:
		return nil
	}
	return &rete.ResourceNode{Type: typ, Id: id, Value: value}
}

// volatileResourceDeclaration is the resource `volatile_resource name = "value";`
// declares, its value without the _0: prefix that AddResource gives it.
func volatileResourceDeclaration(ctx *parser.VolatileResourceStmtContext) *rete.ResourceNode {
	var id, value string
	if ctx.GetResName() != nil {
		id = ctx.GetResName().GetText()
	}
	if ctx.GetResVal() != nil {
		value = UnquoteString(ctx.GetResVal().GetText())
	}
	return &rete.ResourceNode{Type: "volatile_resource", Id: id, Value: value}
}

// declarationCollector records the first declaration of each name in the buffer,
// with the file it is written in. A declaration the listener refuses (an empty
// resource or volatile resource, a bool that is not one) is not recorded, so the listener
// reports it where it is written and nowhere else.
type declarationCollector struct {
	*parser.BaseJetRuleListener
	fileName string
	byId     map[string]*rete.ResourceNode
}

// collectDeclarations walks tree for its declarations, by name.
func collectDeclarations(tree antlr.ParseTree) map[string]*rete.ResourceNode {
	d := &declarationCollector{
		BaseJetRuleListener: &parser.BaseJetRuleListener{},
		byId:                make(map[string]*rete.ResourceNode),
	}
	antlr.ParseTreeWalkerDefault.Walk(d, tree)
	return d.byId
}

func (d *declarationCollector) add(r *rete.ResourceNode) {
	if r == nil || len(r.Id) == 0 {
		return
	}
	if _, exists := d.byId[r.Id]; exists {
		return
	}
	r.SourceFileName = d.fileName
	d.byId[r.Id] = r
}

func (d *declarationCollector) ExitJetCompilerDirectiveStmt(ctx *parser.JetCompilerDirectiveStmtContext) {
	if ctx.GetVarName() != nil && ctx.GetDeclValue() != nil && ctx.GetVarName().GetText() == "source_file" {
		d.fileName = UnquoteString(ctx.GetDeclValue().GetText())
	}
}

func (d *declarationCollector) ExitInt32LiteralStmt(ctx *parser.Int32LiteralStmtContext) {
	d.add(literalDeclaration[parser.IIntExprContext](ctx, false))
}

func (d *declarationCollector) ExitUInt32LiteralStmt(ctx *parser.UInt32LiteralStmtContext) {
	d.add(literalDeclaration[parser.IUintExprContext](ctx, false))
}

func (d *declarationCollector) ExitInt64LiteralStmt(ctx *parser.Int64LiteralStmtContext) {
	d.add(literalDeclaration[parser.IIntExprContext](ctx, false))
}

func (d *declarationCollector) ExitUInt64LiteralStmt(ctx *parser.UInt64LiteralStmtContext) {
	d.add(literalDeclaration[parser.IUintExprContext](ctx, false))
}

func (d *declarationCollector) ExitDoubleLiteralStmt(ctx *parser.DoubleLiteralStmtContext) {
	d.add(literalDeclaration[parser.IDoubleExprContext](ctx, false))
}

func (d *declarationCollector) ExitStringLiteralStmt(ctx *parser.StringLiteralStmtContext) {
	d.add(literalDeclaration[antlr.Token](ctx, true))
}

func (d *declarationCollector) ExitDateLiteralStmt(ctx *parser.DateLiteralStmtContext) {
	d.add(literalDeclaration[antlr.Token](ctx, true))
}

func (d *declarationCollector) ExitDatetimeLiteralStmt(ctx *parser.DatetimeLiteralStmtContext) {
	d.add(literalDeclaration[antlr.Token](ctx, true))
}

func (d *declarationCollector) ExitBooleanLiteralStmt(ctx *parser.BooleanLiteralStmtContext) {
	r := literalDeclaration[antlr.Token](ctx, true)
	if r == nil {
		return
	}
	if _, err := rdf.ParseBool(r.Value); err != nil && !errors.Is(err, rdf.ErrNullBool) {
		return
	}
	d.add(r)
}

func (d *declarationCollector) ExitNamedResourceStmt(ctx *parser.NamedResourceStmtContext) {
	if r := namedResourceDeclaration(ctx); r != nil && len(r.Value) > 0 {
		d.add(r)
	}
}

func (d *declarationCollector) ExitVolatileResourceStmt(ctx *parser.VolatileResourceStmtContext) {
	if r := volatileResourceDeclaration(ctx); len(r.Value) > 0 {
		d.add(r)
	}
}

// declaredLater adds the declaration of id the collector found, for a name used
// before the walk reached its declaration, and returns it; nil when id has no
// declaration. When the walk reaches the declaration, AddResource finds this one,
// of the same type, value and id, and adds nothing.
func (s *JetRuleListener) declaredLater(id string) *rete.ResourceNode {
	d, ok := s.declarations[id]
	if !ok {
		return nil
	}
	r := *d
	res := s.AddResource(&r)
	res.SourceFileName = d.SourceFileName
	return res
}
