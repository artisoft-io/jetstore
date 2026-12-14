// Bool parsing on the C++ engine, 2026-10-11.
//
// rdf::parse_bool accepts exactly the spellings Go's rdf.ParseBool accepts
// (jets/jetrules/rdf/parse_bool_test.go is the same table). A rule testing text
// for truth reads it with parse_bool: a value outside the spellings adds
// (jets:iState jets:exception "...") to the session and makes the expression
// null, and empty text is null with no exception.
#include <algorithm>
#include <limits>
#include <string>
#include <vector>

#include <gtest/gtest.h>

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/expr_op_logics.h"
#include "../rete/rete_types_impl.h"

namespace jets::rete {
namespace {

TEST(ParseBoolTest, TheTwoSetsAndNothingElse) {
  for(auto v: {"true", "TRUE", "True", "t", "T", "yes", "YES", "y", "Y", "1", " true ", "\tY\n"}) {
    EXPECT_EQ(rdf::parse_bool(v), rdf::ParsedBool::True) << v;
  }
  for(auto v: {"false", "FALSE", "f", "F", "no", "NO", "n", "N", "0", " no "}) {
    EXPECT_EQ(rdf::parse_bool(v), rdf::ParsedBool::False) << v;
  }
  for(auto v: {"", "  ", "\t"}) {
    EXPECT_EQ(rdf::parse_bool(v), rdf::ParsedBool::Null) << "[" << v << "]";
  }
  for(auto v: {"maybe", "tomato", "nope", "yess", "2", "-1", "10", "on", "off", "\"true\""}) {
    EXPECT_EQ(rdf::parse_bool(v), rdf::ParsedBool::Invalid) << v;
  }
  // to_bool, with nowhere to report an error, is true only for true.
  EXPECT_TRUE(rdf::to_bool(std::string_view("Yes")));
  EXPECT_FALSE(rdf::to_bool(std::string_view("maybe")));
  EXPECT_FALSE(rdf::to_bool(std::string_view("")));
}

class TruthTest : public ::testing::Test {
 protected:
  TruthTest() {
    auto meta_graph = rdf::create_rdf_graph();
    auto * rmgr = meta_graph->rmgr();
    rmgr->initialize();
    NodeVertexVector node_vertexes;
    ReteMetaStore::AlphaNodeVector alpha_nodes;
    rete_meta_store = create_rete_meta_store({}, alpha_nodes, node_vertexes);
    rete_meta_store->initialize();
    rmgr->set_locked();
    meta_graph->set_locked();
    rdf_session = rdf::create_rdf_session(meta_graph);
    rete_session = create_rete_session(rete_meta_store, rdf_session.get());
    rete_session->initialize();
  }

  std::vector<std::string> exceptions() {
    auto * sess = rete_session->rdf_session();
    auto const* jr = sess->rmgr()->jets();
    std::vector<std::string> out;
    auto itor = sess->find(jr->jets__istate, jr->jets__exception);
    while(not itor.is_end()) {
      out.push_back(rdf::to_string(itor.get_object()));
      itor.next();
    }
    return out;
  }

