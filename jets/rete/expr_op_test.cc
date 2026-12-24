#include <cmath>
#include <cstddef>
#include <limits>
#include <iomanip>
#include <iostream>
#include <sstream>
#include <string>
#include <memory>
#include <vector>

#include <gtest/gtest.h>

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/expr_op_logics.h"
#include "../rete/expr_op_arithmetics.h"
#include "../rete/expr_op_strings.h"
#include "../rete/expr_op_resources.h"
#include "../rete/expr_op_others.h"

namespace jets::rete {
namespace {
// Arithmetic operators test
// The suite fixture for expr operator tests
class ExprOpTest : public ::testing::Test {
 protected:
  ExprOpTest() 
    : rete_session(), rete_meta_store(), rdf_session() 
    {
    auto meta_graph = rdf::create_rdf_graph();
    auto * rmgr = meta_graph->rmgr();
    rmgr->initialize();

    // ReteMetaStore
    NodeVertexVector   node_vertexes;
    ReteMetaStore::AlphaNodeVector alpha_nodes;
    // create & initalize the meta store
    rete_meta_store = create_rete_meta_store({}, alpha_nodes, node_vertexes);
    rete_meta_store->initialize();
    rmgr->set_locked();
    meta_graph->set_locked();

    // Create the rdf_session and the rete_session and initialize them
    // Initialize the rete_session now that the rule base is ready
    this->rdf_session = rdf::create_rdf_session(meta_graph);
    this->rete_session = create_rete_session(rete_meta_store, this->rdf_session.get());
    this->rete_session->initialize();
  }

  ReteSessionPtr  rete_session;
  ReteMetaStorePtr rete_meta_store;
  rdf::RDFSessionPtr   rdf_session;
};

// Define the tests
// -----------------------------------------------------------------------------------
TEST_F(ExprOpTest, SizeOfVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index subject = rmgr->create_resource("subject");
  rdf::r_index predicate = rmgr->create_resource("predicate");
  sess->insert(subject, predicate, rmgr->create_literal("object1"));
  sess->insert(subject, predicate, rmgr->create_literal("object2"));
  sess->insert(subject, predicate, rmgr->create_literal("object3"));
  SizeOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("subject");
  rdf::NamedResource rhs("predicate");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(3)));
}
TEST_F(ExprOpTest, SizeOfVisitor2) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index subject = rmgr->create_resource("subject");
  rdf::r_index predicate = rmgr->create_resource("predicate");
  SizeOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("subject");
  rdf::NamedResource rhs("predicate");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
}

TEST_F(ExprOpTest, CreateEntityVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  CreateEntityVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("instance_1");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::NamedResource("instance_1")));
  auto obj = sess->get_object(
    rmgr->create_resource("instance_1"),
    rmgr->jets()->jets__key
  );
  EXPECT_EQ(*obj, rdf::RdfAstType(rdf::LString("instance_1")));
}
TEST_F(ExprOpTest, ExistNotVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index subject = rmgr->create_resource("subject");
  rdf::r_index predicate = rmgr->create_resource("predicate");
  ExistNotVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("subject");
  rdf::NamedResource rhs("predicate");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, ExistVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index subject = rmgr->create_resource("subject");
  rdf::r_index predicate = rmgr->create_resource("predicate");
  sess->insert(
    subject, 
    predicate,
    rmgr->create_literal("object")
  );
  ExistVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("subject");
  rdf::NamedResource rhs("predicate");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
// create_resource builds a value the session does not hold until a consequent asserts it
// (F_expr::to_r_index, then RManager::insert_rdfast). As an operand of another operator in
// the same expression it does not exist yet: exist gives false, exist_not true, size_of 0.
// Documented behaviour, not a defect: use create_resource's result as a consequent's term.
TEST_F(ExprOpTest, CreateResourceAsAnOperand) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rmgr->create_resource("predicate");
  CreateResourceVisitor create_op(this->rete_session.get(), nullptr);
  auto created = boost::apply_visitor(create_op, rdf::RdfAstType(rdf::LString("fresh")));
  ASSERT_EQ(created, rdf::RdfAstType(rdf::NamedResource("fresh")));
  EXPECT_EQ(rmgr->get_resource(std::string("fresh")), nullptr);

  rdf::RdfAstType rhs(rdf::NamedResource("predicate"));
  ExistVisitor exist_op(this->rete_session.get(), nullptr);
  ExistNotVisitor exist_not_op(this->rete_session.get(), nullptr);
  SizeOfVisitor size_op(this->rete_session.get(), nullptr);
  EXPECT_EQ(boost::apply_visitor(exist_op, created, rhs), rdf::RdfAstType(rdf::LInt32(0)));
  EXPECT_EQ(boost::apply_visitor(exist_not_op, created, rhs), rdf::RdfAstType(rdf::LInt32(1)));
  EXPECT_EQ(boost::apply_visitor(size_op, created, rhs), rdf::RdfAstType(rdf::LInt32(0)));
  // The operators read the names and leave the operands as they were.
  EXPECT_EQ(created, rdf::RdfAstType(rdf::NamedResource("fresh")));
  EXPECT_EQ(rhs, rdf::RdfAstType(rdf::NamedResource("predicate")));

  // Asserted as a consequent's term, it is a resource like any other.
  auto subject = rmgr->insert_rdfast(created);
  sess->insert(subject, rmgr->get_resource(std::string("predicate")), rmgr->create_literal("object"));
  EXPECT_EQ(boost::apply_visitor(exist_op, created, rhs), rdf::RdfAstType(rdf::LInt32(1)));
  EXPECT_EQ(boost::apply_visitor(size_op, created, rhs), rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, RegexVisitor1) {
  RegexVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("12345");
  rdf::LString rhs("(\\d*)");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("12345")));
}
TEST_F(ExprOpTest, ApplyFormatVisitor1) {
  ApplyFormatVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(5);
  rdf::LString rhs("The answer is: %d");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("The answer is: 5")));
}
TEST_F(ExprOpTest, ApplyFormatVisitor2) {
  ApplyFormatVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate  lhs(rdf::date(2020,3,19));
  rdf::LString rhs("The answer is: %04d%02d%02d");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("The answer is: 20200319")));
}
TEST_F(ExprOpTest, StartsWithVisitor1) {
  StartsWithVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("Hello");
  rdf::LString rhs("Hel");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, ContainsVisitor1) {
  ContainsVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("Hello");
  rdf::LString rhs("ll");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, GeVisitor1) {
  GeVisitor op(this->rete_session.get(), nullptr);
  {
    rdf::LString lhs("Hello");
    rdf::LString rhs("Hello");
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.1);
    rdf::LDouble rhs(22.0);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LDouble rhs(22.1);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LDouble rhs(22.0);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LInt32 rhs(21);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(21.0);
    rdf::LInt32 rhs(22);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LInt32 rhs(22);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
}
TEST_F(ExprOpTest, GtVisitor1) {
  GtVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("Hello1");
  rdf::LString rhs("Hello");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, LeVisitor1) {
  LeVisitor op(this->rete_session.get(), nullptr);
  {
    rdf::LString lhs("Hello");
    rdf::LString rhs("Hello");
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.1);
    rdf::LDouble rhs(22.0);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LDouble rhs(22.1);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LDouble rhs(22.0);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LInt32 rhs(21);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
  }
  {
    rdf::LDouble lhs(21.0);
    rdf::LInt32 rhs(22);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
  {
    rdf::LDouble lhs(22.0);
    rdf::LInt32 rhs(22);
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
  }
}
TEST_F(ExprOpTest, LtVisitor1) {
  LtVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("Hell");
  rdf::LString rhs("Hello");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, NeVisitor4) {
  NeVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("Hello1");
  rdf::LString rhs("Hello2");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, NeVisitor1) {
  NeVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("Hello1");
  rdf::NamedResource rhs("Hello2");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, NeVisitor2) {
  NeVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("Hello1");
  rdf::NamedResource rhs("Hello2");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, NeVisitor3) {
  NeVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("Hello1");
  rdf::NamedResource rhs("Hello1");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
}
TEST_F(ExprOpTest, EqVisitor1) {
  EqVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(5);
  rdf::LDouble rhs(5);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, AndVisitor1) {
  AndVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(1);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, AndVisitor2) {
  AndVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(0);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(0)));
}
TEST_F(ExprOpTest, OrVisitor1) {
  OrVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(1);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, OrVisitor2) {
  OrVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(0);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, MultVisitor1) {
  MultVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(4);
  rdf::LInt32 rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(8)));
}
TEST_F(ExprOpTest, MultVisitor2) {
  MultVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(4);
  rdf::LDouble rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDouble(8)));
}
TEST_F(ExprOpTest, DivVisitor1) {
  DivVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(4);
  rdf::LInt32 rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(2)));
}
TEST_F(ExprOpTest, DivVisitor2) {
  DivVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(4);
  rdf::LDouble rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDouble(2)));
}

TEST_F(ExprOpTest, SubsVisitor1) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(-2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(3)));
}
TEST_F(ExprOpTest, SubsVisitor2) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LDouble rhs(1);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDouble(0)));   // an LInt32 until 2026-10
}
TEST_F(ExprOpTest, SubsVisitor3) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LDate  rhs(rdf::date(2020,3,20));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::Null()));
}
TEST_F(ExprOpTest, SubsVisitor4) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate  lhs(rdf::date(2020,3,20));
  rdf::LInt32 rhs(1);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDate(rdf::date(2020, 3, 19))));
}
TEST_F(ExprOpTest, SubsVisitor5) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate  lhs(rdf::date(2020,3,20));
  rdf::LInt32 rhs(-1);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDate(rdf::date(2020, 3, 21))));
}
TEST_F(ExprOpTest, SubsVisitor6) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate  lhs(rdf::date(2020,3,20));
  rdf::LDate  rhs(rdf::date(2020,3,19));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(1)));
}
TEST_F(ExprOpTest, SubsVisitor7) {
  SubsVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate  lhs(rdf::date(2020,3,19));
  rdf::LDate  rhs(rdf::date(2020,3,20));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(-1)));
}

TEST_F(ExprOpTest, AddVisistorTest1) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(-2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(-1)));
}
TEST_F(ExprOpTest, AddVisistorTest2) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LUInt32 rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(3)));
}
TEST_F(ExprOpTest, AddVisistorTest3) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt64 rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(3)));
}
TEST_F(ExprOpTest, AddVisistorTest4) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LUInt64 rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(3)));
}
TEST_F(ExprOpTest, AddVisistorTest5) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LDouble rhs(2.0);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDouble(3)));   // an LInt32 until 2026-10
}
TEST_F(ExprOpTest, AddVisistorTest6) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LDate rhs(rdf::date(2019, 3, 7));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDate(rdf::date(2019, 3, 8))));
}
TEST_F(ExprOpTest, AddVisistorTest7) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LDate rhs(rdf::date(2019, 3, 7));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(rhs), rdf::RdfAstType(lhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDate(rdf::date(2019, 3, 8))));
}
TEST_F(ExprOpTest, AddVisistorTest8) {
  AddVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(-1);
  rdf::LDate rhs(rdf::date(2019, 3, 7));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LDate(rdf::date(2019, 3, 6))));
}

// Tests for age_as_of and age_in_months_as_of
TEST_F(ExprOpTest, AgeVisistorTest1) {
  AgeAsOfVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate lhs(rdf::date(2000, 7, 27));
  rdf::LDate rhs(rdf::date(2020, 8, 27));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(20)));
}
TEST_F(ExprOpTest, AgeVisistorTest2) {
  AgeAsOfVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate lhs(rdf::date(2000, 7, 27));
  rdf::LDate rhs(rdf::date(2020, 6, 27));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(19)));
}

// age_as_of compares the month and day (2026-12-20), so the age goes up on the birthday
// itself whether or not either year is a leap year, and someone born on 29 February is a
// year older on 1 March in a year with no 29 February, as PostgreSQL's age() gives.
// Until then it compared the day of the year, and the rows marked "was" were a day off.
TEST_F(ExprOpTest, AgeAsOfComparesTheMonthAndDay) {
  AgeAsOfVisitor op(this->rete_session.get(), nullptr);
  struct Row { int by, bm, bd, ay, am, ad, age; char const* why; };
  Row rows[] = {
    // the birthday, the day before and the day after, no leap year between the two
    {1960,  6, 15, 2025,  6, 15, 65, "the birthday"},
    {1960,  6, 15, 2025,  6, 14, 64, "the day before"},
    {1960,  6, 15, 2025,  6, 16, 65, "the day after"},
    {1961,  6, 15, 2026,  6, 15, 65, "the birthday, neither a leap year"},
    {1961,  6, 15, 2026,  6, 14, 64, "the day before, neither a leap year"},
    // 31 December and 1 January
    {2000, 12, 31, 2025, 12, 31, 25, "31 December, born in a leap year (was 24)"},
    {2000, 12, 31, 2025, 12, 30, 24, "30 December, born 31 December in a leap year"},
    {2001, 12, 31, 2024, 12, 31, 23, "31 December, as of a leap year"},
    {2001, 12, 31, 2024, 12, 30, 22, "the day before 31 December, as of a leap year (was 23)"},
    {2000,  1,  1, 2025,  1,  1, 25, "1 January"},
    {2000,  1,  1, 2024, 12, 31, 24, "31 December, born 1 January"},
    // a birthday after February when one year is a leap year and the other is not
    {2000,  3,  1, 2025,  3,  1, 25, "1 March, born in a leap year (was 24)"},
    {2000,  3,  1, 2025,  2, 28, 24, "28 February, born 1 March in a leap year"},
    {2001,  3,  1, 2024,  3,  1, 23, "1 March, as of a leap year"},
    {2001,  3,  1, 2024,  2, 29, 22, "29 February, born 1 March (was 23)"},
    {2001,  3,  2, 2024,  3,  1, 22, "the day before 2 March, as of a leap year (was 23)"},
    {2001,  3,  2, 2024,  3,  2, 23, "2 March, as of a leap year"},
    {2004,  7,  4, 2028,  7,  4, 24, "both leap years"},
    {2004,  7,  4, 2028,  7,  3, 23, "the day before, both leap years"},
    // born on 29 February
    {2000,  2, 29, 2025,  2, 28, 24, "28 February, born 29 February, no 29 February this year"},
    {2000,  2, 29, 2025,  3,  1, 25, "1 March, born 29 February, no 29 February this year"},
    {2000,  2, 29, 2024,  2, 29, 24, "29 February, born 29 February"},
    {2000,  2, 29, 2024,  2, 28, 23, "28 February, born 29 February, a leap year"},
    {2000,  2, 29, 2024,  3,  1, 24, "1 March, born 29 February, a leap year"},
    // February before the 29th is the same in every year
    {2000,  2, 28, 2025,  2, 28, 25, "28 February, born in a leap year"},
    {2001,  2, 28, 2024,  2, 28, 23, "28 February, as of a leap year"},
    {2001,  2, 28, 2024,  2, 27, 22, "27 February, born 28 February"},
    // the same day and before the birth date
    {2025,  5,  5, 2025,  5,  5,  0, "the day of birth"},
    {2025,  5,  5, 2025,  5,  4, -1, "the day before birth"},
  };
  for(auto const& r: rows) {
    rdf::LDate lhs(rdf::date(r.by, r.bm, r.bd));
    rdf::LDate rhs(rdf::date(r.ay, r.am, r.ad));
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(r.age)))
      << r.by << "-" << r.bm << "-" << r.bd << " age_as_of "
      << r.ay << "-" << r.am << "-" << r.ad << ": " << r.why;
  }
}

TEST_F(ExprOpTest, AgeVisistorTest3) {
  AgeInMonthsAsOfVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate lhs(rdf::date(2000, 7, 27));
  rdf::LDate rhs(rdf::date(2020, 9, 27));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(20*12 + 2)));
}
TEST_F(ExprOpTest, AgeVisistorTest4) {
  AgeInMonthsAsOfVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate lhs(rdf::date(2000, 7, 27));
  rdf::LDate rhs(rdf::date(2020, 4, 27));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  // 19 years and 9 months; 232 (19*12 + 4) until 2026-12-20, which left out the 5
  // months from July to December of the birth year
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(19*12 + 9)));
}

// age_in_months_as_of counts the whole months from the birth date to the as-of date
// (2026-12-20): a month counts on the day of the month the person was born on, and a day
// the as-of month does not have is not reached in it, so born on the 31st the month counts
// on the 1st of the month after a shorter month, as PostgreSQL's age() gives. Until then it
// compared the day of the year and was up to 11 months too young or a month too old; the
// rows marked "was" give what it gave.
TEST_F(ExprOpTest, AgeInMonthsAsOfCountsWholeMonths) {
  AgeInMonthsAsOfVisitor op(this->rete_session.get(), nullptr);
  struct Row { int by, bm, bd, ay, am, ad, months; char const* why; };
  Row rows[] = {
    // the birthday, the day before and the day after
    {1960,  6, 15, 2025,  6, 15, 65*12,      "the birthday (was 774)"},
    {1960,  6, 15, 2025,  6, 14, 64*12 + 11, "the day before the birthday (was 774)"},
    {1960,  6, 15, 2025,  6, 16, 65*12,      "the day after the birthday (was 774)"},
    // each month boundary: the day of the month born on, and the day before it
    {2000,  7, 27, 2020,  8, 26, 20*12,      "the day before a month (was 241)"},
    {2000,  7, 27, 2020,  8, 27, 20*12 + 1,  "a month"},
    {2000,  7, 27, 2020, 12, 27, 20*12 + 5,  "December"},
    {2000,  7, 27, 2021,  1, 26, 20*12 + 5,  "the day before a month, across a new year (was 241)"},
    {2000,  7, 27, 2021,  1, 27, 20*12 + 6,  "a month, across a new year (was 241)"},
    {2000,  7, 27, 2021,  6, 27, 20*12 + 11, "the month before the birthday (was 246)"},
    {2000,  7,  1, 2020,  7,  1, 20*12,      "born on the 1st, the birthday (was 235)"},
    {2000,  7,  1, 2020,  6, 30, 19*12 + 11, "born on the 1st, the day before (was 234)"},
    // a December birthday, before it and on it
    {1990, 12, 20, 2025, 12, 19, 34*12 + 11, "December, before a December birthday (was 420)"},
    {1990, 12, 20, 2025, 12, 20, 35*12,      "a December birthday"},
    {1990, 12, 20, 2025, 11, 20, 34*12 + 11, "November, born in December"},
    {1990, 12, 31, 2025, 12, 30, 34*12 + 11, "30 December, born 31 December (was 420)"},
    {1990, 12, 31, 2025, 12, 31, 35*12,      "31 December, born 31 December"},
    {1990,  1,  1, 2025, 12, 31, 35*12 + 11, "31 December, born 1 January"},
    // born on the 31st: a shorter month's last day is not the 31st
    {2025,  1, 31, 2025,  2, 28,  0,         "28 February, born 31 January (was 1)"},
    {2025,  1, 31, 2025,  3,  1,  1,         "1 March, born 31 January (was 2)"},
    {2025,  1, 31, 2025,  3, 31,  2,         "31 March, born 31 January"},
    {2025,  1, 31, 2025,  4, 30,  2,         "30 April, born 31 January (was 3)"},
    {2025,  1, 31, 2025,  5,  1,  3,         "1 May, born 31 January (was 4)"},
    {2024,  1, 30, 2024,  2, 29,  0,         "29 February, born 30 January (was 1)"},
    {2024,  1, 30, 2024,  3,  1,  1,         "1 March, born 30 January (was 2)"},
    // leap years
    {2000,  2, 29, 2025,  2, 28, 24*12 + 11, "28 February, born 29 February, no 29 February this year (was 290)"},
    {2000,  2, 29, 2025,  3,  1, 25*12,      "1 March, born 29 February, no 29 February this year (was 291)"},
    {2000,  2, 29, 2024,  2, 29, 24*12,      "29 February, born 29 February (was 278)"},
    {2000,  2, 29, 2024,  2, 28, 23*12 + 11, "28 February, born 29 February, a leap year (was 278)"},
    {2000,  3,  1, 2025,  3,  1, 25*12,      "1 March, born in a leap year (was 291)"},
    {2001,  3,  1, 2024,  2, 29, 22*12 + 11, "29 February, born 1 March (was 266)"},
    {2001,  3,  1, 2024,  3,  1, 23*12,      "1 March, as of a leap year"},
    // the day of birth, and before the birth date: negative, -1 the day before, as age_as_of is
    {2025,  5,  5, 2025,  5,  5,  0,         "the day of birth (was -7)"},
    {2025,  5,  5, 2025,  5,  4, -1,         "the day before birth (was -7)"},
    {2025,  5,  5, 2025,  4,  5, -1,         "a month before birth (was -8)"},
    {2025,  5,  5, 2025,  4,  4, -2,         "a month and a day before birth (was -8)"},
    {2025,  5,  5, 2024,  5,  5, -12,        "a year before birth"},
  };
  for(auto const& r: rows) {
    rdf::LDate lhs(rdf::date(r.by, r.bm, r.bd));
    rdf::LDate rhs(rdf::date(r.ay, r.am, r.ad));
    auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(r.months)))
      << r.by << "-" << r.bm << "-" << r.bd << " age_in_months_as_of "
      << r.ay << "-" << r.am << "-" << r.ad << ": " << r.why;
    // a birth date given as text is the same
    std::ostringstream text;
    text << r.by << "-" << std::setw(2) << std::setfill('0') << r.bm << "-" << std::setw(2) << r.bd;
    res = boost::apply_visitor(op, rdf::RdfAstType(rdf::LString(text.str())), rdf::RdfAstType(rhs));
    EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32(r.months))) << "text " << text.str() << ": " << r.why;
  }
  // null, and text that is not a date, are null
  rdf::LDate d(rdf::date(2000, 7, 27));
  EXPECT_EQ(boost::apply_visitor(op, rdf::RdfAstType(rdf::Null()), rdf::RdfAstType(d)), rdf::RdfAstType(rdf::Null()));
  EXPECT_EQ(boost::apply_visitor(op, rdf::RdfAstType(d), rdf::RdfAstType(rdf::Null())), rdf::RdfAstType(rdf::Null()));
  EXPECT_EQ(boost::apply_visitor(op, rdf::RdfAstType(rdf::LString("not a date")), rdf::RdfAstType(d)), rdf::RdfAstType(rdf::Null()));
}

