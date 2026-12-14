#include <memory>
#include <string>

#include <gtest/gtest.h>

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/rete_types_impl.h"
#include "../rete/expr_op_logics.h"
#include "../rete/expr_op_resources.h"

// TRUTH MAINTENANCE ON exist AND exist_not FILTERS: a rule whose filter tests exist or
// exist_not is replayed when the graph moves under it. ExistVisitor::register_callback
// and ExistNotVisitor::register_callback (jets/rete/expr_op_resources.h) register the
// callback that replays it.
//
// TWO PROPERTIES OF THE FIXTURE ARE LOAD BEARING, and they are the same two that
// AggregateTruthMaintenanceTest in expr_op_specialty_test.cc documents:
//
//   - THE OPERATOR IS IN A FILTER. ReteSession::set_graph_callbacks registers a node
//     vertex's antecedent alpha node and its filter expression and nothing else, so an
//     exist in a consequent never registers a callback.
//
//   - THE GRAPH IS CHANGED BY A RULE, not by the test. Callbacks fire into the
//     consequent queue that compute_consequent_triples is draining; a triple inserted
//     after execute_rules has returned replays the vertex with no drain left to run and
//     would show nothing either way. That is what the `pending` rule below is for.
namespace jets::rete {
namespace {

class ExistTruthMaintenanceTest : public ::testing::Test {
 protected:
  ~ExistTruthMaintenanceTest() {
    if(this->rete_session) this->rete_session->terminate();
  }

  // build stands up a rete network carrying two rules, both with `?s rdf:type
  // MainEntity` as their antecedent:
  //
  //   vertex 1  [(?s exist gotValue) == 1]      -> (?s existFlag 1)
  //   vertex 2  [(?s exist_not gotValue) == 1]  -> (?s existNotFlag 1)
  //   vertex 3  (?s pendingValue ?o)            -> (?s gotValue ?o)
  //
  // Vertices 1 and 2 have the higher salience, so both are evaluated before vertex 3's
  // consequent puts gotValue in the graph. What happens next is the whole question:
  // with truth maintenance the gotValue triple replays them, so existFlag is asserted
  // and existNotFlag is retracted. Returns what ReteSession::initialize returns.
  int build()
  {
    auto meta_graph = rdf::create_rdf_graph();
    auto * rmgr = meta_graph->rmgr();
    rmgr->initialize();
    auto const* jets = rmgr->jets();

    auto me            = rmgr->create_resource("MainEntity");
    auto got_value     = rmgr->create_resource("gotValue");
    auto pending_value = rmgr->create_resource("pendingValue");
    auto exist_flag    = rmgr->create_resource("existFlag");
    auto exist_not_flag = rmgr->create_resource("existNotFlag");
    auto one           = rmgr->create_literal<int>(1);

    auto ri1 = []() {
      auto ri = create_row_initializer(1);
      ri->put(0, 0 | brc_triple, "?s");
      return ri;
    };
    auto ri2 = []() {
      auto ri = create_row_initializer(2);
      ri->put(0, 0 | brc_triple, "?s");
      ri->put(1, 2 | brc_triple, "?o");
      return ri;
    };

    // [(?s exist gotValue) == 1]
    auto exist_filter = create_expr_binary_operator<EqVisitor>(0,
      create_expr_binary_operator<ExistVisitor>(0,
        create_expr_binded_var(0),
        create_expr_cst(rdf::RdfAstType(rdf::NamedResource("gotValue")))),
      create_expr_cst(rdf::RdfAstType(rdf::LInt32(1))));

    // [(?s exist_not gotValue) == 1]
    auto exist_not_filter = create_expr_binary_operator<EqVisitor>(0,
      create_expr_binary_operator<ExistNotVisitor>(0,
        create_expr_binded_var(0),
        create_expr_cst(rdf::RdfAstType(rdf::NamedResource("gotValue")))),
      create_expr_cst(rdf::RdfAstType(rdf::LInt32(1))));

    NodeVertexVector node_vertexes;
    node_vertexes.push_back(create_node_vertex(nullptr, 0, 0, false, 100, {}, "", {}));
    node_vertexes.push_back(create_node_vertex(node_vertexes[0].get(), 0, 1, false, 10, exist_filter, "", ri1()));
    node_vertexes.push_back(create_node_vertex(node_vertexes[0].get(), 0, 2, false, 10, exist_not_filter, "", ri1()));
    node_vertexes.push_back(create_node_vertex(node_vertexes[0].get(), 0, 3, false, 5, {}, "", ri2()));

    ReteMetaStore::AlphaNodeVector alpha_nodes;
    // Antecedent alpha nodes, one per node vertex and in the same order:
    // set_graph_callbacks indexes them by position.
    alpha_nodes.push_back(create_alpha_node<F_var, F_var, F_var>(node_vertexes[0].get(), 0, true, "",
      F_var("*"), F_var("*"), F_var("*") ));
    for(int v=1; v<=2; ++v) {
      alpha_nodes.push_back(create_alpha_node<F_var, F_cst, F_cst>(node_vertexes[v].get(), 0, true, "",
        F_var("?s"), F_cst(jets->rdf__type), F_cst(me) ));
    }
    alpha_nodes.push_back(create_alpha_node<F_var, F_cst, F_var>(node_vertexes[3].get(), 0, true, "",
      F_var("?s"), F_cst(pending_value), F_var("?o") ));

    // Consequent alpha nodes.
    alpha_nodes.push_back(create_alpha_node<F_binded, F_cst, F_cst>(node_vertexes[1].get(), 0, false, "",
      F_binded(0), F_cst(exist_flag), F_cst(one) ));
    alpha_nodes.push_back(create_alpha_node<F_binded, F_cst, F_cst>(node_vertexes[2].get(), 0, false, "",
      F_binded(0), F_cst(exist_not_flag), F_cst(one) ));
    alpha_nodes.push_back(create_alpha_node<F_binded, F_cst, F_binded>(node_vertexes[3].get(), 0, false, "",
      F_binded(0), F_cst(got_value), F_binded(1) ));

    this->rete_meta_store = create_rete_meta_store({}, alpha_nodes, node_vertexes);
    this->rete_meta_store->initialize();
    rmgr->set_locked();
    meta_graph->set_locked();

    this->rdf_session = rdf::create_rdf_session(meta_graph);
    this->rete_session = create_rete_session(this->rete_meta_store, this->rdf_session.get());
    int err = this->rete_session->initialize();

    auto srmgr = this->rdf_session->rmgr();
    auto main1 = srmgr->create_resource("main1");
    this->rdf_session->insert(main1, jets->rdf__type, me);
    return err;
  }