  ReteSessionPtr rete_session;
  ReteMetaStorePtr rete_meta_store;
  rdf::RDFSessionPtr rdf_session;
};

TEST_F(TruthTest, AFilterOnTextReadsItAsABool) {
  struct Case { char const* text; bool pass; bool raises; };
  for(auto c: std::vector<Case>{{"yes", true, false}, {" TRUE ", true, false}, {"false", false, false},
                                {"n", false, false}, {"", false, false}}) {
    auto expr = create_expr_cst(rdf::LString(c.text));
    EXPECT_EQ(expr->eval_filter(rete_session.get(), nullptr), c.pass) << c.text;
  }
  EXPECT_TRUE(exceptions().empty());

  auto expr = create_expr_cst(rdf::LString("maybe"));
  EXPECT_FALSE(expr->eval_filter(rete_session.get(), nullptr));
  auto ex = exceptions();
  ASSERT_EQ(ex.size(), 1u);
  EXPECT_NE(ex[0].find("\"maybe\" is not a bool"), std::string::npos) << ex[0];
}

TEST_F(TruthTest, NotAndConjunctionOnText) {
  NotVisitor not_op(rete_session.get(), nullptr);
  // not on text raised "Invalid arguments for not" until 2026-10-11, even for "false".
  EXPECT_TRUE(rdf::to_bool(boost::apply_visitor(not_op, rdf::RdfAstType(rdf::LString("false")))));
  EXPECT_FALSE(rdf::to_bool(boost::apply_visitor(not_op, rdf::RdfAstType(rdf::LString("Y")))));
  auto empty = boost::apply_visitor(not_op, rdf::RdfAstType(rdf::LString("")));
  EXPECT_EQ(empty.which(), rdf::rdf_null_t);
  EXPECT_TRUE(exceptions().empty());

  auto bad = boost::apply_visitor(not_op, rdf::RdfAstType(rdf::LString("nope")));
  EXPECT_EQ(bad.which(), rdf::rdf_null_t);
  EXPECT_EQ(exceptions().size(), 1u);

  auto conj = create_expr_conjunction(ExprConjunction::data_type{
      create_expr_cst(rdf::LString("yes")), create_expr_cst(rdf::LString("tomato"))});
  EXPECT_EQ(conj->eval(rete_session.get(), nullptr).which(), rdf::rdf_null_t);
  EXPECT_FALSE(conj->eval_filter(rete_session.get(), nullptr));
  EXPECT_EQ(exceptions().size(), 2u);  // one exception per string, and interned
}

// `and` and `or` read text as not and a filter do (2026-12-11), through the session a
// rule's filter is evaluated with: text outside the spellings of a bool adds one
// (jets:iState jets:exception "...") naming it and the expression is null, so the filter
// does not pass. A left operand that decides is the only one read: "maybe" and ... raises
// for "maybe" alone, and "yes" or "maybe" raises nothing. Until 2026-12-11 text that was
// not empty was true, "false" included, and nothing was raised.
TEST_F(TruthTest, AndAndOrReadTextAsABool) {
  NodeVertexPtr vertex = create_node_vertex(nullptr, 0, 0, false, 10, {}, "", {});
  BetaRowPtr row = create_beta_row(vertex.get(), 0);
  auto text = [](char const* t) { return create_expr_cst(rdf::LString(t)); };
  auto and_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<AndVisitor>(0, l, r); };
  auto or_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<OrVisitor>(0, l, r); };
  auto* rs = rete_session.get();

  EXPECT_FALSE(and_of(text("false"), text("false"))->eval_filter(rs, row.get()));
  EXPECT_TRUE(and_of(text("Yes"), text(" t "))->eval_filter(rs, row.get()));
  EXPECT_FALSE(and_of(text("Yes"), text(""))->eval_filter(rs, row.get()));
  EXPECT_TRUE(or_of(text("no"), text("1"))->eval_filter(rs, row.get()));
  EXPECT_FALSE(or_of(text("no"), text("0"))->eval_filter(rs, row.get()));
  EXPECT_TRUE(or_of(text("yes"), text("maybe"))->eval_filter(rs, row.get()));
  EXPECT_FALSE(and_of(text("no"), text("maybe"))->eval_filter(rs, row.get()));
  EXPECT_TRUE(exceptions().empty());

  auto left = and_of(text("maybe"), text("tomato"));
  EXPECT_EQ(left->eval(rs, row.get()).which(), rdf::rdf_null_t);
  EXPECT_FALSE(left->eval_filter(rs, row.get()));
  auto ex = exceptions();
  ASSERT_EQ(ex.size(), 1u);
  EXPECT_NE(ex[0].find("\"maybe\" is not a bool"), std::string::npos) << ex[0];