// The age in months divided by 12, rounded down, is age_as_of, for every birth date in a
// leap year and in the year after it and every as-of date of a leap year and the year after
// it, before the birth date included.
TEST_F(ExprOpTest, AgeInMonthsAsOfIsAgeAsOfInYears) {
  AgeInMonthsAsOfVisitor months_op(this->rete_session.get(), nullptr);
  AgeAsOfVisitor years_op(this->rete_session.get(), nullptr);
  auto floor12 = [](int m) { return m >= 0 ? m / 12 : -((-m + 11) / 12); };
  int checked = 0, wrong = 0;
  for(rdf::date b(2000, 1, 1); b <= rdf::date(2001, 12, 31); b += boost::gregorian::days(1)) {
    for(rdf::date a(1999, 12, 1); a <= rdf::date(2001, 12, 31); a += boost::gregorian::days(7)) {
      auto m = boost::apply_visitor(months_op, rdf::RdfAstType(rdf::LDate(b)), rdf::RdfAstType(rdf::LDate(a)));
      auto y = boost::apply_visitor(years_op, rdf::RdfAstType(rdf::LDate(b)), rdf::RdfAstType(rdf::LDate(a)));
      checked++;
      if(rdf::RdfAstType(rdf::LInt32(floor12(boost::get<rdf::LInt32>(m).data))) != y) {
        if(++wrong <= 5) ADD_FAILURE() << b << " to " << a << ": " << m << " months, age_as_of " << y;
      }
    }
    for(rdf::date a(2024, 1, 1); a <= rdf::date(2025, 12, 31); a += boost::gregorian::days(1)) {
      auto m = boost::apply_visitor(months_op, rdf::RdfAstType(rdf::LDate(b)), rdf::RdfAstType(rdf::LDate(a)));
      auto y = boost::apply_visitor(years_op, rdf::RdfAstType(rdf::LDate(b)), rdf::RdfAstType(rdf::LDate(a)));
      checked++;
      if(rdf::RdfAstType(rdf::LInt32(floor12(boost::get<rdf::LInt32>(m).data))) != y) {
        if(++wrong <= 5) ADD_FAILURE() << b << " to " << a << ": " << m << " months, age_as_of " << y;
      }
    }
  }
  EXPECT_EQ(wrong, 0) << "of " << checked;
  EXPECT_GT(checked, 500000);
}
TEST_F(ExprOpTest, MonthPeriodOfTest1) {
  MonthPeriodVisitor op(this->rete_session.get(), nullptr);
  rdf::LDate lhs(rdf::date(2000, 7, 27));
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LInt32((2000-1970)*12 + 7)));
}
// String operator: substring_of
TEST_F(ExprOpTest, SubstringOfVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index config = rmgr->create_resource("config");
  sess->insert(config, rmgr->jets()->jets__from, rmgr->create_literal(2));
  sess->insert(config, rmgr->jets()->jets__length, rmgr->create_literal(4));
  SubstringOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("config");
  rdf::LString rhs("==Allo===");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("Allo")));
}
TEST_F(ExprOpTest, SubstringOfVisitor3) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index config = rmgr->create_resource("config");
  sess->insert(config, rmgr->jets()->jets__from, rmgr->create_literal(2));
  sess->insert(config, rmgr->jets()->jets__length, rmgr->create_literal(-3));
  SubstringOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("config");
  rdf::LString rhs("==Allo===");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("Allo")));
}
TEST_F(ExprOpTest, SubstringOfVisitor2) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index config = rmgr->create_resource("config");
  sess->insert(config, rmgr->jets()->jets__from, rmgr->create_literal(2));
  sess->insert(config, rmgr->jets()->jets__length, rmgr->create_literal(20));
  SubstringOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("config");
  rdf::LString rhs("==Allo");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("Allo")));
}
// The edges of substring_of: each row is jets:from, jets:length, the text and the
// result. A cut longer than the text gives an empty string, never the remainder and
// never an exception; a cut that runs past the end gives what is there.
TEST_F(ExprOpTest, SubstringOfVisitorEdges) {
  struct Row { std::int32_t from; std::int32_t length; std::string text; std::string want; };
  std::vector<Row> rows = {
    // a positive length within the text
    {0, 3, "abcdef", "abc"},
    {2, 2, "abcdef", "cd"},
    {1, 0, "abcdef", ""},
    // a negative length within the text drops characters from the end
    {0, -3, "abcdef", "abc"},
    {1, -2, "abcdef", "bcd"},
    {2, -4, "abcdef", ""},
    // a negative length on a text too short for the cut
    {0, -3, "ab", ""},
    {0, -3, "abc", ""},
    {2, -3, "abcd", ""},
    {0, -1, "", ""},
    {0, std::numeric_limits<std::int32_t>::min(), "abc", ""},
    // jets:from at the end of the text
    {3, 2, "abc", ""},
    {3, -1, "abc", ""},
    {0, 2, "", ""},
    // jets:from past the end of the text
    {4, 2, "abc", ""},
    {10, -1, "abc", ""},
    {std::numeric_limits<std::int32_t>::max(), 1, "abc", ""},
    // jets:from + jets:length past the end gives the available characters
    {1, 10, "abc", "bc"},
    {0, std::numeric_limits<std::int32_t>::max(), "abc", "abc"},
    {2, std::numeric_limits<std::int32_t>::max(), "abc", "c"},
    // a negative jets:from
    {-1, 2, "abc", ""},
    {-1, -1, "abc", ""},
    {std::numeric_limits<std::int32_t>::min(), 2, "abc", ""},
    // positions and lengths count characters (code points), not bytes: "é" is two
    // bytes in UTF-8 (C3 A9), "€" three (E2 82 AC), "😀" four (F0 9F 98 80)
    {0, 1, "\xc3\xa9t\xc3\xa9", "\xc3\xa9"},         // bytes split the "é"
    {0, 3, "\xc3\xa9t\xc3\xa9", "\xc3\xa9t\xc3\xa9"},
    {1, 1, "\xc3\xa9t\xc3\xa9", "t"},
    {2, 5, "\xc3\xa9t\xc3\xa9", "\xc3\xa9"},
    {3, 1, "\xc3\xa9t\xc3\xa9", ""},                  // past the 3 characters
    {0, -1, "\xc3\xa9t\xc3\xa9", "\xc3\xa9t"},
    {1, 1, "5\xe2\x82\xac!", "\xe2\x82\xac"},
    {0, -1, "5\xe2\x82\xac", "5"},
    {1, 1, "a\xf0\x9f\x98\x80" "b", "\xf0\x9f\x98\x80"},
    {2, 1, "a\xf0\x9f\x98\x80" "b", "b"},
    // no normalisation: "e" and a combining acute (CC 81) are two characters
    {0, 1, "e\xcc\x81t", "e"},
    {1, 2, "e\xcc\x81t", "\xcc\x81t"},
    // a byte that does not start a valid sequence is one character, kept as it is
    {1, 1, "a\xff" "b", "\xff"},
    {2, 1, "a\xff" "b", "b"},
    {0, 2, "\x80\x80", "\x80\x80"},                    // stray continuation bytes
    {1, 2, "a\xe2\x82", "\xe2\x82"},                   // a truncated sequence: two characters
    {2, 1, "a\xe2\x82", "\x82"},
    {0, 2, "\xc0\xafx", "\xc0\xaf"},                    // an overlong form: two characters
  };
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  SubstringOfVisitor op(this->rete_session.get(), nullptr);
  for(size_t i = 0; i < rows.size(); ++i) {
    auto const& r = rows[i];
    auto name = "config" + std::to_string(i);
    rdf::r_index config = rmgr->create_resource(name);
    sess->insert(config, rmgr->jets()->jets__from, rmgr->create_literal(r.from));
    sess->insert(config, rmgr->jets()->jets__length, rmgr->create_literal(r.length));
    RDFTTYPE res;
    try {
      res = boost::apply_visitor(op, RDFTTYPE(rdf::NamedResource(name)), RDFTTYPE(rdf::LString(r.text)));
    } catch(std::exception const& e) {
      res = rdf::LString(std::string("threw: ") + e.what());
    }
    EXPECT_EQ(res, RDFTTYPE(rdf::LString(r.want)))
      << "from " << r.from << ", length " << r.length << ", text \"" << r.text << "\"";
  }
}
TEST_F(ExprOpTest, CharAtVisitor1) {
  CharAtVisitor op(this->rete_session.get(), nullptr);
  rdf::LString lhs("==Allo");
  rdf::LInt32 rhs(2);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("A")));
}
TEST_F(ExprOpTest, ReplaceCharOfVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index config = rmgr->create_resource("config");
  sess->insert(config, rmgr->jets()->jets__replace_chars, rmgr->create_literal("`' "));
  sess->insert(config, rmgr->jets()->jets__replace_with, rmgr->create_literal("_"));
  ReplaceCharOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("config");
  rdf::LString rhs("something`that'different or else");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("something_that_different_or_else")));
}
TEST_F(ExprOpTest, ReplaceCharOfVisitor2) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  rdf::r_index config = rmgr->create_resource("config");
  sess->insert(config, rmgr->jets()->jets__replace_chars, rmgr->create_literal("`' "));
  sess->insert(config, rmgr->jets()->jets__replace_with, rmgr->create_literal("_"));
  ReplaceCharOfVisitor op(this->rete_session.get(), nullptr);
  rdf::NamedResource lhs("config");
  rdf::LString rhs("something`that");
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  EXPECT_EQ(res, rdf::RdfAstType(rdf::LString("something_that")));
}

// replace_char_of reads jets:replace_chars as UTF-8 characters (code points), not bytes.
// Each row is jets:replace_chars, jets:replace_with, the text and the result; a result of
// null is "<null>". "\xc3\xa9" is é and "\xc3\xa0" is à: they share the lead byte 0xC3, which
// a byte-by-byte replacement broke.
TEST_F(ExprOpTest, ReplaceCharOfVisitorCharacters) {
  struct Row { std::string chars; std::string with; std::string text; std::string want; };
  std::vector<Row> rows = {
    // ASCII, as it always was
    {"`' ", "_", "it's a `test`", "it_s_a__test_"},
    {"-.", "", "1-800.555", "1800555"},
    {"", "_", "unchanged text", "unchanged text"},
    // the characters are replaced in turn, each over what the earlier turns produced:
    // the "b"s inserted for "a" are then replaced by "bb" themselves
    {"ab", "bb", "a", "bbbb"},
    {"ba", "bb", "a", "bb"},
    // a character outside ASCII is replaced whole, and only it: à is left as it was
    {"\xc3\xa9", "e", "\xc3\xa9t\xc3\xa9 \xc3\xa0 Paris", "ete \xc3\xa0 Paris"},
    {"\xc3\xa9\xc3\xa0", "", "d\xc3\xa9j\xc3\xa0 vu", "dj vu"},
    // a replacement of more than one byte
    {"-", "\xe2\x80\x94", "a-b", "a\xe2\x80\x94" "b"},
    {"\xc3\xa9", "\xc3\xa8", "\xc3\xa9l\xc3\xa8ve", "\xc3\xa8l\xc3\xa8ve"},
    // three- and four-byte characters: \xe2\x82\xac is the euro sign, \xf0\x9f\x98\x80 an emoji
    {"\xe2\x82\xac\xf0\x9f\x98\x80", "?", "10\xe2\x82\xac \xf0\x9f\x98\x80!", "10? ?!"},
    // jets:replace_chars that is not valid UTF-8 is a configuration error: null
    {"\xc3", "e", "\xc3\xa9t\xc3\xa9", "<null>"},
    {"a\xa9", "e", "abc", "<null>"},
    {"\xc0\xaf", "e", "a/b", "<null>"},          // an overlong "/"
    {"\xed\xa0\x80", "e", "xyz", "<null>"},      // a surrogate, U+D800
  };
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto const* jr = rmgr->jets();
  ReplaceCharOfVisitor op(this->rete_session.get(), nullptr);
  for(size_t i = 0; i < rows.size(); ++i) {
    auto const& r = rows[i];
    auto name = "rcconfig" + std::to_string(i);
    rdf::r_index config = rmgr->create_resource(name);
    sess->insert(config, jr->jets__replace_chars, rmgr->create_literal(r.chars));
    sess->insert(config, jr->jets__replace_with, rmgr->create_literal(r.with));
    RDFTTYPE res;
    try {
      res = boost::apply_visitor(op, RDFTTYPE(rdf::NamedResource(name)), RDFTTYPE(rdf::LString(r.text)));
    } catch(std::exception const& e) {
      res = rdf::LString(std::string("threw: ") + e.what());
    }
    if(r.want == "<null>") {
      EXPECT_EQ(res, RDFTTYPE(rdf::Null())) << "row " << i;
    } else {
      EXPECT_EQ(res, RDFTTYPE(rdf::LString(r.want))) << "row " << i;
    }
  }
  // each invalid row inserted its error, which names the text (so the rows' texts differ)
  int errors = 0;
  for(auto itor = sess->find(jr->jets__istate, jr->jets__exception); not itor.is_end(); itor.next()) {
    auto const& v = *itor.get_object();
    if(v.which() == rdf::rdf_literal_string_t and
       boost::get<rdf::LString>(v).data.find("not valid UTF-8") != std::string::npos) errors++;
  }
  EXPECT_EQ(errors, 4);
}

TEST_F(ExprOpTest, SplitUtf8Chars) {
  std::vector<std::string> chars;
  EXPECT_TRUE(split_utf8_chars("", chars));
  EXPECT_TRUE(chars.empty());
  EXPECT_TRUE(split_utf8_chars("a\xc3\xa9\xe2\x82\xac\xf0\x9f\x98\x80", chars));
  EXPECT_EQ(chars, (std::vector<std::string>{"a", "\xc3\xa9", "\xe2\x82\xac", "\xf0\x9f\x98\x80"}));
  for(auto bad: {"\x80", "\xc3", "\xc3\x28", "\xc1\xbf", "\xe0\x80\xaf", "\xed\xbf\xbf",
                 "\xf0\x80\x80\xaf", "\xf4\x90\x80\x80", "\xf5\x80\x80\x80", "\xff"}) {
    std::vector<std::string> out;
    EXPECT_FALSE(split_utf8_chars(bad, out)) << "a " << std::string(bad).size() << "-byte case";
  }
}

TEST_F(ExprOpTest, RangeVisitor1) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  RangeVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(1);
  rdf::LInt32 rhs(3);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));

  // std::cout << sess << std::endl;
  rdf::r_index s = rmgr->get_bnode(get_key(&res));
  rdf::r_index p = rmgr->create_resource("jets:range_value");
  EXPECT_FALSE(sess->contains(s, p, rmgr->create_literal(0)));
  EXPECT_TRUE(sess->contains(s, p, rmgr->create_literal(1)));
  EXPECT_TRUE(sess->contains(s, p, rmgr->create_literal(2)));
  EXPECT_TRUE(sess->contains(s, p, rmgr->create_literal(3)));
  EXPECT_FALSE(sess->contains(s, p, rmgr->create_literal(4)));
}

TEST_F(ExprOpTest, RangeVisitor2) {
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  RangeVisitor op(this->rete_session.get(), nullptr);
  rdf::LInt32 lhs(0);
  rdf::LInt32 rhs(3);
  auto res = boost::apply_visitor(op, rdf::RdfAstType(lhs), rdf::RdfAstType(rhs));
  // std::cout << sess << std::endl;
  rdf::r_index s = rmgr->get_bnode(get_key(&res));
  rdf::r_index p = rmgr->create_resource("jets:range_value");
  EXPECT_TRUE(sess->contains(s, p, rmgr->create_literal(0)));
  EXPECT_TRUE(sess->contains(s, p, rmgr->create_literal(1)));
  EXPECT_TRUE(sess->contains(s, p, rmgr->create_literal(2)));
  EXPECT_FALSE(sess->contains(s, p, rmgr->create_literal(3)));
  EXPECT_FALSE(sess->contains(s, p, rmgr->create_literal(4)));
}

// sum_values over a property whose values a hash set holds, so the order they are met
// in is the set's. Many subjects, each with values of its own, inserted from a different
// one for each subject: some subject meets each kind of value first, and the sum must
// not depend on which.
class SumValuesOrderTest : public ExprOpTest {
 protected:
  // (s_i, amount, v) for each v of values(i); the sum, and the expected sum, per subject
  template<class Values, class Expected>
  void expect_sums(Values values, Expected expected, int subjects = 64)
  {
    auto * sess = this->rete_session->rdf_session();
    auto rmgr = sess->rmgr();
    auto p = rmgr->create_resource("amount");
    for(int i=0; i<subjects; i++) {
      auto name = "subject" + std::to_string(i) + "_" + std::to_string(this->batch);
      auto s = rmgr->create_resource(name);
      // inserted from a different value for each subject: a small table can keep the
      // order of insertion
      auto vs = values(rmgr, i);
      for(size_t k=0; k<vs.size(); k++) sess->insert(s, p, vs[(k + i) % vs.size()]);
      auto first = sess->find(s, p);
      if(not first.is_end() and first.get_object()->which() == rdf::rdf_null_t) this->null_first++;
      SumValuesVisitor op(this->rete_session.get(), nullptr);
      auto sum = boost::apply_visitor(op, rdf::RdfAstType(rdf::NamedResource(name)),
        rdf::RdfAstType(rdf::NamedResource("amount")));
      EXPECT_EQ(sum, expected(i)) << "subject " << i << ": " << sum;
    }
    this->batch++;
  }
  int batch = 0;
  int null_first = 0;   // subjects whose first value met is null
};

using Values = std::vector<rdf::r_index>;

TEST_F(SumValuesOrderTest, ANullIsSkippedWhereverItComes) {
  expect_sums([](auto rmgr, int i) { return Values{rmgr->get_null(), 
      rmgr->create_literal(1.5 + i), rmgr->create_literal(0.25 + i)}; },
    [](int i) { return RDFTTYPE(rdf::LDouble(1.75 + 2*i)); });
  expect_sums([](auto rmgr, int i) { return Values{rmgr->get_null(), 
      rmgr->create_literal(int32_t(100 + i)), rmgr->create_literal(int32_t(1000 + i))}; },
    [](int i) { return RDFTTYPE(rdf::LInt32(1100 + 2*i)); });
  EXPECT_GT(this->null_first, 0) << "no subject met its null first: the case is not exercised";
  // only nulls: null
  expect_sums([](auto rmgr, int) { return Values{rmgr->get_null()}; },
    [](int) { return RDFTTYPE(rdf::RDFNull()); }, 4);
}