  // Stage the triple that the pending rule turns into (main1, gotValue, 42) DURING
  // inference. main1 has no gotValue when the two filters are first evaluated.
  void stage_pending_value()
  {
    auto rmgr = this->rdf_session->rmgr();
    this->rdf_session->insert(
      rmgr->create_resource("main1"), rmgr->create_resource("pendingValue"), 42);
  }

  bool has_flag(char const* flag)
  {
    auto rmgr = this->rdf_session->rmgr();
    return this->rdf_session->contains(
      rmgr->create_resource("main1"),
      rmgr->create_resource(std::string(flag)),
      rmgr->create_literal<int>(1));
  }

  ReteSessionPtr     rete_session;
  ReteMetaStorePtr   rete_meta_store;
  rdf::RDFSessionPtr rdf_session;
};

// Truth maintenance on exist. main1 has no gotValue when vertex 1 is evaluated, so the
// filter is false and nothing is inferred at that point. The pending rule then gives it
// one, the callback registered by ExistVisitor::register_callback replays vertex 1, and
// the consequent fires.
TEST_F(ExistTruthMaintenanceTest, ExistIsMaintained) {
  ASSERT_EQ(this->build(), 0);
  this->stage_pending_value();

  this->rete_session->execute_rules();

  EXPECT_TRUE(this->has_flag("existFlag"))
    << "(main1 exist gotValue) was false when the term was first evaluated and is true "
       "once the pending rule asserts gotValue";
}

// exist_not fails in the other direction: the filter is TRUE at first, so the
// consequent IS inferred, and truth maintenance is what takes it back when gotValue
// arrives.
TEST_F(ExistTruthMaintenanceTest, ExistNotIsMaintained) {
  ASSERT_EQ(this->build(), 0);
  this->stage_pending_value();

  this->rete_session->execute_rules();

  EXPECT_FALSE(this->has_flag("existNotFlag"))
    << "(main1 exist_not gotValue) was true when the term was first evaluated and is "
       "false once gotValue is asserted, so the inferred triple is retracted";
}

// THE CONTROL. Without the pending rule the graph never moves: exist stays false and
// exist_not true. If this case ever diverged, the two above would be measuring the
// fixture rather than truth maintenance.
TEST_F(ExistTruthMaintenanceTest, WithNoChangeToTheGraphNothingIsReplayed) {
  ASSERT_EQ(this->build(), 0);
  this->rete_session->execute_rules();
  EXPECT_FALSE(this->has_flag("existFlag"));
  EXPECT_TRUE(this->has_flag("existNotFlag"));
}

}   // namespace
}   // namespace jets::rete