  auto right = or_of(text("n"), text("nope"));
  EXPECT_EQ(right->eval(rs, row.get()).which(), rdf::rdf_null_t);
  ex = exceptions();
  ASSERT_EQ(ex.size(), 2u);
  EXPECT_EQ(std::count_if(ex.begin(), ex.end(),
    [](auto const& m) { return m.find("\"nope\" is not a bool") != std::string::npos; }), 1);
}

// A filter, `and`, `or` and `not` read every value alike (2026-12-11), so the compiler,
// which joins the filters it places on one antecedent with `and`
// (jet_rule_listener_optimization.go), changes the meaning of none of them: [?x] passes
// alone exactly when [?x] joined to a filter that passes does, either side, and `not`
// is the opposite of the filter, except null and empty text, for which it is null. A
// resource, a blank node, a date and a datetime are true. Earlier on 2026-12-11 `and`
// and `or` read them as not true, so a bare filter on one passed alone and failed once
// joined, and `not` of one threw "Invalid arguments for not" in a session's rule.
TEST_F(TruthTest, JoiningFiltersChangesNoneOfThem) {
  NodeVertexPtr vertex = create_node_vertex(nullptr, 0, 0, false, 10, {}, "", {});
  BetaRowPtr row = create_beta_row(vertex.get(), 0);
  auto cst = [](rdf::RdfAstType v) { return create_expr_cst(v); };
  auto and_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<AndVisitor>(0, l, r); };
  auto or_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<OrVisitor>(0, l, r); };
  auto not_of = [](ExprBasePtr e) { return create_expr_unary_operator<NotVisitor>(0, e); };
  auto* rs = rete_session.get();
  rdf::RdfAstType const T = rdf::True();
  rdf::RdfAstType const F = rdf::False();

  std::vector<rdf::RdfAstType> const values = {
    rdf::Null(), rdf::NamedResource("r"), rdf::BlankNode(3), rdf::LDate(rdf::date(2025, 1, 1)),
    rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00")),
    rdf::LInt32(0), rdf::LInt32(1), rdf::LUInt64(0), rdf::LInt64(-2), rdf::LDouble(0), rdf::LDouble(0.5),
    rdf::LDouble(std::numeric_limits<double>::quiet_NaN()),
    rdf::LString("yes"), rdf::LString("no"), rdf::LString(""),
  };
  for(auto const& v: values) {
    bool const alone = cst(v)->eval_filter(rs, row.get());
    EXPECT_EQ(and_of(cst(v), cst(T))->eval_filter(rs, row.get()), alone) << "[" << v << "].[1]";
    EXPECT_EQ(and_of(cst(T), cst(v))->eval_filter(rs, row.get()), alone) << "[1].[" << v << "]";
    EXPECT_EQ(or_of(cst(v), cst(F))->eval_filter(rs, row.get()), alone) << v << " or 0";
    EXPECT_EQ(or_of(cst(F), cst(v))->eval_filter(rs, row.get()), alone) << "0 or " << v;
    auto const n = not_of(cst(v))->eval(rs, row.get());
    bool const is_null = v.which() == rdf::rdf_null_t or v == rdf::RdfAstType(rdf::LString(""));
    if(is_null) EXPECT_EQ(n.which(), rdf::rdf_null_t) << "not " << v;
    else EXPECT_EQ(n, alone ? F : T) << "not " << v;
  }
  // the four that differed
  for(auto const& v: {values[1], values[2], values[3], values[4]}) {
    EXPECT_TRUE(cst(v)->eval_filter(rs, row.get())) << v;
    EXPECT_TRUE(and_of(cst(v), cst(T))->eval_filter(rs, row.get())) << v;
    EXPECT_EQ(not_of(cst(v))->eval(rs, row.get()), F) << v;
  }
  EXPECT_TRUE(exceptions().empty());
}