// A value that is not a number cannot be summed: the sum is null, wherever it comes.
// Until 2026-10 text concatenated, and 5, "x", 2 gave "x25" or no answer by order.
TEST_F(SumValuesOrderTest, AValueThatIsNotANumberMakesItNull) {
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal(int32_t(5 + i)),
      rmgr->create_literal("x" + std::to_string(i)), rmgr->create_literal(int32_t(2))}; },
    [](int) { return RDFTTYPE(rdf::RDFNull()); });
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal("a" + std::to_string(i)),
      rmgr->create_literal("b" + std::to_string(i))}; },
    [](int) { return RDFTTYPE(rdf::RDFNull()); });
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal(uint32_t(10 + i)),
      rmgr->create_literal(uint32_t(2)), rmgr->create_literal(uint32_t(4))}; },
    [](int i) { return RDFTTYPE(rdf::LUInt32(16 + i)); });
}

TEST_F(SumValuesOrderTest, ADoubleMakesTheSumADouble) {
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal(int32_t(i)), 
      rmgr->create_literal(0.5 + i)}; },
    [](int i) { return RDFTTYPE(rdf::LDouble(0.5 + 2*i)); });
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal(int32_t(i)), 
      rmgr->create_literal(int64_t(1000 + i)), rmgr->create_literal(0.25 + i), rmgr->get_null()}; },
    [](int i) { return RDFTTYPE(rdf::LDouble(1000.25 + 3*i)); });
}

TEST_F(SumValuesOrderTest, IntegersTakeTheWidestTypePresent) {
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal(int32_t(i)), 
      rmgr->create_literal(int64_t(5000000000 + i))}; },
    [](int i) { return RDFTTYPE(rdf::LInt64(5000000000 + 2*i)); });
  expect_sums([](auto rmgr, int i) { return Values{rmgr->create_literal(int32_t(-1 - i)), 
      rmgr->create_literal(uint32_t(10 + 2*i))}; },
    [](int i) { return RDFTTYPE(rdf::LUInt32(9 + i)); });
}

// A double as text is its shortest round-trip digits, in plain notation. This table
// is the specification of rdf::double_to_text. It was written as the Go engine's table and
// shared with it, so that both engines wrote the same text, until the Go engine's retirement
// (decided 2026-10-22).
struct DoubleText { double v; char const* text; };
std::vector<DoubleText> const& double_text_table()
{
  static std::vector<DoubleText> const t = {
    {991, "991"},
    {-991, "-991"},
    {0, "0"},
    {-0.0, "-0"},
    {1, "1"},
    {0.5, "0.5"},
    {-2.75, "-2.75"},
    {1.5, "1.5"},
    {100.1, "100.1"},
    {12.34, "12.34"},
    {0.891089, "0.891089"},
    {1234567.5, "1234567.5"},
    {1234567.89, "1234567.89"},
    {1e6, "1000000"},
    {0.00001, "0.00001"},
    {1e-7, "0.0000001"},
    {0.30000000000000004, "0.30000000000000004"},
    {0.3333333333333333, "0.3333333333333333"},
    {0.6666666666666666, "0.6666666666666666"},
    {123456789.123, "123456789.123"},
    {9007199254740992.0, "9007199254740992"},
    {123456789012345678.0, "123456789012345680"},
    {1e21, "1000000000000000000000"},
    {1e23, "99999999999999991611392"},
    {-1e23, "-99999999999999991611392"},
    {std::numeric_limits<double>::quiet_NaN(), "nan"},
    {std::numeric_limits<double>::infinity(), "inf"},
    {-std::numeric_limits<double>::infinity(), "-inf"},
  };
  return t;
}

TEST(DoubleToText, ShortestDigitsNeverAnExponent) {
  for(auto const& c: double_text_table()) {
    EXPECT_EQ(rdf::double_to_text(c.v), c.text);
    EXPECT_EQ(boost::apply_visitor(JoinTextVisitor(), RDFTTYPE(rdf::LDouble(c.v))), c.text);
  }
  // a NaN's sign is dropped: on x86 0.0/0.0 is a negative NaN
  EXPECT_EQ(rdf::double_to_text(-std::numeric_limits<double>::quiet_NaN()), "nan");
}

TEST_F(ExprOpTest, EveryOperatorWritesADoubleTheSameWay) {
  for(auto const& c: double_text_table()) {
    AddVisitor add(this->rete_session.get(), nullptr);
    EXPECT_EQ(boost::apply_visitor(add, RDFTTYPE(rdf::LString("x=")), RDFTTYPE(rdf::LDouble(c.v))),
      RDFTTYPE(rdf::LString(std::string("x=") + c.text)));
    ToTextVisitor to_text(this->rete_session.get(), nullptr);
    EXPECT_EQ(boost::apply_visitor(to_text, RDFTTYPE(rdf::LDouble(c.v))), RDFTTYPE(rdf::LString(c.text)));
  }
  // create_entity names the entity from a non-zero double
  CreateEntityVisitor ce(this->rete_session.get(), nullptr);
  EXPECT_EQ(boost::apply_visitor(ce, RDFTTYPE(rdf::LDouble(1234567.5))), 
    RDFTTYPE(rdf::NamedResource("1234567.5")));
}

// sorted_head on equal values picks the object first in the tie-break order
// (tie_break_less), not the first the graph meets. Equal weights, inserted from a
// different object for each subject, so that some subject meets the later name first.
TEST_F(ExprOpTest, SortedHeadBreaksATieByName) {
  auto * sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto const* jr = rmgr->jets();
  auto list = rmgr->create_resource("list");
  auto weight = rmgr->create_resource("weight");
  for(auto op: {"<", ">"}) {
    auto cfg = rmgr->create_resource(std::string("cfg") + op);
    sess->insert(cfg, jr->jets__entity_property, list);
    sess->insert(cfg, jr->jets__value_property, weight);
    sess->insert(cfg, jr->jets__operator, rmgr->create_literal(std::string(op)));
  }
  int later_first = 0;
  for(int i=0; i<64; i++) {
    for(auto op: {"<", ">"}) {
      auto name = std::string("s") + op + std::to_string(i);
      auto s = rmgr->create_resource(name);
      // the two tied objects, and one that loses either way
      bool is_min = std::string(op) == "<";
      std::vector<std::pair<std::string, int>> objs = {
        {name + "_a", 5}, {name + "_b", 5}, {name + "_c", is_min ? 9 : 1}};
      for(size_t k=0; k<objs.size(); k++) {
        auto const& o = objs[(k + i) % objs.size()];
        auto obj = rmgr->create_resource(o.first);
        sess->insert(s, list, obj);
        sess->insert(obj, weight, rmgr->create_literal(int32_t(o.second)));
      }
      for(auto itor = sess->find(s, list); not itor.is_end(); itor.next()) {
        auto n = rdf::get_name(itor.get_object());
        if(n == name + "_a") break;
        if(n == name + "_b") { later_first++; break; }
      }
      SortedHeadVisitor head(this->rete_session.get(), nullptr);
      auto res = boost::apply_visitor(head, RDFTTYPE(rdf::NamedResource(name)),
        RDFTTYPE(rdf::NamedResource(std::string("cfg") + op)));
      EXPECT_EQ(res, RDFTTYPE(rdf::NamedResource(name + "_a"))) << name;
    }
  }
  EXPECT_GT(later_first, 0) << "no subject met the later name first: the case is not exercised";
}

// A sorted_head config missing jets:operator, jets:entity_property or jets:value_property
// is the visitor's configuration error, a rete_exception. Until 2026-11-13 a config with
// no jets:operator dereferenced null and crashed the process.
TEST_F(ExprOpTest, SortedHeadConfigMissingAProperty) {
  auto * sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto const* jr = rmgr->jets();
  auto list = rmgr->create_resource("mlist");
  auto weight = rmgr->create_resource("mweight");
  auto s = rmgr->create_resource("msubject");
  auto obj = rmgr->create_resource("mobject");
  sess->insert(s, list, obj);
  sess->insert(obj, weight, rmgr->create_literal(int32_t(1)));
  struct Cfg { char const* name; bool entity; bool value; bool op; };
  for(auto c: {Cfg{"mcfg_no_op", true, true, false}, Cfg{"mcfg_no_entity", false, true, true},
               Cfg{"mcfg_no_value", true, false, true}, Cfg{"mcfg_empty", false, false, false}}) {
    auto cfg = rmgr->create_resource(c.name);
    if(c.entity) sess->insert(cfg, jr->jets__entity_property, list);
    if(c.value) sess->insert(cfg, jr->jets__value_property, weight);
    if(c.op) sess->insert(cfg, jr->jets__operator, rmgr->create_literal(std::string("<")));
    SortedHeadVisitor head(this->rete_session.get(), nullptr);
    try {
      boost::apply_visitor(head, RDFTTYPE(rdf::NamedResource("msubject")), RDFTTYPE(rdf::NamedResource(c.name)));
      ADD_FAILURE() << c.name << ": no exception";
    } catch(jets::rete_exception const& e) {
      EXPECT_NE(std::string(e.what()).find("jets:operator"), std::string::npos) << c.name << ": " << e.what();
    }
  }
}

// A sorted_head config whose jets:entity_property or jets:value_property is a literal
// rather than a resource is the same configuration error. Until 2026-11-14 the literal
// was passed to the graph's find, matched no triple, and the head was null, silently.
TEST_F(ExprOpTest, SortedHeadConfigWithALiteralProperty) {
  auto * sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto const* jr = rmgr->jets();
  auto list = rmgr->create_resource("llist");
  auto weight = rmgr->create_resource("lweight");
  auto s = rmgr->create_resource("lsubject");
  auto obj = rmgr->create_resource("lobject");
  sess->insert(s, list, obj);
  sess->insert(obj, weight, rmgr->create_literal(int32_t(1)));
  auto text = [&](char const* v) { return rmgr->create_literal(std::string(v)); };
  struct Cfg { char const* name; rdf::r_index entity; rdf::r_index value; };
  for(auto c: {Cfg{"lcfg_entity_text", text("llist"), weight},
               Cfg{"lcfg_value_text", list, text("lweight")},
               Cfg{"lcfg_value_int", list, rmgr->create_literal(int32_t(7))},
               Cfg{"lcfg_both_text", text("llist"), text("lweight")}}) {
    auto cfg = rmgr->create_resource(c.name);
    sess->insert(cfg, jr->jets__entity_property, c.entity);
    sess->insert(cfg, jr->jets__value_property, c.value);
    sess->insert(cfg, jr->jets__operator, text("<"));
    SortedHeadVisitor head(this->rete_session.get(), nullptr);
    try {
      boost::apply_visitor(head, RDFTTYPE(rdf::NamedResource("lsubject")), RDFTTYPE(rdf::NamedResource(c.name)));
      ADD_FAILURE() << c.name << ": no exception";
    } catch(jets::rete_exception const& e) {
      EXPECT_NE(std::string(e.what()).find("must be resources"), std::string::npos) << c.name << ": " << e.what();
    }
  }
  // the same config with resources gives the head
  auto cfg = rmgr->create_resource("lcfg_resources");
  sess->insert(cfg, jr->jets__entity_property, list);
  sess->insert(cfg, jr->jets__value_property, weight);
  sess->insert(cfg, jr->jets__operator, text("<"));
  SortedHeadVisitor head(this->rete_session.get(), nullptr);
  EXPECT_EQ(boost::apply_visitor(head, RDFTTYPE(rdf::NamedResource("lsubject")), RDFTTYPE(rdf::NamedResource("lcfg_resources"))),
    RDFTTYPE(rdf::NamedResource("lobject")));
}

// A tie is the rules' own == (EqVisitor), not "neither is greater": an int 5 and a double
// 5.0 tie, as do two doubles equal to 15 significant digits, so the name decides; a NaN
// ties with nothing, so the first object met wins.
class SortedHeadTieTest : public ExprOpTest {
 protected:
  // sorted_head "<" over two objects, _a and _b, with these weights, inserted from a
  // different one for each subject; for each subject the result and the first object met
  template<class F>
  void run(rdf::r_index wa, rdf::r_index wb, F && check)
  {
    auto * sess = this->rete_session->rdf_session();
    auto rmgr = sess->rmgr();
    auto const* jr = rmgr->jets();
    auto list = rmgr->create_resource("tlist");
    auto weight = rmgr->create_resource("tweight");
    auto cfg = rmgr->create_resource("tcfg" + std::to_string(batch));
    sess->insert(cfg, jr->jets__entity_property, list);
    sess->insert(cfg, jr->jets__value_property, weight);
    sess->insert(cfg, jr->jets__operator, rmgr->create_literal(std::string("<")));
    for(int i=0; i<64; i++) {
      auto name = "t" + std::to_string(batch) + "_" + std::to_string(i);
      auto s = rmgr->create_resource(name);
      std::vector<std::pair<std::string, rdf::r_index>> objs = {{name + "_a", wa}, {name + "_b", wb}};
      for(size_t k=0; k<objs.size(); k++) {
        auto const& o = objs[(k + i) % objs.size()];
        auto obj = rmgr->create_resource(o.first);
        sess->insert(s, list, obj);
        sess->insert(obj, weight, o.second);
      }
      auto first = rdf::get_name(sess->find(s, list).get_object());
      SortedHeadVisitor head(this->rete_session.get(), nullptr);
      auto res = boost::apply_visitor(head, RDFTTYPE(rdf::NamedResource(name)),
        RDFTTYPE(rdf::NamedResource("tcfg" + std::to_string(batch))));
      check(name, boost::get<rdf::NamedResource>(res).name, first);
    }
    batch++;
  }
  int batch = 0;
};

TEST_F(SortedHeadTieTest, AnIntAndAnEqualDoubleTie) {
  auto rmgr = this->rete_session->rdf_session()->rmgr();
  int b_first = 0;
  run(rmgr->create_literal(5.0), rmgr->create_literal(int32_t(5)),
    [&](std::string const& name, std::string const& res, std::string const& first) {
      if(first == name + "_b") b_first++;
      EXPECT_EQ(res, name + "_a");
    });
  EXPECT_GT(b_first, 0) << "no subject met _b first: the case is not exercised";
}

// An int 5 and a double 5.7 are not equal. EqVisitor said they were until 2026-10 (it
// truncated the double), which would have let the name pick 5.7 as the minimum.
// Equal to 15 significant digits, as == says, though not bit-equal: a tie, as it was on Go
TEST_F(SortedHeadTieTest, DoublesEqualTo15DigitsTie) {
  auto rmgr = this->rete_session->rdf_session()->rmgr();
  int b_first = 0;
  run(rmgr->create_literal(0.3), rmgr->create_literal(0.30000000000000004),
    [&](std::string const& name, std::string const& res, std::string const& first) {
      if(first == name + "_b") b_first++;
      EXPECT_EQ(res, name + "_a");
    });
  EXPECT_GT(b_first, 0) << "no subject met _b first: the case is not exercised";
}

TEST_F(SortedHeadTieTest, AnIntAndADifferentDoubleDoNotTie) {
  auto rmgr = this->rete_session->rdf_session()->rmgr();
  int b_first = 0;
  run(rmgr->create_literal(5.7), rmgr->create_literal(int32_t(5)),
    [&](std::string const& name, std::string const& res, std::string const& first) {
      if(first == name + "_b") b_first++;
      EXPECT_EQ(res, name + "_b");
    });
  EXPECT_GT(b_first, 0) << "no subject met _b first: the case is not exercised";
}

TEST_F(SortedHeadTieTest, ANaNTiesWithNothing) {
  auto rmgr = this->rete_session->rdf_session()->rmgr();
  int b_first = 0, a_first = 0;
  run(rmgr->create_literal(std::numeric_limits<double>::quiet_NaN()), rmgr->create_literal(2.0),
    [&](std::string const& name, std::string const& res, std::string const& first) {
      (first == name + "_b" ? b_first : a_first)++;
      EXPECT_EQ(res, first) << "not a tie: the first object met wins, as before";
    });
  EXPECT_GT(a_first, 0);
  EXPECT_GT(b_first, 0);
}

TEST(TieBreak, ResourcesThenBlankNodesThenLiterals) {
  auto r_a = rdf::mkResource("a"), r_b = rdf::mkResource("b");
  auto b1 = rdf::mkBlankNode(1), b2 = rdf::mkBlankNode(2);
  auto i10 = rdf::mkLiteral(int32_t(10)), i9 = rdf::mkLiteral(int32_t(9));
  auto d10 = rdf::mkLiteral(10.0), s10 = rdf::mkLiteral("10");
  EXPECT_TRUE(tie_break_less(r_a.get(), r_b.get()));
  EXPECT_FALSE(tie_break_less(r_b.get(), r_a.get()));
  EXPECT_TRUE(tie_break_less(r_b.get(), b1.get()));
  EXPECT_TRUE(tie_break_less(b1.get(), b2.get()));
  EXPECT_TRUE(tie_break_less(b2.get(), i9.get()));
  EXPECT_TRUE(tie_break_less(i10.get(), i9.get()));     // by text: "10" < "9"
  EXPECT_TRUE(tie_break_less(i10.get(), d10.get()));    // equal text "10": int32 first
  auto l10 = rdf::mkLiteral(int64_t(10)), u10 = rdf::mkLiteral(uint32_t(10));
  EXPECT_TRUE(tie_break_less(l10.get(), u10.get()));    // signed before unsigned
  EXPECT_FALSE(tie_break_less(u10.get(), l10.get()));
  EXPECT_TRUE(tie_break_less(d10.get(), s10.get()));    // then double, then string
  EXPECT_FALSE(tie_break_less(r_a.get(), r_a.get()));
}

// + - * /: a double operand makes the result a double, on either side. Until 2026-10 an
// integer first truncated the double in + and - (2 + 0.5 was 2).
template<class V>
void expect_double_result(char const* op, double (*f)(double, double))
{
  V v(nullptr, nullptr);
  std::vector<RDFTTYPE> ints = {rdf::LInt32(7), rdf::LUInt32(7), rdf::LInt64(7), rdf::LUInt64(7)};
  for(auto const& n: ints) {
    EXPECT_EQ(boost::apply_visitor(v, n, RDFTTYPE(rdf::LDouble(0.5))), RDFTTYPE(rdf::LDouble(f(7, 0.5))))
      << n << " " << op << " 0.5";
    EXPECT_EQ(boost::apply_visitor(v, RDFTTYPE(rdf::LDouble(0.5)), n), RDFTTYPE(rdf::LDouble(f(0.5, 7))))
      << "0.5 " << op << " " << n;
  }
}

TEST(ArithmeticTypes, ADoubleOperandMakesADouble) {
  expect_double_result<AddVisitor>("+", [](double a, double b) { return a + b; });
  expect_double_result<SubsVisitor>("-", [](double a, double b) { return a - b; });
  expect_double_result<MultVisitor>("*", [](double a, double b) { return a * b; });
  expect_double_result<DivVisitor>("/", [](double a, double b) { return a / b; });
}

// A beta row, so that a visitor is evaluated as in a session's rule. With no row an
// operator's catch-all gives null for operands it does not take; with one, it threw, and
// the session failed. Since 2026-10-24 the catch-alls of + - * /, abs, to_int, to_double,
// lookup and multi_lookup give null either way; other operators' still differ. The rows
// below that name `in_session`, and the tables that take a SessionRow, are about that
// difference.
struct SessionRow {
  NodeVertexPtr vertex = create_node_vertex(nullptr, 0, 0, false, 10, {}, "", {});
  BetaRowPtr row = create_beta_row(vertex.get(), 0);
};

// A visitor's result, or the text "threw: ..." when it throws, so that each row of a table
// that throws fails on its own line rather than ending the test at the first.
template<class V>
RDFTTYPE or_threw(V & op, RDFTTYPE a)
{
  try { return boost::apply_visitor(op, a); }
  catch(std::exception const& e) { return rdf::LString(std::string("threw: ") + e.what()); }
}
template<class V>
RDFTTYPE or_threw(V & op, RDFTTYPE a, RDFTTYPE b)
{
  try { return boost::apply_visitor(op, a, b); }
  catch(std::exception const& e) { return rdf::LString(std::string("threw: ") + e.what()); }
}