// Empty or blank text is null to a filter, `and`, `or` and `not` (2026-12-13): each
// reads it exactly as it reads null, so `not ""` and `""` agree, both null and neither
// passing as a filter. Null is not true to `and` and `or`, so "" or 0 is 0, as null or 0
// is, and not ("" and 1) is 1. Every expression below gives what it gives with null in
// place of the text, on either side of `and` and `or`, under `not`, and nested.
TEST_F(TruthTest, EmptyTextReadsAsNull) {
  NodeVertexPtr vertex = create_node_vertex(nullptr, 0, 0, false, 10, {}, "", {});
  BetaRowPtr row = create_beta_row(vertex.get(), 0);
  auto cst = [](rdf::RdfAstType v) { return create_expr_cst(v); };
  auto and_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<AndVisitor>(0, l, r); };
  auto or_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<OrVisitor>(0, l, r); };
  auto not_of = [](ExprBasePtr e) { return create_expr_unary_operator<NotVisitor>(0, e); };
  auto* rs = rete_session.get();
  auto const N = rdf::Null();

  std::vector<rdf::RdfAstType> const others = {
    rdf::Null(), rdf::True(), rdf::False(), rdf::LDouble(0.5), rdf::LString("yes"), rdf::LString("no"),
    rdf::LString(""), rdf::NamedResource("r"), rdf::BlankNode(3), rdf::LDate(rdf::date(2025, 1, 1)),
  };
  for(auto const* text: {"", " ", "\t", " \n "}) {
    rdf::RdfAstType const e = rdf::LString(text);
    std::string const q = std::string("\"") + text + "\"";
    EXPECT_FALSE(cst(e)->eval_filter(rs, row.get())) << q;
    EXPECT_EQ(not_of(cst(e))->eval(rs, row.get()), not_of(cst(N))->eval(rs, row.get())) << "not " << q;
    EXPECT_EQ(not_of(cst(e))->eval(rs, row.get()).which(), rdf::rdf_null_t) << "not " << q;
    EXPECT_FALSE(not_of(cst(e))->eval_filter(rs, row.get())) << "[not " << q << "]";
    for(auto const& o: others) {
      auto same = [&](auto make, char const* what) {
        auto const with_text = make(e)->eval(rs, row.get());
        auto const with_null = make(N)->eval(rs, row.get());
        EXPECT_EQ(with_text, with_null) << what << " with " << q << " and " << o;
        EXPECT_EQ(make(e)->eval_filter(rs, row.get()), make(N)->eval_filter(rs, row.get()))
          << "[" << what << "] with " << q << " and " << o;
      };
      same([&](rdf::RdfAstType x) { return and_of(cst(x), cst(o)); }, "x and o");
      same([&](rdf::RdfAstType x) { return and_of(cst(o), cst(x)); }, "o and x");
      same([&](rdf::RdfAstType x) { return or_of(cst(x), cst(o)); }, "x or o");
      same([&](rdf::RdfAstType x) { return or_of(cst(o), cst(x)); }, "o or x");
      same([&](rdf::RdfAstType x) { return not_of(and_of(cst(x), cst(o))); }, "not (x and o)");
      same([&](rdf::RdfAstType x) { return not_of(or_of(cst(o), cst(x))); }, "not (o or x)");
    }
  }
  // the cases named when this was decided
  EXPECT_EQ(or_of(cst(rdf::LString("")), cst(rdf::False()))->eval(rs, row.get()), rdf::False());
  EXPECT_EQ(not_of(and_of(cst(rdf::LString("")), cst(rdf::True())))->eval(rs, row.get()), rdf::True());
  EXPECT_TRUE(exceptions().empty());
}

// One truth function (2026-12-13): TruthOf (expr.h) reads every value, and a filter, `and`,
// `or` and `not` each derive their result from what it reads, so none can read a value
// differently from another. Until then a filter (truth_of) and `and`/`or`
// (LogicalTruthOf) each carried a copy of the table, and `not` an overload per type.
TEST_F(TruthTest, OneTruthFunction) {
  NodeVertexPtr vertex = create_node_vertex(nullptr, 0, 0, false, 10, {}, "", {});
  BetaRowPtr row = create_beta_row(vertex.get(), 0);
  auto cst = [](rdf::RdfAstType v) { return create_expr_cst(v); };
  auto and_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<AndVisitor>(0, l, r); };
  auto or_of = [](ExprBasePtr l, ExprBasePtr r) { return create_expr_binary_operator<OrVisitor>(0, l, r); };
  auto not_of = [](ExprBasePtr e) { return create_expr_unary_operator<NotVisitor>(0, e); };
  auto* rs = rete_session.get();
  rdf::RdfAstType const T = rdf::True(), F = rdf::False(), N = rdf::Null();

  struct Case { rdf::RdfAstType v; Truth t; };
  std::vector<Case> const cases = {
    {rdf::Null(), Truth::Null}, {rdf::LString(""), Truth::Null}, {rdf::LString(" \t"), Truth::Null},
    {rdf::LString("yes"), Truth::True}, {rdf::LString(" T "), Truth::True}, {rdf::LString("1"), Truth::True},
    {rdf::LString("no"), Truth::False}, {rdf::LString("F"), Truth::False}, {rdf::LString("0"), Truth::False},
    {rdf::LString("maybe"), Truth::Error}, {rdf::LString("2"), Truth::Error},
    {rdf::LInt32(0), Truth::False}, {rdf::LInt32(-3), Truth::True}, {rdf::LUInt32(0), Truth::False},
    {rdf::LInt64(7), Truth::True}, {rdf::LUInt64(0), Truth::False}, {rdf::LDouble(0), Truth::False},
    {rdf::LDouble(0.25), Truth::True}, {rdf::LDouble(std::numeric_limits<double>::quiet_NaN()), Truth::True},
    {rdf::NamedResource("r"), Truth::True}, {rdf::BlankNode(3), Truth::True},
    {rdf::LDate(rdf::date(2025, 1, 1)), Truth::True},
    {rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00")), Truth::True},
  };
  size_t errors = 0;
  for(auto const& c: cases) {
    EXPECT_EQ(truth_value(rs, c.v), c.t) << c.v;
    if(c.t == Truth::Error) errors++;
    bool ok = false;
    EXPECT_EQ(truth_of(rs, c.v, ok), c.t == Truth::True) << c.v;
    EXPECT_EQ(ok, c.t != Truth::Error) << c.v;
    // what each reader makes of it
    EXPECT_EQ(cst(c.v)->eval_filter(rs, row.get()), c.t == Truth::True) << "[" << c.v << "]";
    RDFTTYPE const not_v = c.t == Truth::True ? F : c.t == Truth::False ? T : N;
    EXPECT_EQ(not_of(cst(c.v))->eval(rs, row.get()), not_v) << "not " << c.v;
    RDFTTYPE const as_and = c.t == Truth::True ? T : c.t == Truth::Error ? N : F;
    EXPECT_EQ(and_of(cst(c.v), cst(T))->eval(rs, row.get()), as_and) << c.v << " and 1";
    EXPECT_EQ(and_of(cst(T), cst(c.v))->eval(rs, row.get()), as_and) << "1 and " << c.v;
    EXPECT_EQ(or_of(cst(c.v), cst(F))->eval(rs, row.get()), as_and) << c.v << " or 0";
    EXPECT_EQ(or_of(cst(F), cst(c.v))->eval(rs, row.get()), as_and) << "0 or " << c.v;
  }
  // each Error raised its exception once per reading, interned as one triple per text
  EXPECT_EQ(exceptions().size(), errors);
}