// The typing table of + - * / : the specification of the arithmetic operators' result
// types. It was shared with the Go engine, since retired, whose int and uint were
// 64-bit, hence int64 and uint64 here. "uint + negative int" and "int + uint past int"
// gave no result on Go and threw in numeric_cast here, a recorded difference, until
// 2026-10-23: a mixed-integer operation whose right operand does not fit the left
// operand's type is null, and so is text plus a named resource, which
// threw in a session. Each failed the session, and now the rule's consequent sees null.
TEST(ArithmeticTypes, TheSharedTypingTable) {
  AddVisitor add(nullptr, nullptr);
  SubsVisitor sub(nullptr, nullptr);
  MultVisitor mul(nullptr, nullptr);
  DivVisitor div(nullptr, nullptr);
  auto I = [](int64_t v) { return RDFTTYPE(rdf::LInt64(v)); };
  auto UI = [](uint64_t v) { return RDFTTYPE(rdf::LUInt64(v)); };
  auto F = [](double v) { return RDFTTYPE(rdf::LDouble(v)); };
  auto DD = [](int y, int m, int d) { return RDFTTYPE(rdf::LDate(rdf::date(y, m, d))); };
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return boost::apply_visitor(op, a, b); };
  EXPECT_EQ(ap(add, I(5), F(0.5)), F(5.5));
  EXPECT_EQ(ap(add, F(0.5), I(5)), F(5.5));
  EXPECT_EQ(ap(sub, I(5), F(0.5)), F(4.5));
  EXPECT_EQ(ap(sub, F(0.5), I(5)), F(-4.5));
  EXPECT_EQ(ap(mul, I(5), F(0.5)), F(2.5));
  EXPECT_EQ(ap(mul, F(0.5), I(5)), F(2.5));
  EXPECT_EQ(ap(div, I(5), F(2)), F(2.5));
  EXPECT_EQ(ap(div, I(5), I(2)), I(2));
  EXPECT_EQ(ap(add, I(5), I(2)), I(7));
  EXPECT_EQ(ap(add, I(5), UI(3)), I(8));
  EXPECT_EQ(ap(add, UI(5), I(3)), UI(8));
  EXPECT_EQ(ap(add, UI(5), UI(3)), UI(8));
  EXPECT_EQ(ap(sub, UI(5), I(3)), UI(2));
  EXPECT_EQ(ap(mul, UI(5), I(3)), UI(15));
  EXPECT_EQ(ap(div, UI(7), I(2)), UI(3));
  EXPECT_EQ(ap(mul, UI(5), F(0.5)), F(2.5));
  EXPECT_EQ(ap(add, I(5), RDFTTYPE(rdf::LString("x"))).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(add, DD(2025, 1, 1), I(1)), DD(2025, 1, 2));

  // The right operand out of the left operand's range is null, in + - * /
  auto I32 = [](int32_t v) { return RDFTTYPE(rdf::LInt32(v)); };
  auto UI32 = [](uint32_t v) { return RDFTTYPE(rdf::LUInt32(v)); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  int64_t const big = 3000000000;   // past int32, within uint32
  EXPECT_TRUE(null(ap(add, I32(5), I(big))));
  EXPECT_TRUE(null(ap(sub, I32(5), I(big))));
  EXPECT_TRUE(null(ap(mul, I32(5), I(big))));
  EXPECT_TRUE(null(ap(div, I32(5), I(big))));
  EXPECT_TRUE(null(ap(add, UI32(5), I32(-1))));
  EXPECT_TRUE(null(ap(sub, UI32(5), I32(-1))));
  EXPECT_TRUE(null(ap(mul, UI(5), I(-1))));
  EXPECT_TRUE(null(ap(div, UI(5), I(-1))));
  EXPECT_TRUE(null(ap(add, I(5), UI(std::numeric_limits<uint64_t>::max()))));
  EXPECT_TRUE(null(ap(add, I32(5), UI32(std::numeric_limits<uint32_t>::max()))));
  // and an operand that fits is converted as before
  EXPECT_EQ(ap(add, I32(5), I(3)), I32(8));
  EXPECT_EQ(ap(add, UI32(5), I(big)), UI32(static_cast<uint32_t>(5 + big)));
  EXPECT_EQ(ap(sub, I32(5), UI32(7)), I32(-2));

  // Text plus a named resource is null, in a session's rule as with no row
  SessionRow sr;
  AddVisitor add_in_session(nullptr, sr.row.get());
  EXPECT_TRUE(null(ap(add_in_session, RDFTTYPE(rdf::LString("x")), RDFTTYPE(rdf::NamedResource("r")))));
  EXPECT_TRUE(null(ap(add_in_session, RDFTTYPE(rdf::NamedResource("r")), RDFTTYPE(rdf::LString("x")))));
  EXPECT_TRUE(null(ap(add, RDFTTYPE(rdf::LString("x")), RDFTTYPE(rdf::NamedResource("r")))));
  // text plus a number still concatenates
  EXPECT_EQ(ap(add_in_session, RDFTTYPE(rdf::LString("x")), I32(5)), RDFTTYPE(rdf::LString("x5")));

  // Text with a blank node, null with text and a double with text are
  // null in a session's rule, in either order and in each of + - * /; each threw. Text
  // plus null and text plus a double still concatenate, as they did
  SubsVisitor sub_in_session(nullptr, sr.row.get());
  MultVisitor mul_in_session(nullptr, sr.row.get());
  DivVisitor div_in_session(nullptr, sr.row.get());
  RDFTTYPE const text = rdf::LString("x"), bnode = rdf::BlankNode(3), nul = rdf::Null(), dbl = rdf::LDouble(2.5);
  auto mixes_are_null = [&](auto & op, char const* name, bool concatenates) {
    EXPECT_TRUE(null(ap(op, text, bnode))) << "text " << name << " blank node";
    EXPECT_TRUE(null(ap(op, bnode, text))) << "blank node " << name << " text";
    EXPECT_TRUE(null(ap(op, nul, text))) << "null " << name << " text";
    EXPECT_TRUE(null(ap(op, dbl, text))) << "double " << name << " text";
    if(not concatenates) {
      EXPECT_TRUE(null(ap(op, text, nul))) << "text " << name << " null";
      EXPECT_TRUE(null(ap(op, text, dbl))) << "text " << name << " double";
    }
  };
  mixes_are_null(add_in_session, "+", true);
  mixes_are_null(sub_in_session, "-", false);
  mixes_are_null(mul_in_session, "*", false);
  mixes_are_null(div_in_session, "/", false);
  EXPECT_EQ(ap(add_in_session, text, nul), RDFTTYPE(rdf::LString("xnull")));
  EXPECT_EQ(ap(add_in_session, text, dbl), RDFTTYPE(rdf::LString("x2.5")));
}