// The error path writes to the graph under the iterators of the rule being visited:
// each distinct text raises a distinct (jets:iState jets:exception "...") while
// visit_rete_graph iterates (jets:iState ?p ?v), and the exceptions grow the very
// tables that iteration walks, rehashing them many times. The graph freezes its live
// iterators before each change (base_graph_iterator.h). Run it under AddressSanitizer
// to see a use of a stale iterator; here it checks every exception is raised once.
//
//   v1  (?x hasText ?t)
//   v2  (jets:iState ?p ?v).[?t]       -- ?t is text that is not a bool
TEST(TruthErrorPathTest, ExceptionsRaisedUnderALiveIterator) {
  constexpr int kTexts = 200;
  auto meta_graph = rdf::create_rdf_graph();
  auto * rmgr = meta_graph->rmgr();
  rmgr->initialize();
  auto const* jets = rmgr->jets();
  auto has_text = rmgr->create_resource("hasText");

  auto ri = [](std::initializer_list<std::pair<int, char const*>> cols) {
    auto r = create_row_initializer(static_cast<int>(cols.size()));
    int i = 0;
    for(auto const& c: cols) r->put(i++, c.first, c.second);
    return r;
  };
  NodeVertexVector nv;
  nv.push_back(create_node_vertex(nullptr, 0, 0, false, 100, {}, "", {}));
  nv.push_back(create_node_vertex(nv[0].get(), 0, 1, false, 100, {}, "",
    ri({{0|brc_triple, "?x"}, {2|brc_triple, "?t"}})));
  nv.push_back(create_node_vertex(nv[1].get(), 0, 2, false, 100, create_expr_binded_var(1), "",
    ri({{0|brc_parent_node, "?x"}, {1|brc_parent_node, "?t"}, {1|brc_triple, "?p"}, {2|brc_triple, "?v"}})));
  ReteMetaStore::AlphaNodeVector an;
  an.push_back(create_alpha_node<F_var, F_var, F_var>(nv[0].get(), 0, true, "", F_var("*"), F_var("*"), F_var("*")));
  an.push_back(create_alpha_node<F_var, F_cst, F_var>(nv[1].get(), 0, true, "", F_var("?x"), F_cst(has_text), F_var("?t")));
  an.push_back(create_alpha_node<F_cst, F_var, F_var>(nv[2].get(), 0, true, "", F_cst(jets->jets__istate), F_var("?p"), F_var("?v")));
  auto rete_meta_store = create_rete_meta_store({}, an, nv);
  rete_meta_store->initialize();
  rmgr->set_locked();
  meta_graph->set_locked();

  auto rdf_session = rdf::create_rdf_session(meta_graph);
  auto rete_session = create_rete_session(rete_meta_store, rdf_session.get());
  rete_session->initialize();
  auto smgr = rdf_session->rmgr();
  rdf_session->insert(jets->jets__istate, smgr->create_resource("cfg"), smgr->create_literal(1));
  for(int i=0; i<kTexts; i++) {
    rdf_session->insert(smgr->create_resource("x" + std::to_string(i)), has_text,
      smgr->create_literal("bad" + std::to_string(i)));
  }
  ASSERT_EQ(rete_session->execute_rules(), 0);

  std::vector<std::string> raised;
  auto itor = rdf_session->find(jets->jets__istate, jets->jets__exception);
  while(not itor.is_end()) {
    raised.push_back(rdf::to_string(itor.get_object()));
    itor.next();
  }
  ASSERT_EQ(raised.size(), static_cast<size_t>(kTexts));
  for(int i=0; i<kTexts; i++) {
    auto text = "\"bad" + std::to_string(i) + "\" is not a bool";
    EXPECT_EQ(std::count_if(raised.begin(), raised.end(), 
      [&](auto const& m) { return m.find(text) != std::string::npos; }), 1) << text;
  }
  rete_session->terminate();
}

}  // namespace
}  // namespace jets::rete