// to_int of a number out of int32's range is null; numeric_cast threw,
// in a session's rule as with no row. A number in range is truncated toward zero, as it was
TEST(ArithmeticTypes, ToIntOutOfRangeIsNull) {
  SessionRow sr;
  ToIntVisitor to_int(nullptr, sr.row.get());
  auto ti = [&](RDFTTYPE v) { return boost::apply_visitor(to_int, v); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  double const inf = std::numeric_limits<double>::infinity();
  EXPECT_TRUE(null(ti(rdf::LUInt32(std::numeric_limits<uint32_t>::max()))));
  EXPECT_TRUE(null(ti(rdf::LInt64(3000000000))));
  EXPECT_TRUE(null(ti(rdf::LInt64(-3000000000))));
  EXPECT_TRUE(null(ti(rdf::LUInt64(std::numeric_limits<uint64_t>::max()))));
  EXPECT_TRUE(null(ti(rdf::LDouble(1e300))));
  EXPECT_TRUE(null(ti(rdf::LDouble(-1e300))));
  EXPECT_TRUE(null(ti(rdf::LDouble(inf))));
  EXPECT_EQ(ti(rdf::LInt64(-7)), RDFTTYPE(rdf::LInt32(-7)));
  EXPECT_EQ(ti(rdf::LUInt32(5)), RDFTTYPE(rdf::LInt32(5)));
  EXPECT_EQ(ti(rdf::LDouble(2.9)), RDFTTYPE(rdf::LInt32(2)));
  EXPECT_EQ(ti(rdf::LDouble(-2.9)), RDFTTYPE(rdf::LInt32(-2)));
  EXPECT_EQ(ti(rdf::LString(" 42 ")), RDFTTYPE(rdf::LInt32(42)));
}

// Every type mismatch of + - * / is null, in a session's rule as with no row: a
// number with text, a named resource, a blank node or null, either way round, and two
// operands neither of which the operator takes. Each threw in a session's rule, and the
// session failed. Text first in + is concatenation, by design, and is not a
// mismatch: "x" + 5 is "x5", while 5 + "x" is null.
TEST(ArithmeticTypes, EveryTypeMismatchIsNull) {
  SessionRow sr;
  AddVisitor add(nullptr, sr.row.get());
  SubsVisitor sub(nullptr, sr.row.get());
  MultVisitor mul(nullptr, sr.row.get());
  DivVisitor div(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return or_threw(op, a, b); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  std::vector<RDFTTYPE> const numbers = {rdf::LInt32(5), rdf::LUInt32(5), rdf::LInt64(5), rdf::LUInt64(5), rdf::LDouble(2.5)};
  std::vector<RDFTTYPE> const others = {rdf::LString("x"), rdf::LString(""), rdf::NamedResource("r"), rdf::BlankNode(3), rdf::Null()};
  // two operands neither of which is a number the operator takes
  std::vector<std::pair<RDFTTYPE, RDFTTYPE>> const pairs = {
    {rdf::NamedResource("r"), rdf::NamedResource("s")},
    {rdf::BlankNode(3), rdf::BlankNode(4)},
    {rdf::Null(), rdf::Null()},
    {rdf::NamedResource("r"), rdf::Null()},
    {rdf::Null(), rdf::BlankNode(3)},
    {rdf::LDate(rdf::date(2025, 1, 1)), rdf::LString("x")},
    {rdf::LDate(rdf::date(2025, 1, 1)), rdf::NamedResource("r")},
    {rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00")), rdf::BlankNode(3)},
    {rdf::LDate(rdf::date(2025, 1, 1)), rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00"))},
  };
  auto mismatches_are_null = [&](auto & op, char const* name, bool text_first_concatenates) {
    for(auto const& n: numbers) {
      for(auto const& x: others) {
        EXPECT_TRUE(null(ap(op, n, x))) << n << " " << name << " " << x;
        bool const concatenates = text_first_concatenates and x.which() == rdf::rdf_literal_string_t;
        if(not concatenates) EXPECT_TRUE(null(ap(op, x, n))) << x << " " << name << " " << n;
      }
    }
    for(auto const& [l, r]: pairs) {
      EXPECT_TRUE(null(ap(op, l, r))) << l << " " << name << " " << r;
      if(not (text_first_concatenates and r.which() == rdf::rdf_literal_string_t)) {
        EXPECT_TRUE(null(ap(op, r, l))) << r << " " << name << " " << l;
      }
    }
  };
  mismatches_are_null(add, "+", true);
  mismatches_are_null(sub, "-", false);
  mismatches_are_null(mul, "*", false);
  mismatches_are_null(div, "/", false);
  // text first in + concatenates, as it did
  EXPECT_EQ(ap(add, RDFTTYPE(rdf::LString("x")), RDFTTYPE(rdf::LInt32(5))), RDFTTYPE(rdf::LString("x5")));
  EXPECT_EQ(ap(add, RDFTTYPE(rdf::LString("x")), RDFTTYPE(rdf::LDouble(2.5))), RDFTTYPE(rdf::LString("x2.5")));
  EXPECT_EQ(ap(add, RDFTTYPE(rdf::LString("x")), RDFTTYPE(rdf::LDate(rdf::date(2025, 1, 1)))), RDFTTYPE(rdf::LString("x2025-01-01")));
  // and the operations defined on dates are unchanged
  EXPECT_EQ(ap(sub, RDFTTYPE(rdf::LDate(rdf::date(2025, 1, 3))), RDFTTYPE(rdf::LDate(rdf::date(2025, 1, 1)))), RDFTTYPE(rdf::LInt32(2)));

  // abs of anything but a number is null
  AbsVisitor abs(nullptr, sr.row.get());
  for(auto const& x: others) {
    EXPECT_TRUE(null(or_threw(abs, x))) << "abs " << x;
  }
  EXPECT_TRUE(null(or_threw(abs, RDFTTYPE(rdf::LDate(rdf::date(2025, 1, 1))))));
  EXPECT_EQ(or_threw(abs, RDFTTYPE(rdf::LInt32(-5))), RDFTTYPE(rdf::LInt32(5)));
}

// to_int and to_double of what they cannot read are null, in a session's rule as
// with no row: text that does not read as their type, empty or blank text, null, a named
// resource, a blank node or a date; and to_int of a NaN, which converted to
// int32 by undefined behaviour, numeric_cast not checking it. Each threw in a
// session's rule except the NaN, which gave whatever the conversion gave.
TEST(ArithmeticTypes, ToIntAndToDoubleOfWhatTheyCannotReadIsNull) {
  SessionRow sr;
  ToIntVisitor to_int(nullptr, sr.row.get());
  ToDoubleVisitor to_double(nullptr, sr.row.get());
  auto ti = [&](RDFTTYPE v) { return or_threw(to_int, v); };
  auto td = [&](RDFTTYPE v) { return or_threw(to_double, v); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  std::vector<RDFTTYPE> const unreadable = {
    rdf::LString(""), rdf::LString("  "), rdf::LString("x"), rdf::LString("12abc"),
    rdf::Null(), rdf::NamedResource("r"), rdf::BlankNode(3), rdf::LDate(rdf::date(2025, 1, 1)),
    rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00")),
  };
  for(auto const& v: unreadable) {
    EXPECT_TRUE(null(ti(v))) << "to_int " << v;
    EXPECT_TRUE(null(td(v))) << "to_double " << v;
  }
  // text that reads as a number but not as an int32
  EXPECT_TRUE(null(ti(rdf::LString("2.5"))));
  EXPECT_TRUE(null(ti(rdf::LString("1e3"))));
  EXPECT_TRUE(null(ti(rdf::LString("99999999999"))));
  EXPECT_TRUE(null(ti(rdf::LDouble(std::numeric_limits<double>::quiet_NaN()))));
  // what they read is as it was
  EXPECT_EQ(ti(rdf::LString(" 42 ")), RDFTTYPE(rdf::LInt32(42)));
  EXPECT_EQ(ti(rdf::LString("-7")), RDFTTYPE(rdf::LInt32(-7)));
  EXPECT_EQ(td(rdf::LString(" 2.5 ")), RDFTTYPE(rdf::LDouble(2.5)));
  EXPECT_EQ(td(rdf::LString("1e3")), RDFTTYPE(rdf::LDouble(1000)));
  EXPECT_EQ(td(rdf::LInt32(3)), RDFTTYPE(rdf::LDouble(3)));
}

TEST(ArithmeticTypes, IntegersKeepTheLeftOperandsType) {
  AddVisitor add(nullptr, nullptr);
  EXPECT_EQ(boost::apply_visitor(add, RDFTTYPE(rdf::LInt32(2)), RDFTTYPE(rdf::LInt64(3))), RDFTTYPE(rdf::LInt32(5)));
  EXPECT_EQ(boost::apply_visitor(add, RDFTTYPE(rdf::LInt64(2)), RDFTTYPE(rdf::LInt32(3))), RDFTTYPE(rdf::LInt64(5)));
  DivVisitor div(nullptr, nullptr);
  EXPECT_EQ(boost::apply_visitor(div, RDFTTYPE(rdf::LInt32(7)), RDFTTYPE(rdf::LInt32(2))), RDFTTYPE(rdf::LInt32(3)));
}

// == != < <= > >= over numbers. Integers with integers by value (std::cmp_*); any
// double operand compares as two doubles, by rdf::is_eq, is_lt, ... (15 significant
// digits); a NaN or an infinity is never equal or ordered. The table is the comparisons'
// specification; it was shared with the Go engine, the same rows in both, until its retirement.
struct ComparisonCase { RDFTTYPE lhs, rhs; char const* expected; };   // == != < <= > >=

TEST(Comparisons, TheSharedTable) {
  double const nan = std::numeric_limits<double>::quiet_NaN();
  double const inf = std::numeric_limits<double>::infinity();
  std::vector<ComparisonCase> const cases = {
    {rdf::LInt32(5), rdf::LDouble(5), "TFFTFT"},
    {rdf::LInt32(5), rdf::LDouble(5.5), "FTTTFF"},
    {rdf::LDouble(5.5), rdf::LInt32(5), "FTFFTT"},
    {rdf::LInt32(5), rdf::LUInt32(5), "TFFTFT"},
    {rdf::LInt32(-1), rdf::LUInt32(1), "FTTTFF"},
    {rdf::LUInt64(std::numeric_limits<uint64_t>::max()), rdf::LInt64(std::numeric_limits<int64_t>::max()), "FTFFTT"},
    {rdf::LInt32(3), rdf::LInt32(7), "FTTTFF"},
    {rdf::LDouble(0.30000000000000004), rdf::LDouble(0.3), "TFFTFT"},
    {rdf::LDouble(1), rdf::LDouble(1.000000000000001), "TFFTFT"},
    {rdf::LDouble(1), rdf::LDouble(1.000000000001), "FTTTFF"},
    {rdf::LDouble(nan), rdf::LDouble(nan), "FTFFFF"},
    {rdf::LDouble(nan), rdf::LInt32(5), "FTFFFF"},
    {rdf::LDouble(inf), rdf::LDouble(inf), "FTFFFF"},
    {rdf::LDouble(inf), rdf::LInt32(5), "FTFFFF"},
    {rdf::LInt32(5), rdf::LString("5"), "FTFFFF"},
    // a double too large for the integer's type compares, where it threw
    {rdf::LInt32(5), rdf::LDouble(1e12), "FTTTFF"},
    {rdf::LUInt64(5), rdf::LDouble(5), "TFFTFT"},
    // a tiny double is compared unrounded: rounding it to 15 digits overflowed to NaN,
    // which compared equal to anything
    {rdf::LDouble(1e-300), rdf::LInt32(5), "FTTTFF"},
    {rdf::LDouble(5e-324), rdf::LDouble(1e300), "FTTTFF"},
    {rdf::LDouble(1e-300), rdf::LInt32(-7), "FTFFTT"},
  };
  auto t = [](RDFTTYPE r) { return rdf::to_bool(r) ? 'T' : 'F'; };
  for(auto const& c: cases) {
    std::string got;
    got += t(boost::apply_visitor(EqVisitor(nullptr, nullptr), c.lhs, c.rhs));
    got += t(boost::apply_visitor(NeVisitor(nullptr, nullptr), c.lhs, c.rhs));
    got += t(boost::apply_visitor(LtVisitor(nullptr, nullptr), c.lhs, c.rhs));
    got += t(boost::apply_visitor(LeVisitor(nullptr, nullptr), c.lhs, c.rhs));
    got += t(boost::apply_visitor(GtVisitor(nullptr, nullptr), c.lhs, c.rhs));
    got += t(boost::apply_visitor(GeVisitor(nullptr, nullptr), c.lhs, c.rhs));
    EXPECT_EQ(got, c.expected) << c.lhs << " vs " << c.rhs;
  }
}

// Division by zero. An integer divided by an integer zero is null; it raised
// SIGFPE until 2026-10, which killed the process. A division that involves a double
// follows IEEE: +inf, -inf, and NaN for 0/0. The table is division's specification: seven
// rows shared with the Go engine until its retirement, then two mixed integer
// types and one nonzero division.
TEST(ArithmeticTypes, DivisionByZero) {
  DivVisitor div(nullptr, nullptr);
  auto q = [&](RDFTTYPE a, RDFTTYPE b) { return boost::apply_visitor(div, a, b); };
  EXPECT_EQ(q(rdf::LInt32(5), rdf::LInt32(0)).which(), rdf::rdf_null_t);
  EXPECT_EQ(q(rdf::LUInt32(5), rdf::LUInt32(0)).which(), rdf::rdf_null_t);
  EXPECT_EQ(q(rdf::LInt32(0), rdf::LInt32(0)).which(), rdf::rdf_null_t);
  double const inf = std::numeric_limits<double>::infinity();
  EXPECT_EQ(q(rdf::LDouble(5.0), rdf::LDouble(0.0)), RDFTTYPE(rdf::LDouble(inf)));
  EXPECT_EQ(q(rdf::LDouble(-5.0), rdf::LDouble(0.0)), RDFTTYPE(rdf::LDouble(-inf)));
  EXPECT_TRUE(std::isnan(boost::get<rdf::LDouble>(q(rdf::LDouble(0.0), rdf::LDouble(0.0))).data));
  EXPECT_EQ(q(rdf::LInt32(5), rdf::LDouble(0.0)), RDFTTYPE(rdf::LDouble(inf)));
  EXPECT_EQ(q(rdf::LInt64(7), rdf::LUInt32(0)).which(), rdf::rdf_null_t);
  EXPECT_EQ(q(rdf::LUInt64(7), rdf::LInt32(0)).which(), rdf::rdf_null_t);
  // and an integer divided by a nonzero integer is still integer division
  EXPECT_EQ(q(rdf::LInt32(7), rdf::LInt32(2)), RDFTTYPE(rdf::LInt32(3)));

  // The minimum signed integer divided by -1 is null, as by zero. Its
  // quotient does not fit the type, and it raised SIGFPE, which killed the process, for
  // int32 and int64 and through the mixed integer types
  auto const i32min = std::numeric_limits<int32_t>::min();
  auto const i64min = std::numeric_limits<int64_t>::min();
  EXPECT_EQ(q(rdf::LInt32(i32min), rdf::LInt32(-1)).which(), rdf::rdf_null_t);
  EXPECT_EQ(q(rdf::LInt64(i64min), rdf::LInt64(-1)).which(), rdf::rdf_null_t);
  EXPECT_EQ(q(rdf::LInt32(i32min), rdf::LInt64(-1)).which(), rdf::rdf_null_t);
  EXPECT_EQ(q(rdf::LInt64(i64min), rdf::LInt32(-1)).which(), rdf::rdf_null_t);
  // and the neighbours divide
  EXPECT_EQ(q(rdf::LInt32(i32min), rdf::LInt32(1)), RDFTTYPE(rdf::LInt32(i32min)));
  EXPECT_EQ(q(rdf::LInt32(i32min + 1), rdf::LInt32(-1)), RDFTTYPE(rdf::LInt32(-(i32min + 1))));
  EXPECT_EQ(q(rdf::LInt32(-7), rdf::LInt32(-1)), RDFTTYPE(rdf::LInt32(7)));
  EXPECT_EQ(q(rdf::LInt64(i64min), rdf::LInt64(2)), RDFTTYPE(rdf::LInt64(i64min / 2)));
}

// A null lookup key is null, and the session goes on; in a session's rule
// it threw. The table is not read: a null key looks nothing up.
// and so is a blank-node key, which threw likewise
TEST(Lookups, ANullKeyIsNull) {
  SessionRow sr;
  LookupVisitor lookup(nullptr, sr.row.get());
  MultiLookupVisitor multi_lookup(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return boost::apply_visitor(op, a, b); };
  RDFTTYPE const null_key = rdf::Null();
  EXPECT_EQ(ap(lookup, RDFTTYPE(rdf::NamedResource("acme:ProcedureLookup")), null_key).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(lookup, RDFTTYPE(rdf::LString("acme:ProcedureLookup")), null_key).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(multi_lookup, RDFTTYPE(rdf::NamedResource("acme:ProcedureLookup")), null_key).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(multi_lookup, RDFTTYPE(rdf::LString("acme:ProcedureLookup")), null_key).which(), rdf::rdf_null_t);
  RDFTTYPE const bnode_key = rdf::BlankNode(3);
  EXPECT_EQ(ap(lookup, RDFTTYPE(rdf::NamedResource("acme:ProcedureLookup")), bnode_key).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(lookup, RDFTTYPE(rdf::LString("acme:ProcedureLookup")), bnode_key).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(multi_lookup, RDFTTYPE(rdf::NamedResource("acme:ProcedureLookup")), bnode_key).which(), rdf::rdf_null_t);
  EXPECT_EQ(ap(multi_lookup, RDFTTYPE(rdf::LString("acme:ProcedureLookup")), bnode_key).which(), rdf::rdf_null_t);
}

// Lookup and multi_lookup with a key or a table of a type they do not take are null,
// in a session's rule as with no row, and look nothing up: a double, a date or a datetime
// key, and a table named by anything but a resource or text. Each threw in a session's
// rule. The rows need no lookup helper, since nothing is looked up.
TEST(Lookups, AKeyOrTableOfAnotherTypeIsNull) {
  SessionRow sr;
  LookupVisitor lookup(nullptr, sr.row.get());
  MultiLookupVisitor multi_lookup(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return or_threw(op, a, b); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  std::vector<RDFTTYPE> const tables = {rdf::NamedResource("acme:ProcedureLookup"), rdf::LString("acme:ProcedureLookup")};
  std::vector<RDFTTYPE> const keys = {
    rdf::LDouble(2.5), rdf::LDate(rdf::date(2025, 1, 1)), rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00")),
  };
  for(auto const& t: tables) {
    for(auto const& k: keys) {
      EXPECT_TRUE(null(ap(lookup, t, k))) << "lookup " << t << " " << k;
      EXPECT_TRUE(null(ap(multi_lookup, t, k))) << "multi_lookup " << t << " " << k;
    }
  }
  std::vector<RDFTTYPE> const not_tables = {
    rdf::LInt32(5), rdf::LDouble(2.5), rdf::Null(), rdf::BlankNode(3), rdf::LDate(rdf::date(2025, 1, 1)),
  };
  for(auto const& t: not_tables) {
    EXPECT_TRUE(null(ap(lookup, t, RDFTTYPE(rdf::LString("k"))))) << "lookup " << t;
    EXPECT_TRUE(null(ap(multi_lookup, t, RDFTTYPE(rdf::LInt32(7))))) << "multi_lookup " << t;
  }
}

// char_at at the edges, evaluated as in a session's rule. The index counts characters
// (code points), as substring_of's positions and length_of do, and a byte that does not
// start a valid UTF-8 sequence is one character. An index outside the text, past the end
// or negative, is null,
// as it always was (substring_of gives "" there; char_at keeps null because a rule can
// tell the two apart). An index that is not an int, or a lhs that is not text, throws.
TEST(CharAt, TheEdges) {
  SessionRow sr;
  CharAtVisitor op(nullptr, sr.row.get());
  auto T = [](std::string v) { return RDFTTYPE(rdf::LString(std::move(v))); };
  auto I = [](std::int32_t v) { return RDFTTYPE(rdf::LInt32(v)); };
  auto const null = RDFTTYPE(rdf::Null());
  struct Row { std::string text; std::int32_t index; RDFTTYPE want; };
  std::vector<Row> const rows = {
    // within the text
    {"abc", 0, T("a")},
    {"abc", 2, T("c")},
    {" ", 0, T(" ")},
    // at or past the end
    {"abc", 3, null},
    {"abc", 10, null},
    {"", 0, null},
    {"abc", std::numeric_limits<std::int32_t>::max(), null},
    // negative
    {"abc", -1, null},
    {"", -1, null},
    {"abc", std::numeric_limits<std::int32_t>::min(), null},
    // the index counts characters (code points): "é" is the two bytes C3 A9 in UTF-8,
    // "€" the three E2 82 AC, "😀" the four F0 9F 98 80
    {"\xc3\xa9t\xc3\xa9", 0, T("\xc3\xa9")},
    {"\xc3\xa9t\xc3\xa9", 1, T("t")},
    {"\xc3\xa9t\xc3\xa9", 2, T("\xc3\xa9")},
    {"\xc3\xa9t\xc3\xa9", 3, null},
    {"\xc3\xa9t\xc3\xa9", 4, null},
    {"\xe2\x82\xac" "5", 0, T("\xe2\x82\xac")},
    {"\xe2\x82\xac" "5", 1, T("5")},
    {"\xf0\x9f\x98\x80", 0, T("\xf0\x9f\x98\x80")},
    {"\xf0\x9f\x98\x80", 1, null},
    // no normalisation: "e" and a combining acute (CC 81) are two characters
    {"e\xcc\x81", 1, T("\xcc\x81")},
    // a byte that does not start a valid sequence is one character, kept as it is
    {"a\xff" "b", 1, T("\xff")},
    {"a\xff" "b", 2, T("b")},
    {"\xa9", 0, T("\xa9")},
    {"a\xf0\x9f\x98", 1, T("\xf0")},                  // a truncated 4-byte sequence
    {"a\xf0\x9f\x98", 3, T("\x98")},
    {"a\xf0\x9f\x98", 4, null},
  };
  for(auto const& r: rows) {
    EXPECT_EQ(or_threw(op, T(r.text), I(r.index)), r.want) << "index " << r.index << ", text \"" << r.text << "\"";
  }
  // an index that is not an int, or a lhs that is not text, is the catch-all: it throws in
  // a session's rule, and is null with no row
  CharAtVisitor no_row(nullptr, nullptr);
  std::vector<std::pair<RDFTTYPE, RDFTTYPE>> const not_taken = {
    {T("abc"), RDFTTYPE(rdf::LInt64(1))}, {T("abc"), RDFTTYPE(rdf::LUInt32(1))},
    {T("abc"), RDFTTYPE(rdf::LDouble(1.0))}, {T("abc"), T("1")}, {I(123), I(1)},
  };
  // except a null operand, which is null in a session's rule too, null in, null out; it
  // threw until 2026-12-11
  for(auto const& [a, b]: std::vector<std::pair<RDFTTYPE, RDFTTYPE>>{{T("abc"), null}, {null, I(0)}}) {
    EXPECT_EQ(or_threw(op, a, b), null) << a << " char_at " << b;
    EXPECT_EQ(boost::apply_visitor(no_row, a, b), null) << a << " char_at " << b;
  }
  for(auto const& [a, b]: not_taken) {
    auto res = or_threw(op, a, b);
    EXPECT_TRUE(res.which() == rdf::rdf_literal_string_t and
                boost::get<rdf::LString>(res).data.rfind("threw: ", 0) == 0) << a << " char_at " << b << ": " << res;
    EXPECT_EQ(boost::apply_visitor(no_row, a, b), null) << a << " char_at " << b;
  }
}

// length_of counts characters as TextUnits does, so that it agrees with substring_of and
// char_at: a code point of any length in UTF-8 is one, a byte that does not start a valid
// sequence is one, and there is no normalisation. Until 2026-11-14 it counted bytes.
TEST(LengthOf, CountsCharacters) {
  SessionRow sr;
  LengthOfVisitor op(nullptr, sr.row.get());
  std::vector<std::pair<std::string, std::int32_t>> const rows = {
    {"", 0},
    {"abc", 3},
    {"\xc3\xa9t\xc3\xa9", 3},                // "été", 5 bytes
    {"5\xe2\x82\xac", 2},                    // "5€", 4 bytes
    {"\xf0\x9f\x98\x80!", 2},                // "😀!", 5 bytes
    {"e\xcc\x81", 2},                        // "e" and a combining acute: no normalisation
    {"a\xff" "b", 3},                        // an invalid byte
    {"\x80\x80", 2},                         // stray continuation bytes
    {"a\xe2\x82", 3},                        // a truncated sequence: each byte
    {"\xed\xa0\x80", 3},                     // a surrogate: each byte
  };
  for(auto const& [text, want]: rows) {
    EXPECT_EQ(or_threw(op, RDFTTYPE(rdf::LString(text))), RDFTTYPE(rdf::LInt32(want))) << "\"" << text << "\"";
  }
}

// The three operators together, in the shape of a rule that drops a one-letter suffix
// from a name: (?e name ?v).(?e nameLength ?n) with ?n = (length_of ?v), and the filter
// [((?v char_at (?n - 2)) == " ")]. On a name whose last letter is not ASCII, counting
// bytes put ?n - 2 inside that letter and the suffix was missed; counting characters
// finds the space. And a cut of the first ?n - 2 characters keeps the name whole.
TEST(TextUnits, ANameSuffixAfterANonAsciiLetter) {
  SessionRow sr;
  LengthOfVisitor length_of(nullptr, sr.row.get());
  SubsVisitor minus(nullptr, sr.row.get());
  CharAtVisitor char_at(nullptr, sr.row.get());
  EqVisitor eq(nullptr, sr.row.get());
  auto suffix_space = [&](std::string const& name) {
    auto n = or_threw(length_of, RDFTTYPE(rdf::LString(name)));
    auto at = or_threw(minus, n, RDFTTYPE(rdf::LInt32(2)));
    auto c = or_threw(char_at, RDFTTYPE(rdf::LString(name)), at);
    return rdf::to_bool(or_threw(eq, c, RDFTTYPE(rdf::LString(" "))));
  };
  EXPECT_TRUE(suffix_space("Ana B"));
  EXPECT_TRUE(suffix_space("Ana \xc3\x89"));             // "Ana É"
  EXPECT_TRUE(suffix_space("Jos\xc3\xa9 \xc3\x89"));       // "José É"
  EXPECT_TRUE(suffix_space("Zo\xc3\xab \xc5\x81"));        // "Zoë Ł"
  EXPECT_FALSE(suffix_space("Jos\xc3\xa9"));              // "José": no suffix
  EXPECT_FALSE(suffix_space("A"));                        // index -1: null, not " "
}

// Signed integer overflow in + - * is null, in a session's rule as with no row: it was
// undefined behaviour, and INT32_MAX + 1 gave INT32_MIN on x86-64. Through a mixed type
// too, the right operand converted to the left's. Unsigned integers are null when they
// leave their range too since 2026-11-27 (UnsignedOverflowIsNull). The neighbours of each
// limit compute.
TEST(ArithmeticTypes, SignedOverflowIsNull) {
  SessionRow sr;
  AddVisitor add(nullptr, sr.row.get());
  SubsVisitor sub(nullptr, sr.row.get());
  MultVisitor mul(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return or_threw(op, a, b); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto const i32max = std::numeric_limits<int32_t>::max();
  auto const i32min = std::numeric_limits<int32_t>::min();
  auto const i64max = std::numeric_limits<int64_t>::max();
  auto const i64min = std::numeric_limits<int64_t>::min();
  EXPECT_TRUE(null(ap(add, rdf::LInt32(i32max), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LInt32(i32min), rdf::LInt32(-1))));
  EXPECT_TRUE(null(ap(add, rdf::LInt32(i32max), rdf::LInt64(1))));
  EXPECT_TRUE(null(ap(add, rdf::LInt32(i32max), rdf::LUInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LInt64(i64max), rdf::LInt64(1))));
  EXPECT_TRUE(null(ap(add, rdf::LInt64(i64max), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LInt64(i64max), rdf::LUInt64(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LInt32(i32min), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LInt32(0), rdf::LInt32(i32min))));
  EXPECT_TRUE(null(ap(sub, rdf::LInt64(i64min), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LInt64(0), rdf::LInt64(i64min))));
  EXPECT_TRUE(null(ap(mul, rdf::LInt32(65536), rdf::LInt32(65536))));
  EXPECT_TRUE(null(ap(mul, rdf::LInt32(i32min), rdf::LInt32(-1))));
  EXPECT_TRUE(null(ap(mul, rdf::LInt64(i64min), rdf::LInt64(-1))));
  EXPECT_TRUE(null(ap(mul, rdf::LInt64(int64_t(1) << 32), rdf::LUInt32(uint32_t(1) << 31))));
  // the neighbours compute
  EXPECT_EQ(ap(add, rdf::LInt32(i32max - 1), rdf::LInt32(1)), RDFTTYPE(rdf::LInt32(i32max)));
  EXPECT_EQ(ap(add, rdf::LInt32(i32max), rdf::LInt32(-1)), RDFTTYPE(rdf::LInt32(i32max - 1)));
  EXPECT_EQ(ap(sub, rdf::LInt32(i32min + 1), rdf::LInt32(1)), RDFTTYPE(rdf::LInt32(i32min)));
  EXPECT_EQ(ap(sub, rdf::LInt64(-1), rdf::LInt64(i64min)), RDFTTYPE(rdf::LInt64(i64max)));
  EXPECT_EQ(ap(mul, rdf::LInt32(46340), rdf::LInt32(46340)), RDFTTYPE(rdf::LInt32(2147395600)));
  EXPECT_EQ(ap(mul, rdf::LInt32(i32min), rdf::LInt32(1)), RDFTTYPE(rdf::LInt32(i32min)));
  EXPECT_EQ(ap(mul, rdf::LInt64(-3), rdf::LInt32(7)), RDFTTYPE(rdf::LInt64(-21)));
  // a right operand out of the left operand's range is null, as it was
  EXPECT_TRUE(null(ap(add, rdf::LInt32(1), rdf::LInt64(int64_t(1) << 40))));
  // unsigned integers no longer wrap: see UnsignedOverflowIsNull
  EXPECT_TRUE(null(ap(sub, rdf::LUInt32(5), rdf::LUInt32(7))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt64(std::numeric_limits<uint64_t>::max()), rdf::LUInt64(1))));
}

// Unsigned integer + - * is null when the result leaves the left operand's type, as
// signed overflow is: uint32 5 - 7 wrapped to 4294967294, and uint64 max + 1 to 0, until
// 2026-11-27. Through a mixed type too, the right operand converted to the left's. The
// neighbours of each limit compute.
TEST(ArithmeticTypes, UnsignedOverflowIsNull) {
  SessionRow sr;
  AddVisitor add(nullptr, sr.row.get());
  SubsVisitor sub(nullptr, sr.row.get());
  MultVisitor mul(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return or_threw(op, a, b); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto const u32max = std::numeric_limits<uint32_t>::max();
  auto const u64max = std::numeric_limits<uint64_t>::max();
  EXPECT_TRUE(null(ap(add, rdf::LUInt32(u32max), rdf::LUInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt32(u32max), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt32(u32max), rdf::LInt64(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt32(u32max), rdf::LUInt64(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt64(u64max), rdf::LUInt64(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt64(u64max), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt64(u64max), rdf::LUInt32(1))));
  EXPECT_TRUE(null(ap(add, rdf::LUInt64(u64max), rdf::LInt64(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt32(5), rdf::LUInt32(7))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt32(0), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt32(0), rdf::LInt64(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt32(0), rdf::LUInt64(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt64(0), rdf::LUInt64(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt64(0), rdf::LInt32(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt64(0), rdf::LUInt32(1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt64(0), rdf::LInt64(1))));
  EXPECT_TRUE(null(ap(mul, rdf::LUInt32(65536), rdf::LUInt32(65536))));
  EXPECT_TRUE(null(ap(mul, rdf::LUInt32(65536), rdf::LInt32(65536))));
  EXPECT_TRUE(null(ap(mul, rdf::LUInt64(uint64_t(1) << 32), rdf::LUInt64(uint64_t(1) << 32))));
  EXPECT_TRUE(null(ap(mul, rdf::LUInt64(uint64_t(1) << 33), rdf::LUInt32(uint32_t(1) << 31))));
  // the neighbours compute
  EXPECT_EQ(ap(add, rdf::LUInt32(u32max - 1), rdf::LUInt32(1)), RDFTTYPE(rdf::LUInt32(u32max)));
  EXPECT_EQ(ap(add, rdf::LUInt64(u64max - 1), rdf::LInt32(1)), RDFTTYPE(rdf::LUInt64(u64max)));
  EXPECT_EQ(ap(sub, rdf::LUInt32(7), rdf::LUInt32(7)), RDFTTYPE(rdf::LUInt32(0)));
  EXPECT_EQ(ap(sub, rdf::LUInt64(1), rdf::LInt64(1)), RDFTTYPE(rdf::LUInt64(0)));
  EXPECT_EQ(ap(mul, rdf::LUInt32(65535), rdf::LUInt32(65537)), RDFTTYPE(rdf::LUInt32(u32max)));
  EXPECT_EQ(ap(mul, rdf::LUInt64(uint64_t(1) << 32), rdf::LUInt32(uint32_t(1) << 31)), RDFTTYPE(rdf::LUInt64(uint64_t(1) << 63)));
  EXPECT_EQ(ap(mul, rdf::LUInt32(0), rdf::LUInt32(u32max)), RDFTTYPE(rdf::LUInt32(0)));
  // a right operand out of the left operand's range is null, as it was
  EXPECT_TRUE(null(ap(add, rdf::LUInt32(5), rdf::LInt32(-1))));
  EXPECT_TRUE(null(ap(sub, rdf::LUInt32(5), rdf::LInt32(-1))));
}

// abs of the minimum int32 or int64 is null: its absolute value does not fit, and abs()
// of it was undefined behaviour, which gave the minimum back. The neighbours compute.
TEST(ArithmeticTypes, AbsOfTheMinimumIntegerIsNull) {
  SessionRow sr;
  AbsVisitor abs(nullptr, sr.row.get());
  auto a = [&](RDFTTYPE v) { return or_threw(abs, v); };
  auto const i32min = std::numeric_limits<int32_t>::min();
  auto const i64min = std::numeric_limits<int64_t>::min();
  EXPECT_EQ(a(rdf::LInt32(i32min)).which(), rdf::rdf_null_t);
  EXPECT_EQ(a(rdf::LInt64(i64min)).which(), rdf::rdf_null_t);
  EXPECT_EQ(a(rdf::LInt32(i32min + 1)), RDFTTYPE(rdf::LInt32(std::numeric_limits<int32_t>::max())));
  EXPECT_EQ(a(rdf::LInt64(i64min + 1)), RDFTTYPE(rdf::LInt64(std::numeric_limits<int64_t>::max())));
  EXPECT_EQ(a(rdf::LInt64(-5)), RDFTTYPE(rdf::LInt64(5)));
  EXPECT_EQ(a(rdf::LInt32(0)), RDFTTYPE(rdf::LInt32(0)));
  EXPECT_EQ(a(rdf::LUInt64(std::numeric_limits<uint64_t>::max())), RDFTTYPE(rdf::LUInt64(std::numeric_limits<uint64_t>::max())));
  EXPECT_EQ(a(rdf::LDouble(-2.5)), RDFTTYPE(rdf::LDouble(2.5)));
}

// A date or a datetime plus or minus a number of days is null when the count is not a
// finite number, and when the date it gives is outside 1400-01-01 to 9999-12-31, the
// dates the engine holds. A double count is truncated toward zero, as it was; a datetime
// keeps its time of day. Before: int() of a NaN, an infinity or 1e300 was undefined
// behaviour; an int64 or uint64 count was cut to an int, and a uint32 above INT32_MAX
// became negative; minus the minimum int32 or int64 negated it, undefined too; and a date
// past the range was a date that could not be printed.
TEST(ArithmeticTypes, DateArithmeticOutOfRangeIsNull) {
  SessionRow sr;
  AddVisitor add(nullptr, sr.row.get());
  SubsVisitor sub(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return or_threw(op, a, b); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  double const nan = std::numeric_limits<double>::quiet_NaN();
  double const inf = std::numeric_limits<double>::infinity();
  RDFTTYPE const d = rdf::LDate(rdf::date(2025, 1, 31));
  RDFTTYPE const dt = rdf::LDatetime(rdf::parse_datetime("2025-01-31T10:30:00"));
  std::vector<RDFTTYPE> const bad_counts = {
    rdf::LDouble(nan), rdf::LDouble(inf), rdf::LDouble(-inf), rdf::LDouble(1e300), rdf::LDouble(-1e300),
    rdf::LDouble(5e9),
    rdf::LInt32(std::numeric_limits<int32_t>::min()), rdf::LInt32(std::numeric_limits<int32_t>::max()),
    rdf::LInt64(std::numeric_limits<int64_t>::min()), rdf::LInt64(std::numeric_limits<int64_t>::max()),
    rdf::LInt64(int64_t(1) << 32),   // was cut to 0 days
    rdf::LUInt32(std::numeric_limits<uint32_t>::max()),   // was -1 day
    rdf::LUInt64(std::numeric_limits<uint64_t>::max()),
    rdf::LInt32(3000000), rdf::LInt32(-3000000),   // fit an int, leave the range
  };
  for(auto const& n: bad_counts) {
    EXPECT_TRUE(null(ap(add, d, n))) << "date + " << n;
    EXPECT_TRUE(null(ap(add, n, d))) << n << " + date";
    EXPECT_TRUE(null(ap(sub, d, n))) << "date - " << n;
    EXPECT_TRUE(null(ap(add, dt, n))) << "datetime + " << n;
    EXPECT_TRUE(null(ap(add, n, dt))) << n << " + datetime";
    EXPECT_TRUE(null(ap(sub, dt, n))) << "datetime - " << n;
  }
  // the edges of the range
  EXPECT_EQ(ap(add, RDFTTYPE(rdf::LDate(rdf::date(9999, 12, 30))), RDFTTYPE(rdf::LInt32(1))), RDFTTYPE(rdf::LDate(rdf::date(9999, 12, 31))));
  EXPECT_TRUE(null(ap(add, RDFTTYPE(rdf::LDate(rdf::date(9999, 12, 31))), RDFTTYPE(rdf::LInt32(1)))));
  EXPECT_EQ(ap(sub, RDFTTYPE(rdf::LDate(rdf::date(1400, 1, 2))), RDFTTYPE(rdf::LInt64(1))), RDFTTYPE(rdf::LDate(rdf::date(1400, 1, 1))));
  EXPECT_TRUE(null(ap(sub, RDFTTYPE(rdf::LDate(rdf::date(1400, 1, 1))), RDFTTYPE(rdf::LInt64(1)))));
  // counts in range compute as they did; a double truncates toward zero
  EXPECT_EQ(ap(add, d, RDFTTYPE(rdf::LInt32(1))), RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 1))));
  EXPECT_EQ(ap(add, RDFTTYPE(rdf::LUInt64(365)), d), RDFTTYPE(rdf::LDate(rdf::date(2026, 1, 31))));
  EXPECT_EQ(ap(add, d, RDFTTYPE(rdf::LDouble(2.9))), RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 2))));
  EXPECT_EQ(ap(add, d, RDFTTYPE(rdf::LDouble(-2.9))), RDFTTYPE(rdf::LDate(rdf::date(2025, 1, 29))));
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LUInt32(31))), RDFTTYPE(rdf::LDate(rdf::date(2024, 12, 31))));
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LInt32(-1))), RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 1))));
  EXPECT_EQ(ap(add, dt, RDFTTYPE(rdf::LInt64(1))), RDFTTYPE(rdf::LDatetime(rdf::parse_datetime("2025-02-01T10:30:00"))));
  EXPECT_EQ(ap(add, dt, RDFTTYPE(rdf::LDouble(-1.5))), RDFTTYPE(rdf::LDatetime(rdf::parse_datetime("2025-01-30T10:30:00"))));
  // a date or a datetime minus a double moves it back since 2026-11-27 (DateMinusADouble)
  EXPECT_EQ(ap(sub, dt, RDFTTYPE(rdf::LDouble(1.5))), RDFTTYPE(rdf::LDatetime(rdf::parse_datetime("2025-01-30T10:30:00"))));
  // a number minus a datetime is null since 2026-11-28, as a number minus a date was
  // (ANumberMinusADateIsNull); it moved the datetime back until then
  EXPECT_TRUE(null(ap(sub, RDFTTYPE(rdf::LInt32(1)), dt)));
  // and date minus date is a day count, as it was
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDate(rdf::date(2025, 1, 1)))), RDFTTYPE(rdf::LInt32(30)));
}

// age_as_of, age_in_months_as_of and to_text of operands they do not take are null, in a
// session's rule as with no row, as the arithmetic operators' type mismatches are: each
// threw in a session's rule, which failed the session. For age_in_months_as_of that
// includes text that does not read as a date, which threw with no row too.
TEST(ArithmeticTypes, AgeAndToTextOfWhatTheyDoNotTakeIsNull) {
  SessionRow sr;
  AgeAsOfVisitor age(nullptr, sr.row.get());
  AgeInMonthsAsOfVisitor age_months(nullptr, sr.row.get());
  ToTextVisitor to_text(nullptr, sr.row.get());
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  RDFTTYPE const d = rdf::LDate(rdf::date(2000, 7, 27));
  RDFTTYPE const asof = rdf::LDate(rdf::date(2020, 8, 27));
  std::vector<RDFTTYPE> const others = {
    rdf::LString("x"), rdf::LString(""), rdf::NamedResource("r"), rdf::BlankNode(3), rdf::Null(),
    rdf::LInt32(5), rdf::LDouble(2.5), rdf::LDatetime(rdf::parse_datetime("2020-08-27T10:00:00")),
  };
  for(auto const& x: others) {
    EXPECT_TRUE(null(or_threw(age, x, asof))) << x << " age_as_of date";
    EXPECT_TRUE(null(or_threw(age, d, x))) << "date age_as_of " << x;
    EXPECT_TRUE(null(or_threw(age_months, d, x))) << "date age_in_months_as_of " << x;
    EXPECT_TRUE(null(or_threw(age_months, x, asof))) << x << " age_in_months_as_of date";
  }
  // and the values they take compute as they did, text that reads as a date included
  EXPECT_EQ(or_threw(age, d, asof), RDFTTYPE(rdf::LInt32(20)));
  EXPECT_EQ(or_threw(age_months, d, asof), RDFTTYPE(rdf::LInt32(20*12 + 1)));
  EXPECT_EQ(or_threw(age_months, RDFTTYPE(rdf::LString("2000-07-27")), asof), RDFTTYPE(rdf::LInt32(20*12 + 1)));

  // to_text of a blank node is null; of everything else, as it was
  EXPECT_TRUE(null(or_threw(to_text, RDFTTYPE(rdf::BlankNode(3)))));
  EXPECT_EQ(or_threw(to_text, RDFTTYPE(rdf::Null())), RDFTTYPE(rdf::LString("null")));
  EXPECT_EQ(or_threw(to_text, RDFTTYPE(rdf::NamedResource("r"))), RDFTTYPE(rdf::LString("r")));
  EXPECT_EQ(or_threw(to_text, RDFTTYPE(rdf::LInt64(-7))), RDFTTYPE(rdf::LString("-7")));
}

// A date or a datetime minus a double moves it back by the double truncated toward zero,
// exactly as plus a negative double moves it, and with the same result type: a date stays
// a date, a datetime keeps its time of day. Until 2026-11-27 it was null, while minus an
// integer and plus a double computed. A count that is not finite or leaves the dates the
// engine holds is null, as for plus (DateArithmeticOutOfRangeIsNull).
TEST(ArithmeticTypes, DateMinusADouble) {
  SessionRow sr;
  AddVisitor add(nullptr, sr.row.get());
  SubsVisitor sub(nullptr, sr.row.get());
  auto ap = [](auto & op, RDFTTYPE a, RDFTTYPE b) { return or_threw(op, a, b); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  RDFTTYPE const d = rdf::LDate(rdf::date(2025, 3, 1));
  RDFTTYPE const dt = rdf::LDatetime(rdf::parse_datetime("2025-03-01T10:30:00"));
  for(double x: {0.0, 0.5, 1.0, 2.9, -2.9, 365.0, 1e5}) {
    EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDouble(x))), ap(add, d, RDFTTYPE(rdf::LDouble(-x)))) << "date - " << x;
    EXPECT_EQ(ap(sub, dt, RDFTTYPE(rdf::LDouble(x))), ap(add, dt, RDFTTYPE(rdf::LDouble(-x)))) << "datetime - " << x;
  }
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDouble(1.0))), RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 28))));
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDouble(2.9))), RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 27))));
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDouble(0.5))), d);
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDouble(-2.9))), RDFTTYPE(rdf::LDate(rdf::date(2025, 3, 3))));
  EXPECT_EQ(ap(sub, d, RDFTTYPE(rdf::LDouble(1.0))), ap(sub, d, RDFTTYPE(rdf::LInt32(1))));
  EXPECT_EQ(ap(sub, dt, RDFTTYPE(rdf::LDouble(2.9))), RDFTTYPE(rdf::LDatetime(rdf::parse_datetime("2025-02-27T10:30:00"))));
  EXPECT_EQ(ap(sub, dt, RDFTTYPE(rdf::LDouble(2.0))), ap(sub, dt, RDFTTYPE(rdf::LInt64(2))));
  // the limits of plus
  double const nan = std::numeric_limits<double>::quiet_NaN();
  EXPECT_TRUE(null(ap(sub, d, RDFTTYPE(rdf::LDouble(nan)))));
  EXPECT_TRUE(null(ap(sub, dt, RDFTTYPE(rdf::LDouble(std::numeric_limits<double>::infinity())))));
  EXPECT_TRUE(null(ap(sub, d, RDFTTYPE(rdf::LDouble(1e300)))));
  EXPECT_TRUE(null(ap(sub, RDFTTYPE(rdf::LDate(rdf::date(1400, 1, 1))), RDFTTYPE(rdf::LDouble(1.0)))));
  EXPECT_EQ(ap(sub, RDFTTYPE(rdf::LDate(rdf::date(1400, 1, 2))), RDFTTYPE(rdf::LDouble(1.0))), RDFTTYPE(rdf::LDate(rdf::date(1400, 1, 1))));
  // a double minus a date is still not an operation
  EXPECT_TRUE(null(ap(sub, RDFTTYPE(rdf::LDouble(1.0)), d)));
}

// to_timestamp, month_period_of, week_period_of and day_period_of give the periods the
// platform computes for a session's source period, CalculatePeriod in
// jets/datatable/source_period.go: the expected values below are its output for each
// date (2026-11-27). day_period_of divided by 84400 until 2026-11-27, so it agreed only
// near 1970: 2026-11-27 was 21277, 2024-02-29 was 20251.
TEST(DatePeriods, TheyMatchThePlatformsPeriods) {
  ToTimestampVisitor ts(nullptr, nullptr);
  MonthPeriodVisitor month(nullptr, nullptr);
  WeekPeriodVisitor week(nullptr, nullptr);
  DayPeriodVisitor day(nullptr, nullptr);
  struct Row { int y, m, d; int64_t timestamp; int32_t month, week, day; };
  std::vector<Row> const rows = {
    {1970,  1,  1,           0,    1,     1,      1},
    {1970,  1,  2,       86400,    1,     1,      2},
    {1970,  1,  8,      604800,    1,     2,      8},
    {1969, 12, 31,      -86400,    0,     1,      0},
    {1900,  3,  1, -2203891200, -837, -3643, -25507},
    {2024,  2, 29,  1709164800,  650,  2827,  19783},
    {2026, 11, 27,  1795737600,  683,  2970,  20785},
  };
  for(auto const& r: rows) {
    RDFTTYPE const date = rdf::LDate(rdf::date(r.y, r.m, r.d));
    EXPECT_EQ(boost::apply_visitor(ts, date), RDFTTYPE(rdf::LInt64(r.timestamp))) << date;
    EXPECT_EQ(boost::apply_visitor(month, date), RDFTTYPE(rdf::LInt32(r.month))) << date;
    EXPECT_EQ(boost::apply_visitor(week, date), RDFTTYPE(rdf::LInt32(r.week))) << date;
    EXPECT_EQ(boost::apply_visitor(day, date), RDFTTYPE(rdf::LInt32(r.day))) << date;
  }
  // and consecutive days are consecutive day periods, which 84400 broke every 42 days
  for(int n = 0; n < 400; ++n) {
    RDFTTYPE const a = rdf::LDate(rdf::add_days(rdf::date(2026, 1, 1), n));
    RDFTTYPE const b = rdf::LDate(rdf::add_days(rdf::date(2026, 1, 1), n + 1));
    auto const pa = boost::get<rdf::LInt32>(boost::apply_visitor(day, a)).data;
    auto const pb = boost::get<rdf::LInt32>(boost::apply_visitor(day, b)).data;
    EXPECT_EQ(pb, pa + 1) << b;
  }
}

// A date that is not a date (not-a-date, or an infinity) gives null in age_as_of,
// age_in_months_as_of, to_timestamp and the three period operators, either operand, in a
// session's rule as with no row (2026-11-27), as date arithmetic on one does. Until then
// age_as_of, age_in_months_as_of and month_period_of threw std::out_of_range from boost,
// failing the session, and the others gave a meaningless number (to_timestamp
// 9223372036854). Anything but a date in to_timestamp and the period operators is null
// too since 2026-11-28; it threw in a session's rule until then.
TEST(DatePeriods, NotADateIsNull) {
  SessionRow sr;
  AgeAsOfVisitor age(nullptr, sr.row.get());
  AgeInMonthsAsOfVisitor age_months(nullptr, sr.row.get());
  ToTimestampVisitor ts(nullptr, sr.row.get());
  MonthPeriodVisitor month(nullptr, sr.row.get());
  WeekPeriodVisitor week(nullptr, sr.row.get());
  DayPeriodVisitor day(nullptr, sr.row.get());
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  RDFTTYPE const d = rdf::LDate(rdf::date(2000, 7, 27));
  std::vector<RDFTTYPE> const specials = {
    rdf::LDate(rdf::date(boost::date_time::not_a_date_time)),
    rdf::LDate(rdf::date(boost::date_time::pos_infin)),
    rdf::LDate(rdf::date(boost::date_time::neg_infin)),
    rdf::LDate(rdf::parse_date("not a date")),
  };
  for(auto const& x: specials) {
    EXPECT_TRUE(null(or_threw(age, x, d))) << x << " age_as_of date";
    EXPECT_TRUE(null(or_threw(age, d, x))) << "date age_as_of " << x;
    EXPECT_TRUE(null(or_threw(age_months, x, d))) << x << " age_in_months_as_of date";
    EXPECT_TRUE(null(or_threw(age_months, d, x))) << "date age_in_months_as_of " << x;
    EXPECT_TRUE(null(or_threw(age_months, RDFTTYPE(rdf::LString("2000-07-27")), x))) << "text age_in_months_as_of " << x;
    EXPECT_TRUE(null(or_threw(ts, x))) << "to_timestamp " << x;
    EXPECT_TRUE(null(or_threw(month, x))) << "month_period_of " << x;
    EXPECT_TRUE(null(or_threw(week, x))) << "week_period_of " << x;
    EXPECT_TRUE(null(or_threw(day, x))) << "day_period_of " << x;
  }
  // a date computes as it did
  EXPECT_EQ(or_threw(age, d, RDFTTYPE(rdf::LDate(rdf::date(2020, 8, 27)))), RDFTTYPE(rdf::LInt32(20)));
  EXPECT_EQ(or_threw(month, d), RDFTTYPE(rdf::LInt32((2000-1970)*12 + 7)));

  // anything but a date is null since 2026-11-28, in a session's rule as with no row; it
  // threw in a session's rule until then, naming its operator. A datetime is not taken,
  // as age_as_of does not take one: cast_to turns it into its date (CastToADate).
  std::vector<RDFTTYPE> const others = {
    rdf::LString("2000-07-27"), rdf::LDatetime(rdf::parse_datetime("2000-07-27T10:00:00")),
    rdf::LInt32(5), rdf::LInt64(5), rdf::LDouble(2.5), rdf::NamedResource("r"), rdf::BlankNode(3), rdf::Null(),
  };
  ToTimestampVisitor ts_no_row(nullptr, nullptr);
  DayPeriodVisitor day_no_row(nullptr, nullptr);
  for(auto const& v: others) {
    EXPECT_TRUE(null(or_threw(ts, v))) << "to_timestamp " << v;
    EXPECT_TRUE(null(or_threw(month, v))) << "month_period_of " << v;
    EXPECT_TRUE(null(or_threw(week, v))) << "week_period_of " << v;
    EXPECT_TRUE(null(or_threw(day, v))) << "day_period_of " << v;
    EXPECT_TRUE(null(or_threw(ts_no_row, v))) << "to_timestamp, no row, " << v;
    EXPECT_TRUE(null(or_threw(day_no_row, v))) << "day_period_of, no row, " << v;
  }
}

// A number minus a date or a datetime is not an operation and is null, in a session's
// rule as with no row (2026-11-28). An integer minus a datetime moved the datetime back
// until then (1 - dt was dt - 1); an integer minus a date and a double minus either were
// already null. A date or a datetime minus a number, and a date minus a date, compute as
// they did.
TEST(ArithmeticTypes, ANumberMinusADateIsNull) {
  SessionRow sr;
  SubsVisitor sub(nullptr, sr.row.get());
  SubsVisitor sub_no_row(nullptr, nullptr);
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  RDFTTYPE const d = rdf::LDate(rdf::date(2025, 3, 1));
  RDFTTYPE const dt = rdf::LDatetime(rdf::parse_datetime("2025-03-01T10:30:00"));
  std::vector<RDFTTYPE> const numbers = {
    rdf::LInt32(1), rdf::LUInt32(1), rdf::LInt64(1), rdf::LUInt64(1), rdf::LDouble(1.0),
  };
  for(auto const& n: numbers) {
    EXPECT_TRUE(null(or_threw(sub, n, d))) << n << " - date";
    EXPECT_TRUE(null(or_threw(sub, n, dt))) << n << " - datetime";
    EXPECT_TRUE(null(or_threw(sub_no_row, n, dt))) << n << " - datetime, no row";
    EXPECT_NE(or_threw(sub, d, n).which(), rdf::rdf_null_t) << "date - " << n;
    EXPECT_NE(or_threw(sub, dt, n).which(), rdf::rdf_null_t) << "datetime - " << n;
  }
  EXPECT_EQ(or_threw(sub, d, RDFTTYPE(rdf::LInt32(1))), RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 28))));
  EXPECT_EQ(or_threw(sub, dt, RDFTTYPE(rdf::LInt64(1))), RDFTTYPE(rdf::LDatetime(rdf::parse_datetime("2025-02-28T10:30:00"))));
  EXPECT_EQ(or_threw(sub, d, RDFTTYPE(rdf::LDate(rdf::date(2025, 2, 1)))), RDFTTYPE(rdf::LInt32(28)));
}

// to_type_of and cast_to (ToTypeOfVisitor), enabled 2026-11-28: the left operand converted
// to the type the right one names, a type name as text or its number. A datetime becomes
// its date, text a date as a date literal is read, and what does not convert is null, in
// a session's rule as with no row. The form with a data property, whose type the
// workspace declares, is in lookup_sql_helper_test.cc (it reads workspace.db).
TEST(CastToADate, ToTypeOfVisitor) {
  SessionRow sr;
  ToTypeOfVisitor cast(nullptr, sr.row.get());
  ToTypeOfVisitor cast_no_row(nullptr, nullptr);
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  RDFTTYPE const date_name = rdf::LString("date");
  RDFTTYPE const date_number = rdf::LInt32(rdf::rdf_literal_date_t);
  RDFTTYPE const dt = rdf::LDatetime(rdf::parse_datetime("2025-03-07T23:30:00"));
  RDFTTYPE const d = rdf::LDate(rdf::date(2025, 3, 7));
  for(auto const& type: {date_name, date_number}) {
    // datetime -> date, its date part
    EXPECT_EQ(or_threw(cast, dt, type), d) << "datetime cast_to " << type;
    // text -> date, as parse_date reads it
    EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LString("2025-03-07")), type), d);
    EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LString("03/07/2025")), type), d);
    EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LString("07-MAR-2025")), type), d);
    EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LString("2025-03-07 23:30:00")), type), d);
    // a date is itself
    EXPECT_EQ(or_threw(cast, d, type), d);
    // what does not read as a date is null
    for(char const* text: {"not a date", "", "2025-02-30", "03/07/25", "2025030"}) {
      EXPECT_TRUE(null(or_threw(cast, RDFTTYPE(rdf::LString(text)), type))) << "\"" << text << "\" cast_to " << type;
      EXPECT_TRUE(null(or_threw(cast_no_row, RDFTTYPE(rdf::LString(text)), type))) << "\"" << text << "\", no row";
    }
    // and what has no date
    for(auto const& x: {RDFTTYPE(rdf::LInt32(5)), RDFTTYPE(rdf::LDouble(2.5)), RDFTTYPE(rdf::NamedResource("r")),
                        RDFTTYPE(rdf::BlankNode(3)), RDFTTYPE(rdf::LDatetime(rdf::datetime()))}) {
      EXPECT_TRUE(null(or_threw(cast, x, type))) << x << " cast_to " << type;
    }
  }
  // the other conversions CastVisitor has
  EXPECT_EQ(or_threw(cast, d, RDFTTYPE(rdf::LString("datetime"))), RDFTTYPE(rdf::LDatetime(rdf::parse_datetime("2025-03-07T00:00:00"))));
  EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LString("2025-03-07 23:30:00")), RDFTTYPE(rdf::LString("datetime"))), dt);
  EXPECT_EQ(or_threw(cast, d, RDFTTYPE(rdf::LString("text"))), RDFTTYPE(rdf::LString("2025-03-07")));
  EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LString(" 42 ")), RDFTTYPE(rdf::LString("int"))), RDFTTYPE(rdf::LInt32(42)));
  EXPECT_EQ(or_threw(cast, RDFTTYPE(rdf::LInt32(7)), RDFTTYPE(rdf::LString("double"))), RDFTTYPE(rdf::LDouble(7.0)));
  // a number that does not fit, text that is not a number and a type that is no type are null
  EXPECT_TRUE(null(or_threw(cast, RDFTTYPE(rdf::LString("4x")), RDFTTYPE(rdf::LString("int")))));
  EXPECT_TRUE(null(or_threw(cast, RDFTTYPE(rdf::LInt64(int64_t(1) << 40)), RDFTTYPE(rdf::LString("int")))));
  EXPECT_TRUE(null(or_threw(cast, RDFTTYPE(rdf::LInt32(-1)), RDFTTYPE(rdf::LString("uint")))));
  EXPECT_TRUE(null(or_threw(cast, dt, RDFTTYPE(rdf::LString("no such type")))));
  EXPECT_TRUE(null(or_threw(cast, dt, RDFTTYPE(rdf::LInt32(99)))));
  EXPECT_TRUE(null(or_threw(cast, dt, RDFTTYPE(rdf::LInt64((int64_t(1) << 32) + rdf::rdf_literal_date_t)))));
  // a data property needs the workspace's metadata, which a visitor with no session has not
  EXPECT_TRUE(null(or_threw(cast_no_row, dt, RDFTTYPE(rdf::NamedResource("ex:some_date")))));
}

// Text cast_to an unsigned type: a negative number is out of range, so null, as a
// negative int is. uint read the text as int32_t until 2026-11-28, so "-1" was a uint
// holding -1 (4294967295) and a uint above 2147483647 was null; ulong read "-1" as
// 18446744073709551615, which boost::lexical_cast to an unsigned type gives.
TEST(CastToAnUnsigned, ToTypeOfVisitor) {
  SessionRow sr;
  ToTypeOfVisitor cast(nullptr, sr.row.get());
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  RDFTTYPE const uint_t = rdf::LString("uint");
  RDFTTYPE const ulong_t = rdf::LString("ulong");
  auto text = [](char const* t) { return RDFTTYPE(rdf::LString(t)); };
  EXPECT_EQ(or_threw(cast, text("42"), uint_t), RDFTTYPE(rdf::LUInt32(42)));
  EXPECT_EQ(or_threw(cast, text(" 42 "), uint_t), RDFTTYPE(rdf::LUInt32(42)));
  EXPECT_EQ(or_threw(cast, text("4294967295"), uint_t), RDFTTYPE(rdf::LUInt32(4294967295u)));
  EXPECT_EQ(or_threw(cast, text("-0"), uint_t), RDFTTYPE(rdf::LUInt32(0)));
  EXPECT_EQ(or_threw(cast, text("18446744073709551615"), ulong_t), RDFTTYPE(rdf::LUInt64(18446744073709551615ull)));
  EXPECT_EQ(or_threw(cast, text("-0"), ulong_t), RDFTTYPE(rdf::LUInt64(0)));
  for(char const* t: {"-1", " -1", "-4294967295", "4294967296", "-99999999999999999999", "1.5", "x"}) {
    EXPECT_TRUE(null(or_threw(cast, text(t), uint_t))) << "\"" << t << "\" cast_to uint";
  }
  for(char const* t: {"-1", "-9223372036854775808", "18446744073709551616", "x"}) {
    EXPECT_TRUE(null(or_threw(cast, text(t), ulong_t))) << "\"" << t << "\" cast_to ulong";
  }
  // and a negative number, as before
  EXPECT_TRUE(null(or_threw(cast, RDFTTYPE(rdf::LInt64(-1)), uint_t)));
  EXPECT_TRUE(null(or_threw(cast, RDFTTYPE(rdf::LInt32(-1)), ulong_t)));
}


// exist, exist_not and size_of take a blank node as their subject, in a session's rule:
// the subject of a row multi_lookup serves is one (RManager::create_bnode in
// LookupTable::lookup_internal_c). Until 2026-12-10 a blank node fell to the operators'
// catch-all, which threw "Invalid arguments for exist_not" and failed the session. A
// blank node the session does not hold is as a named resource it does not hold: exist
// false, exist_not true, size_of 0.
TEST_F(ExprOpTest, ExistExistNotAndSizeOfTakeABlankNodeSubject) {
  SessionRow sr;
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto row = rmgr->create_bnode();
  auto column = rmgr->create_resource("column");
  rmgr->create_resource("absent");
  sess->insert(row, column, rmgr->create_literal("a"));
  sess->insert(row, column, rmgr->create_literal("b"));
  ExistVisitor exist(this->rete_session.get(), sr.row.get());
  ExistNotVisitor exist_not(this->rete_session.get(), sr.row.get());
  SizeOfVisitor size_of(this->rete_session.get(), sr.row.get());
  RDFTTYPE const bn = *row;
  RDFTTYPE const unknown_bn = rdf::BlankNode(987654);
  RDFTTYPE const has = rdf::NamedResource("column");
  RDFTTYPE const absent = rdf::NamedResource("absent");
  auto I = [](int v) { return RDFTTYPE(rdf::LInt32(v)); };
  EXPECT_EQ(or_threw(exist, bn, has), I(1));
  EXPECT_EQ(or_threw(exist, bn, absent), I(0));
  EXPECT_EQ(or_threw(exist_not, bn, has), I(0));
  EXPECT_EQ(or_threw(exist_not, bn, absent), I(1));
  EXPECT_EQ(or_threw(size_of, bn, has), I(2));
  EXPECT_EQ(or_threw(size_of, bn, absent), I(0));
  EXPECT_EQ(or_threw(exist, unknown_bn, has), I(0));
  EXPECT_EQ(or_threw(exist_not, unknown_bn, has), I(1));
  EXPECT_EQ(or_threw(size_of, unknown_bn, has), I(0));
  // a named subject is as it was
  sess->insert(rmgr->create_resource("subject"), column, rmgr->create_literal("a"));
  EXPECT_EQ(or_threw(exist, RDFTTYPE(rdf::NamedResource("subject")), has), I(1));
  EXPECT_EQ(or_threw(exist_not, RDFTTYPE(rdf::NamedResource("subject")), has), I(0));
  // a subject that is not a node still throws in a session's rule
  auto threw = [](RDFTTYPE r) { auto const* t = boost::get<rdf::LString>(&r); return t and t->data.rfind("threw:", 0) == 0; };
  EXPECT_TRUE(threw(or_threw(exist_not, RDFTTYPE(rdf::LString("x")), has)));
  EXPECT_TRUE(threw(or_threw(exist_not, bn, RDFTTYPE(rdf::LString("column")))));
}


// exist, exist_not and size_of of a null operand, either side, are null in, null out
// (2026-12-11), in a session's rule as with no row: a lookup that found no row is null.
// Until then a null subject fell to the catch-all, which threw "Invalid arguments for
// exist_not" and failed the session. Not false, true and 0, because a null subject can
// hold triples: the graph refuses only a missing node, and null is a node, so a
// consequent whose subject is null asserts one, and an answer read from the graph would
// depend on whether a rule had. A subject that is text or a number still throws.
TEST_F(ExprOpTest, ExistExistNotAndSizeOfOfNull) {
  SessionRow sr;
  auto sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto column = rmgr->create_resource("column");
  ExistVisitor exist(this->rete_session.get(), sr.row.get());
  ExistNotVisitor exist_not(this->rete_session.get(), sr.row.get());
  SizeOfVisitor size_of(this->rete_session.get(), sr.row.get());
  RDFTTYPE const nil = rdf::Null();
  RDFTTYPE const has = rdf::NamedResource("column");
  RDFTTYPE const subject = rdf::NamedResource("column");
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto threw = [](RDFTTYPE r) { auto const* t = boost::get<rdf::LString>(&r); return t and t->data.rfind("threw:", 0) == 0; };
  for(int with_a_null_subject_triple: {0, 1}) {
    if(with_a_null_subject_triple) {
      // what makes null rather than false the answer: the graph holds this triple
      sess->insert(rmgr->get_null(), column, rmgr->create_literal("a"));
      ASSERT_NE(sess->get_object(rmgr->get_null(), column), nullptr);
    }
    EXPECT_TRUE(null(or_threw(exist, nil, has))) << or_threw(exist, nil, has);
    EXPECT_TRUE(null(or_threw(exist_not, nil, has))) << or_threw(exist_not, nil, has);
    EXPECT_TRUE(null(or_threw(size_of, nil, has))) << or_threw(size_of, nil, has);
  }
  // a null property, and both, are null too
  EXPECT_TRUE(null(or_threw(exist, subject, nil)));
  EXPECT_TRUE(null(or_threw(exist_not, subject, nil)));
  EXPECT_TRUE(null(or_threw(size_of, nil, nil)));
  // a subject that is not a node, and a property that is not a resource, still throw
  EXPECT_TRUE(threw(or_threw(exist_not, RDFTTYPE(rdf::LString("x")), has)));
  EXPECT_TRUE(threw(or_threw(exist, RDFTTYPE(rdf::LInt32(1)), has)));
  EXPECT_TRUE(threw(or_threw(size_of, subject, RDFTTYPE(rdf::LString("column")))));
  // a filter on one does not pass, and raises nothing
  auto filter = create_expr_binary_operator<ExistNotVisitor>(0, create_expr_cst(nil), create_expr_cst(has));
  EXPECT_FALSE(filter->eval_filter(this->rete_session.get(), sr.row.get()));
}


// The unary string operators give null for a null argument, in a session's rule as with
// no row: to_upper, to_lower, trim, length_of, parse_usd_currency, uuid_md5 and
// uuid_sha1. Each threw "Invalid arguments for ..." in a session's rule and failed the
// session. An argument that is neither text nor null still throws in a session's rule.
TEST(StringOperators, NullInNullOut) {
  SessionRow sr;
  To_upperVisitor to_upper(nullptr, sr.row.get());
  To_lowerVisitor to_lower(nullptr, sr.row.get());
  TrimVisitor trim(nullptr, sr.row.get());
  LengthOfVisitor length_of(nullptr, sr.row.get());
  ParseUsdCurrencyVisitor parse_usd_currency(nullptr, sr.row.get());
  CreateNamedMd5UUIDVisitor uuid_md5(nullptr, sr.row.get());
  CreateNamedSha1UUIDVisitor uuid_sha1(nullptr, sr.row.get());
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto threw = [](RDFTTYPE r) { auto const* t = boost::get<rdf::LString>(&r); return t and t->data.rfind("threw:", 0) == 0; };
  RDFTTYPE const nil = rdf::Null();
  RDFTTYPE const five = rdf::LInt32(5);
  auto check = [&](auto & op, char const* name, RDFTTYPE text, RDFTTYPE expected) {
    EXPECT_TRUE(null(or_threw(op, nil))) << name << " of null: " << or_threw(op, nil);
    EXPECT_TRUE(threw(or_threw(op, five))) << name << " of 5";
    EXPECT_EQ(or_threw(op, text), expected) << name << " of " << text;
  };
  check(to_upper, "to_upper", rdf::LString("ab"), rdf::LString("AB"));
  check(to_lower, "to_lower", rdf::LString("AB"), rdf::LString("ab"));
  check(trim, "trim", rdf::LString("  ab "), rdf::LString("ab"));
  check(length_of, "length_of", rdf::LString("abc"), rdf::LInt32(3));
  check(parse_usd_currency, "parse_usd_currency", rdf::LString("$1,234.50"), rdf::LDouble(1234.5));
  EXPECT_TRUE(null(or_threw(uuid_md5, nil)));
  EXPECT_TRUE(threw(or_threw(uuid_md5, five)));
  EXPECT_TRUE(null(or_threw(uuid_sha1, nil)));
  EXPECT_TRUE(threw(or_threw(uuid_sha1, five)));
  // the messages name the operator
  EXPECT_EQ(or_threw(trim, five), RDFTTYPE(rdf::LString("threw: Invalid arguments for trim: (5)")));
  EXPECT_EQ(or_threw(to_lower, five), RDFTTYPE(rdf::LString("threw: Invalid arguments for to_lower: (5)")));
  EXPECT_EQ(or_threw(parse_usd_currency, five), RDFTTYPE(rdf::LString("threw: Invalid arguments for parse_usd_currency: (5)")));
  EXPECT_EQ(or_threw(uuid_sha1, five), RDFTTYPE(rdf::LString("threw: Invalid arguments for uuid_sha1: (5)")));
}

// Null in, null out for the operators that still threw on a null operand in a session's
// rule, which failed the session (2026-12-11): the binary string operators, not,
// create_entity, create_literal, create_resource, and the aggregates. An operand that is
// neither null nor of a type the operator takes still throws in a session's rule. (The
// aggregates gave null for a blank-node subject too until later that day, when they
// came to aggregate a held blank node's values: AggregatesOverABlankNodeSubject.)
TEST(NullInNullOut, BinaryStringNotCreateAndAggregates) {
  SessionRow sr;
  auto const* row = sr.row.get();
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto threw = [](RDFTTYPE r) { auto const* t = boost::get<rdf::LString>(&r); return t and t->data.rfind("threw:", 0) == 0; };
  RDFTTYPE const nil = rdf::Null();
  RDFTTYPE const five = rdf::LInt32(5);
  RDFTTYPE const text = rdf::LString("abc");
  RDFTTYPE const res = rdf::NamedResource("r");
  RDFTTYPE const bn = rdf::BlankNode(3);

  // binary: null on either side, or both, is null; a wrong type still throws
  auto binary = [&](auto op, char const* name, RDFTTYPE l, RDFTTYPE r) {
    EXPECT_TRUE(null(or_threw(op, nil, r))) << "null " << name << " " << r << ": " << or_threw(op, nil, r);
    EXPECT_TRUE(null(or_threw(op, l, nil))) << l << " " << name << " null: " << or_threw(op, l, nil);
    EXPECT_TRUE(null(or_threw(op, nil, nil))) << "null " << name << " null";
    EXPECT_TRUE(threw(or_threw(op, bn, r))) << "a blank node " << name << " " << r;
  };
  binary(RegexVisitor(nullptr, row), "literal_regex", text, RDFTTYPE(rdf::LString("(b)")));
  binary(ContainsVisitor(nullptr, row), "contains", text, text);
  binary(StartsWithVisitor(nullptr, row), "starts_with", text, text);
  binary(EndsWithVisitor(nullptr, row), "ends_with", text, text);
  binary(ApplyFormatVisitor(nullptr, row), "apply_format", text, RDFTTYPE(rdf::LString("%s")));
  binary(SubstringOfVisitor(nullptr, row), "substring_of", res, text);
  binary(CharAtVisitor(nullptr, row), "char_at", text, RDFTTYPE(rdf::LInt32(1)));
  binary(ReplaceCharOfVisitor(nullptr, row), "replace_char_of", res, text);
  // and what they did compute, they still do
  { RegexVisitor op(nullptr, row); EXPECT_EQ(or_threw(op, text, RDFTTYPE(rdf::LString("(b)"))), RDFTTYPE(rdf::LString("b"))); }
  { ContainsVisitor op(nullptr, row); EXPECT_EQ(or_threw(op, text, RDFTTYPE(rdf::LString("bc"))), rdf::True()); }
  { CharAtVisitor op(nullptr, row); EXPECT_EQ(or_threw(op, text, RDFTTYPE(rdf::LInt32(1))), RDFTTYPE(rdf::LString("b"))); }
  { ApplyFormatVisitor op(nullptr, row); EXPECT_EQ(or_threw(op, five, RDFTTYPE(rdf::LString("<%s>"))), RDFTTYPE(rdf::LString("<5>"))); }
  // the messages name the operator: literal_regex said REGEX
  { RegexVisitor op(nullptr, row);
    EXPECT_EQ(or_threw(op, five, text), RDFTTYPE(rdf::LString("threw: Invalid arguments for literal_regex: (5, abc)"))); }

  // unary: null is null; a type the operator does not take still throws
  auto unary = [&](auto op, char const* name, RDFTTYPE wrong) {
    EXPECT_TRUE(null(or_threw(op, nil))) << name << " of null: " << or_threw(op, nil);
    EXPECT_TRUE(threw(or_threw(op, wrong))) << name << " of " << wrong;
  };
  unary(CreateLiteralVisitor(nullptr, row), "create_literal", res);
  unary(CreateResourceVisitor(nullptr, row), "create_resource", RDFTTYPE(rdf::LDouble(1.5)));
  // create_entity of null makes no entity, so it needs no session here
  { CreateEntityVisitor op(nullptr, row); EXPECT_TRUE(null(or_threw(op, nil))); }
  { NotVisitor op(nullptr, row); EXPECT_EQ(or_threw(op, five), rdf::False()); }
  { NotVisitor op(nullptr, row); EXPECT_TRUE(null(or_threw(op, nil))); }

  // range and create_uuid_resource (later on 2026-12-11): null, either operand of range;
  // an operand of another type still throws
  binary(RangeVisitor(nullptr, row), "range", RDFTTYPE(rdf::LInt32(1)), RDFTTYPE(rdf::LInt32(2)));
  { RangeVisitor op(nullptr, row); EXPECT_TRUE(threw(or_threw(op, five, text))); }
  { RangeVisitor op(nullptr, row); EXPECT_TRUE(threw(or_threw(op, RDFTTYPE(rdf::LInt64(1)), five))); }
  unary(CreateUUIDResourceVisitor(nullptr, row), "create_uuid_resource", res);
  { CreateUUIDResourceVisitor op(nullptr, row); EXPECT_TRUE(threw(or_threw(op, bn))); }
  { CreateUUIDResourceVisitor op(nullptr, row);
    EXPECT_EQ(or_threw(op, five).which(), rdf::rdf_named_resource_t); }
  { CreateResourceVisitor op(nullptr, row); EXPECT_EQ(or_threw(op, text), RDFTTYPE(rdf::NamedResource("abc"))); }

  // aggregates: a null operand is null; a subject that is neither a node nor null still
  // throws
  auto aggregate = [&](auto op, char const* name) {
    EXPECT_TRUE(null(or_threw(op, nil, res))) << "null " << name << ": " << or_threw(op, nil, res);
    EXPECT_TRUE(null(or_threw(op, res, nil))) << name << " null: " << or_threw(op, res, nil);
    EXPECT_TRUE(threw(or_threw(op, five, res))) << "5 " << name;
    EXPECT_TRUE(threw(or_threw(op, text, res))) << "\"abc\" " << name;
  };
  aggregate(MaxOfVisitor(nullptr, row), "max_of");
  aggregate(MinOfVisitor(nullptr, row), "min_of");
  aggregate(SortedHeadVisitor(nullptr, row), "sorted_head");
  aggregate(SumValuesVisitor(nullptr, row), "sum_values");
  aggregate(JoinValuesVisitor(nullptr, row), "join_values");
}


// The aggregates take a blank node as their subject (2026-12-11), as exist, exist_not
// and size_of do since 2026-12-10: the subject of a row multi_lookup serves is one. A
// blank node the session holds is aggregated over its values as a named resource is,
// since the operators read (subject, property, ?v) whatever the subject is. One it does
// not hold, or one with no value of the property, is an aggregate over no values: null.
// Earlier on 2026-12-11 every blank-node subject was null; before that it threw "Invalid
// arguments for max_of" (or its own name) in a session's rule and failed the session.
TEST_F(ExprOpTest, AggregatesOverABlankNodeSubject) {
  SessionRow sr;
  auto * sess = this->rete_session->rdf_session();
  auto rmgr = sess->rmgr();
  auto const* jr = rmgr->jets();
  auto amount = rmgr->create_resource("amount");
  auto name = rmgr->create_resource("name");
  auto has = rmgr->create_resource("has");
  auto weight = rmgr->create_resource("weight");
  rmgr->create_resource("absent");
  auto cfg = rmgr->create_resource("cfg");
  sess->insert(cfg, jr->jets__entity_property, has);
  sess->insert(cfg, jr->jets__value_property, weight);
  sess->insert(cfg, jr->jets__operator, rmgr->create_literal(std::string("<")));
  auto light = rmgr->create_resource("light");
  auto heavy = rmgr->create_resource("heavy");
  sess->insert(light, weight, rmgr->create_literal(int32_t(1)));
  sess->insert(heavy, weight, rmgr->create_literal(int32_t(9)));
  // the same values on a blank node and on a named resource
  auto row = rmgr->create_bnode();
  auto named = rmgr->create_resource("named");
  for(auto s: {row, named}) {
    sess->insert(s, amount, rmgr->create_literal(int32_t(3)));
    sess->insert(s, amount, rmgr->create_literal(int32_t(5)));
    sess->insert(s, name, rmgr->create_literal(std::string("a")));
    sess->insert(s, name, rmgr->create_literal(std::string("b")));
    sess->insert(s, has, light);
    sess->insert(s, has, heavy);
  }
  MaxOfVisitor max_of(this->rete_session.get(), sr.row.get());
  MinOfVisitor min_of(this->rete_session.get(), sr.row.get());
  SortedHeadVisitor sorted_head(this->rete_session.get(), sr.row.get());
  SumValuesVisitor sum_values(this->rete_session.get(), sr.row.get());
  JoinValuesVisitor join_values(this->rete_session.get(), sr.row.get());
  RDFTTYPE const bn = *row;
  RDFTTYPE const nr = rdf::NamedResource("named");
  RDFTTYPE const unheld = rdf::BlankNode(987654);
  auto R = [](char const* n) { return RDFTTYPE(rdf::NamedResource(n)); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto threw = [](RDFTTYPE r) { auto const* t = boost::get<rdf::LString>(&r); return t and t->data.rfind("threw:", 0) == 0; };

  // a held blank node: as the named resource with the same values
  EXPECT_EQ(or_threw(max_of, bn, R("amount")), RDFTTYPE(rdf::LInt32(5)));
  EXPECT_EQ(or_threw(min_of, bn, R("amount")), RDFTTYPE(rdf::LInt32(3)));
  EXPECT_EQ(or_threw(sum_values, bn, R("amount")), RDFTTYPE(rdf::LInt32(8)));
  EXPECT_EQ(or_threw(sorted_head, bn, R("cfg")), R("light"));
  EXPECT_FALSE(null(or_threw(join_values, bn, R("name"))));
  EXPECT_EQ(or_threw(join_values, bn, R("name")), or_threw(join_values, nr, R("name")));
  EXPECT_EQ(or_threw(max_of, bn, R("amount")), or_threw(max_of, nr, R("amount")));
  EXPECT_EQ(or_threw(min_of, bn, R("amount")), or_threw(min_of, nr, R("amount")));
  EXPECT_EQ(or_threw(sum_values, bn, R("amount")), or_threw(sum_values, nr, R("amount")));
  EXPECT_EQ(or_threw(sorted_head, bn, R("cfg")), or_threw(sorted_head, nr, R("cfg")));

  // no values: a held blank node without the property, and a blank node not held
  for(auto const& s: {bn, unheld}) {
    RDFTTYPE const p = s == bn ? R("absent") : R("amount");
    EXPECT_TRUE(null(or_threw(max_of, s, p))) << s << " max_of " << p;
    EXPECT_TRUE(null(or_threw(min_of, s, p))) << s << " min_of " << p;
    EXPECT_TRUE(null(or_threw(sum_values, s, p))) << s << " sum_values " << p;
    EXPECT_TRUE(null(or_threw(join_values, s, p))) << s << " join_values " << p;
  }
  EXPECT_TRUE(null(or_threw(sorted_head, unheld, R("cfg"))));

  // a property the session does not hold names no value: null (2026-12-13; until then it
  // threw, as for a named subject); a property that is not a resource still throws
  EXPECT_TRUE(null(or_threw(max_of, bn, R("nowhere"))));
  EXPECT_TRUE(null(or_threw(sum_values, unheld, R("nowhere"))));
  EXPECT_TRUE(threw(or_threw(min_of, bn, RDFTTYPE(rdf::LString("amount")))));
}


// `and` and `or` read each operand as a filter does (2026-12-11): a number is true when
// it is not zero; text by rdf::parse_bool, empty text not true, and text outside the
// spellings of a bool an exception and a null result; a resource, a blank node, a date
// and a datetime true; null not true. The result is 1, 0 or null. Earlier on 2026-12-11
// (jetstore#2829) a resource, a blank node, a date and a datetime were not true; before
// that any text that was not empty was true and any pair that was not two numbers or two
// texts was 0, so "false" and "false" was 1, and 1 or null was 0.
//
// The right operand is not evaluated when the left one decides: for `and` a left operand
// that is not true, for `or` one that is true, and for both one that raised an exception.
TEST(LogicalOperators, AndAndOrFollowTheTruthSpecification) {
  SessionRow sr;
  auto cst = [](RDFTTYPE v) { return create_expr_cst(v); };
  // a right operand that throws whenever it is evaluated in a session's rule
  auto boom = create_expr_unary_operator<RaiseExceptionVisitor>(0, cst(rdf::LString("evaluated")));
  auto eval = [&](ExprBasePtr e) -> RDFTTYPE {
    try { return e->eval(nullptr, sr.row.get()); }
    catch(std::exception const& ex) { return rdf::LString(std::string("threw: ") + ex.what()); }
  };
  auto threw = [](RDFTTYPE r) { auto const* t = boost::get<rdf::LString>(&r); return t and t->data.rfind("threw:", 0) == 0; };
  auto and_of = [&](RDFTTYPE l, ExprBasePtr r) { return eval(create_expr_binary_operator<AndVisitor>(0, cst(l), r)); };
  auto or_of = [&](RDFTTYPE l, ExprBasePtr r) { return eval(create_expr_binary_operator<OrVisitor>(0, cst(l), r)); };
  RDFTTYPE const T = rdf::True();
  RDFTTYPE const F = rdf::False();
  RDFTTYPE const N = rdf::Null();
  auto S = [](char const* t) { return RDFTTYPE(rdf::LString(t)); };

  std::vector<RDFTTYPE> const not_true = {
    rdf::Null(),
    rdf::LInt32(0), rdf::LUInt32(0), rdf::LInt64(0), rdf::LUInt64(0), rdf::LDouble(0),
    S(""), S("  "), S("false"), S("F"), S(" no "), S("0"),
  };
  std::vector<RDFTTYPE> const is_true = {
    rdf::NamedResource("r"), rdf::BlankNode(3), rdf::LDate(rdf::date(2025, 1, 1)),
    rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00")),
    rdf::LInt32(1), rdf::LUInt32(2), rdf::LInt64(-3), rdf::LUInt64(4), rdf::LDouble(0.5),
    rdf::LDouble(std::numeric_limits<double>::quiet_NaN()),
    S("true"), S("T"), S(" Yes "), S("y"), S("1"),
  };
  std::vector<RDFTTYPE> const not_a_bool = {S("x"), S("maybe"), S("2"), S("-1")};

  // the short circuit, operand by operand
  for(auto const& l: not_true) {
    EXPECT_EQ(and_of(l, boom), F) << l << " and ... is not evaluated";
    EXPECT_TRUE(threw(or_of(l, boom))) << l << " or ... is evaluated";
  }
  for(auto const& l: is_true) {
    EXPECT_TRUE(threw(and_of(l, boom))) << l << " and ... is evaluated";
    EXPECT_EQ(or_of(l, boom), T) << l << " or ... is not evaluated";
  }
  for(auto const& l: not_a_bool) {
    EXPECT_EQ(and_of(l, boom), N) << l << " and ... is null, not evaluated";
    EXPECT_EQ(or_of(l, boom), N) << l << " or ... is null, not evaluated";
  }

  // the table, row by row: the expected result from each operand's truth, and the
  // expression against it and against the visitor applied to both operands
  enum Kind { kFalse, kTrue, kError };
  std::vector<std::pair<RDFTTYPE, Kind>> grid;
  for(auto const& v: not_true) grid.emplace_back(v, kFalse);
  for(auto const& v: is_true) grid.emplace_back(v, kTrue);
  for(auto const& v: not_a_bool) grid.emplace_back(v, kError);
  auto result = [&](Kind k) { return k == kTrue ? T : k == kFalse ? F : N; };
  AndVisitor and_table(nullptr, sr.row.get());
  OrVisitor or_table(nullptr, sr.row.get());
  for(auto const& [l, lk]: grid) {
    for(auto const& [r, rk]: grid) {
      RDFTTYPE const and_expected = lk == kError ? N : lk == kFalse ? F : result(rk);
      RDFTTYPE const or_expected = lk == kError ? N : lk == kTrue ? T : result(rk);
      EXPECT_EQ(and_of(l, cst(r)), and_expected) << l << " and " << r;
      EXPECT_EQ(or_of(l, cst(r)), or_expected) << l << " or " << r;
      EXPECT_EQ(boost::apply_visitor(and_table, l, r), and_expected) << l << " and " << r << ", the visitor";
      EXPECT_EQ(boost::apply_visitor(or_table, l, r), or_expected) << l << " or " << r << ", the visitor";
    }
  }

  // the cases whose result changed on 2026-12-11
  EXPECT_EQ(and_of(S("false"), cst(S("false"))), F);   // was 1: text not empty
  EXPECT_EQ(and_of(S("yes"), cst(rdf::LInt32(1))), T);  // was 0: text with a number
  EXPECT_EQ(or_of(rdf::LInt32(1), cst(rdf::Null())), T); // was 0: a number with null
  EXPECT_EQ(or_of(rdf::LInt32(1), cst(S("x"))), T);     // was 0; "x" is not evaluated
  EXPECT_EQ(and_of(rdf::LInt32(1), cst(S("x"))), N);    // was 0; "x" is not a bool
  EXPECT_EQ(or_of(S("no"), cst(S(""))), F);             // was 1: text not empty
  // and later the same day, a resource, a blank node, a date and a datetime: true, as a
  // filter reads them
  EXPECT_EQ(or_of(rdf::LInt32(0), cst(rdf::NamedResource("r"))), T);  // was 0
  EXPECT_EQ(and_of(rdf::LDate(rdf::date(2025, 1, 1)), cst(rdf::LInt32(1))), T);  // was 0
  EXPECT_EQ(and_of(rdf::BlankNode(3), cst(rdf::Null())), F);  // null is not true
  // and a result that did not
  EXPECT_EQ(and_of(rdf::LInt32(2), cst(rdf::LDouble(0.5))), T);

  // the guard of the report: (is_literal ?x) and ((trim ?x) == "") with ?x not a literal
  for(auto const& x: {RDFTTYPE(rdf::NamedResource("r")), RDFTTYPE(rdf::BlankNode(3))}) {
    auto trimmed_is_empty = create_expr_binary_operator<EqVisitor>(0,
      create_expr_unary_operator<TrimVisitor>(0, cst(x)), cst(rdf::LString("")));
    auto guarded = create_expr_binary_operator<AndVisitor>(0,
      create_expr_unary_operator<IsLiteralVisitor>(0, cst(x)), trimmed_is_empty);
    EXPECT_EQ(eval(guarded), F) << x;
  }
}


// exp, ln and pow (2026-12-10): a number of any type is read as a double and the result
// is a double; a result that is not a finite double is null, and so is an operand that
// is not a number, with a row or without.
TEST(ArithmeticTypes, ExpLnAndPow) {
  SessionRow sr;
  ExpVisitor exp_op(nullptr, sr.row.get());
  LnVisitor ln_op(nullptr, sr.row.get());
  PowVisitor pow_op(nullptr, sr.row.get());
  auto D = [](double v) { return RDFTTYPE(rdf::LDouble(v)); };
  auto null = [](RDFTTYPE r) { return r.which() == rdf::rdf_null_t; };
  auto dbl = [](RDFTTYPE r) { auto const* d = boost::get<rdf::LDouble>(&r); return d ? d->data : -12345.0; };
  double const inf = std::numeric_limits<double>::infinity();
  double const nan = std::numeric_limits<double>::quiet_NaN();

  // every number type is read as a double, and the result is a double
  std::vector<RDFTTYPE> const twos = {rdf::LInt32(2), rdf::LUInt32(2), rdf::LInt64(2), rdf::LUInt64(2), rdf::LDouble(2)};
  for(auto const& two: twos) {
    EXPECT_EQ(or_threw(exp_op, two), D(std::exp(2.0))) << "exp " << two;
    EXPECT_EQ(or_threw(ln_op, two), D(std::log(2.0))) << "ln " << two;
    EXPECT_EQ(or_threw(pow_op, two, RDFTTYPE(rdf::LInt32(3))), D(8)) << two << " pow 3";
    EXPECT_EQ(or_threw(pow_op, RDFTTYPE(rdf::LDouble(1.5)), two), D(2.25)) << "1.5 pow " << two;
  }
  // values
  EXPECT_EQ(or_threw(exp_op, RDFTTYPE(rdf::LInt32(0))), D(1));
  EXPECT_EQ(or_threw(ln_op, RDFTTYPE(rdf::LInt32(1))), D(0));
  EXPECT_DOUBLE_EQ(dbl(or_threw(ln_op, or_threw(exp_op, RDFTTYPE(rdf::LDouble(1.25))))), 1.25);
  EXPECT_DOUBLE_EQ(dbl(or_threw(exp_op, RDFTTYPE(rdf::LInt32(1)))), 2.718281828459045);
  EXPECT_DOUBLE_EQ(dbl(or_threw(ln_op, RDFTTYPE(rdf::LInt32(10)))), 2.302585092994046);
  EXPECT_EQ(or_threw(pow_op, RDFTTYPE(rdf::LInt32(2)), RDFTTYPE(rdf::LInt32(-1))), D(0.5));
  EXPECT_EQ(or_threw(pow_op, RDFTTYPE(rdf::LInt32(4)), RDFTTYPE(rdf::LDouble(0.5))), D(2));
  EXPECT_EQ(or_threw(pow_op, RDFTTYPE(rdf::LInt32(0)), RDFTTYPE(rdf::LInt32(0))), D(1));
  EXPECT_EQ(or_threw(pow_op, RDFTTYPE(rdf::LInt32(-2)), RDFTTYPE(rdf::LInt32(3))), D(-8));
  EXPECT_EQ(or_threw(pow_op, RDFTTYPE(rdf::LDouble(-2)), RDFTTYPE(rdf::LDouble(2))), D(4));
  EXPECT_DOUBLE_EQ(dbl(or_threw(pow_op, RDFTTYPE(rdf::LDouble(1.25)), RDFTTYPE(rdf::LDouble(0.4)))), std::pow(1.25, 0.4));
  EXPECT_EQ(or_threw(exp_op, RDFTTYPE(rdf::LDouble(-inf))), D(0));   // finite

  // a result that is not a finite double is null
  for(auto const& x: {RDFTTYPE(rdf::LInt32(0)), RDFTTYPE(rdf::LDouble(0)), RDFTTYPE(rdf::LInt32(-1)),
      RDFTTYPE(rdf::LDouble(-0.5)), RDFTTYPE(rdf::LDouble(inf)), RDFTTYPE(rdf::LDouble(nan))}) {
    EXPECT_TRUE(null(or_threw(ln_op, x))) << "ln " << x;
  }
  for(auto const& x: {RDFTTYPE(rdf::LInt32(1000)), RDFTTYPE(rdf::LDouble(inf)), RDFTTYPE(rdf::LDouble(nan))}) {
    EXPECT_TRUE(null(or_threw(exp_op, x))) << "exp " << x;
  }
  EXPECT_TRUE(null(or_threw(pow_op, RDFTTYPE(rdf::LInt32(-8)), RDFTTYPE(rdf::LDouble(1.0 / 3)))));
  EXPECT_TRUE(null(or_threw(pow_op, RDFTTYPE(rdf::LInt32(0)), RDFTTYPE(rdf::LInt32(-1)))));
  EXPECT_TRUE(null(or_threw(pow_op, RDFTTYPE(rdf::LInt32(10)), RDFTTYPE(rdf::LInt32(400)))));
  EXPECT_TRUE(null(or_threw(pow_op, RDFTTYPE(rdf::LDouble(nan)), RDFTTYPE(rdf::LInt32(2)))));

  // an operand that is not a number is null, either operand of pow, with a row or without
  std::vector<RDFTTYPE> const others = {rdf::Null(), rdf::LString("2"), rdf::LString(""), rdf::NamedResource("r"),
    rdf::BlankNode(3), rdf::LDate(rdf::date(2025, 1, 1)), rdf::LDatetime(rdf::parse_datetime("2025-01-01T10:00:00"))};
  ExpVisitor exp_no_row(nullptr, nullptr);
  for(auto const& x: others) {
    EXPECT_TRUE(null(or_threw(exp_op, x))) << "exp " << x;
    EXPECT_TRUE(null(or_threw(exp_no_row, x))) << "exp " << x << " with no row";
    EXPECT_TRUE(null(or_threw(ln_op, x))) << "ln " << x;
    EXPECT_TRUE(null(or_threw(pow_op, x, RDFTTYPE(rdf::LInt32(2))))) << x << " pow 2";
    EXPECT_TRUE(null(or_threw(pow_op, RDFTTYPE(rdf::LInt32(2)), x))) << "2 pow " << x;
  }
}


}   // namespace
}   // namespace jets::rdf
