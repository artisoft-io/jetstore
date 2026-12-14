#ifndef JETS_RETE_EXPR_OP_RESOURCES_H
#define JETS_RETE_EXPR_OP_RESOURCES_H

#include <cctype>
#include <cstdint>
#include <type_traits>
#include <algorithm>
#include <string>
#include <memory>
#include <utility>
#include <regex>

#include <boost/numeric/conversion/cast.hpp>

#include "../rdf/rdf_types.h"
#include "../rete/rete_err.h"
#include "../rete/beta_row.h"
#include "../rete/rete_session.h"

// This file contains basic operator used in rule expression 
// see ExprUnaryOp and ExprBinaryOp classes.
namespace jets::rete {

inline int setup_callback_for_visitors(ReteSession * rs, int vertex, ExprBase::ExprDataType && rhs)
{
  auto * rdf_session_p = rs->rdf_session();
  auto p_filter = get_resource(rs, std::forward<ExprBase::ExprDataType>(rhs));
  if(not p_filter) {
      return 0;
  }
  auto cb = create_rete_callback_for_visitors(rs, vertex, p_filter);
  rdf_session_p->asserted_graph()->register_callback(cb);
  rdf_session_p->inferred_graph()->register_callback(cb);
  return 0;
}

using RDFTTYPE = rdf::RdfAstType;

// The subject of exist, exist_not and size_of as the session's node: a named resource
// by its name, a blank node by its key. A blank node is the subject of a row that
// multi_lookup or multi_lookup_rand serves (jets/rete/lookup_sql_helper.cc), and of any
// other node the session makes with RManager::create_bnode. Until 2026-12-10 the three
// operators took a named resource only, and a blank node fell to their catch-all,
// which threw "Invalid arguments for exist_not" in a session's rule and failed the
// session. nullptr when the session holds no such node: exist is then false,
// exist_not true and size_of 0, as for a named resource it does not hold.
//
// A null subject, a lookup that found no row say, or a null operand on either side, is
// null in, null out (2026-12-11): until then it fell to the catch-all, which threw
// "Invalid arguments for exist_not" in a session's rule and failed the session. Not
// false, true and 0: the graph refuses only a missing node (rdf_graph::insert), and null
// is a node, so a consequent whose subject evaluates to null, a variable bound to a
// lookup row's NULL cell say, asserts a triple with a null subject, and an answer read
// from the graph would depend on whether some rule had done so.
inline rdf::r_index
subject_node(ReteSession * rs, rdf::NamedResource const& s)
{
  return rs->rdf_session()->rmgr()->get_resource(s.name);
}
inline rdf::r_index
subject_node(ReteSession * rs, rdf::BlankNode const& s)
{
  return rs->rdf_session()->rmgr()->get_bnode(s.key);
}

// CreateEntityVisitor
// --------------------------------------------------------------------------------------
struct CreateEntityVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public MintsResource
{
  CreateEntityVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  CreateEntityVisitor(): rs(nullptr), br(nullptr) {}
  template<class T> RDFTTYPE operator()(T lhs) const {if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("Invalid arguments for create_entity: ("<<lhs<<")");};
  RDFTTYPE operator()(rdf::RDFNull)const{return rdf::Null();}   // null in, null out, since 2026-12-11

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return rdf::NamedResource{ this->create_entity(lhs.data==0 ? "":std::to_string(lhs.data)) };}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return rdf::NamedResource{ this->create_entity(lhs.data==0 ? "":std::to_string(lhs.data)) };}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return rdf::NamedResource{ this->create_entity(lhs.data==0 ? "":std::to_string(lhs.data)) };}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return rdf::NamedResource{ this->create_entity(lhs.data==0 ? "":std::to_string(lhs.data)) };}
  RDFTTYPE operator()(rdf::LDouble lhs)const{return rdf::NamedResource{ this->create_entity(lhs.data==0 ? "":rdf::double_to_text(lhs.data)) };}
  RDFTTYPE operator()(rdf::LString lhs)const{return rdf::NamedResource{ this->create_entity(lhs.data) };}

  std::string
  create_entity(std::string key)const
  {
    auto sess = this->rs->rdf_session();
    auto rmgr = sess->rmgr();
    if(key.empty()) key = rdf::create_uuid();
    auto entity = rmgr->create_resource(key);
    auto jets_key = rmgr->jets()->jets__key;
    // Inserted through the rete session so that, in a consequent, the jets:key
    // triple is recorded on the beta row with the consequent triple and retracted
    // with it, rather than re-inserted when the row is retracted.
    this->rs->insert_inferred_for(this->br, rdf::Triple(entity, jets_key, rmgr->create_literal(key)));
    return key;
  }

  ReteSession * rs;
  BetaRow const* br;
};

// CreateLiteralVisitor
// --------------------------------------------------------------------------------------
struct CreateLiteralVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  CreateLiteralVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  CreateLiteralVisitor(): rs(nullptr), br(nullptr) {}
  template<class T> RDFTTYPE operator()(T lhs) const {if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("Invalid arguments for create_literal: ("<<lhs<<")");};
  RDFTTYPE operator()(rdf::RDFNull)const{return rdf::Null();}   // null in, null out, since 2026-12-11

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LDouble lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LString lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LDate lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LDatetime lhs)const{return lhs;}

  ReteSession * rs;
  BetaRow const* br;
};

// CreateResourceVisitor
// --------------------------------------------------------------------------------------
// The NamedResource it returns is a value: the session's resource manager does not hold
// it until a consequent asserts a triple with it as a term (F_expr::to_r_index, then
// RManager::insert_rdfast, alpha_functors.h). Use it as a consequent's term. Given as an
// operand to another operator in the same expression, the resource exists only if the
// session already held it, so exist gives false, size_of 0, and an aggregate reads it as
// a resource with no triple, null (get_aggregate_operands; until 2026-12-13 it threw).
// Documented rather than changed: no workspace does that.
struct CreateResourceVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  CreateResourceVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  CreateResourceVisitor(): rs(nullptr), br(nullptr) {}
  template<class T> RDFTTYPE operator()(T lhs) const {if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("Invalid arguments for create_resource: ("<<lhs<<")");};
  RDFTTYPE operator()(rdf::RDFNull)const{return rdf::Null();}   // null in, null out, since 2026-12-11

  RDFTTYPE operator()(rdf::LInt32 lhs)const{return rdf::NamedResource(std::to_string(lhs.data));}
  RDFTTYPE operator()(rdf::LString lhs)const{return rdf::NamedResource(lhs.data);}

  ReteSession * rs;
  BetaRow const* br;
};

// CreateUUIDResourceVisitor
// --------------------------------------------------------------------------------------
// As CreateResourceVisitor: the resource is registered when a consequent asserts it, so
// as an operand of another operator in the same expression it does not exist yet (a new
// uuid is never already held): exist gives false, size_of 0, and an aggregate throws.
struct CreateUUIDResourceVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public MintsResource
{
  CreateUUIDResourceVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  CreateUUIDResourceVisitor(): rs(nullptr), br(nullptr) {}
  template<class T> RDFTTYPE operator()(T lhs) const {if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("Invalid arguments for create_uuid_resource: ("<<lhs<<")");};
  // null in, null out, since 2026-12-11: until then it threw in a session's rule, which
  // failed the session; a resource, a blank node, a date and a datetime still throw
  RDFTTYPE operator()(rdf::RDFNull)const{return rdf::Null();}

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return rdf::NamedResource(rdf::create_uuid());}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return rdf::NamedResource(rdf::create_uuid());}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return rdf::NamedResource(rdf::create_uuid());}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return rdf::NamedResource(rdf::create_uuid());}
  RDFTTYPE operator()(rdf::LDouble lhs)const{return rdf::NamedResource(rdf::create_uuid());}
  RDFTTYPE operator()(rdf::LString lhs)const{return rdf::NamedResource(rdf::create_uuid());}

  ReteSession * rs;
  BetaRow const* br;
};

// ExistVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct ExistVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  ExistVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(any_null_v<T, U>) return rdf::Null();   // null in, null out: see subject_node
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for exist: ("<<lhs<<", "<<rhs<<")");
  }

  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->exist(subject_node(this->rs, lhs), rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->exist(subject_node(this->rs, lhs), rhs);}

  RDFTTYPE exist(rdf::r_index subject, rdf::NamedResource const& rhs)const
  {
    auto * sess = this->rs->rdf_session();
    auto predicate = sess->rmgr()->get_resource(rhs.name);
    if(not subject or not predicate) return rdf::LInt32(0);
    auto objp = sess->get_object(subject, predicate);
    return rdf::LInt32(objp != nullptr);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    // VLOG(40)<<"ExistVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";
    return setup_callback_for_visitors(rs, vertex, std::forward<ExprBase::ExprDataType>(rhs));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// ExistNotVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct ExistNotVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  ExistNotVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(any_null_v<T, U>) return rdf::Null();   // null in, null out: see subject_node
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for exist_not: ("<<lhs<<", "<<rhs<<")");
  }

  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->exist_not(subject_node(this->rs, lhs), rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->exist_not(subject_node(this->rs, lhs), rhs);}

  RDFTTYPE exist_not(rdf::r_index subject, rdf::NamedResource const& rhs)const
  {
    auto * sess = this->rs->rdf_session();
    auto predicate = sess->rmgr()->get_resource(rhs.name);
    if(not subject or not predicate) return rdf::LInt32(1);
    auto objp = sess->get_object(subject, predicate);
    return rdf::LInt32(objp == nullptr);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    // VLOG(40)<<"ExistNotVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";
    return setup_callback_for_visitors(rs, vertex, std::forward<ExprBase::ExprDataType>(rhs));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// SizeOfVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct SizeOfVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  SizeOfVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(any_null_v<T, U>) return rdf::Null();   // null in, null out: see subject_node
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for size_of: ("<<lhs<<", "<<rhs<<")");
  }

  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->size_of(subject_node(this->rs, lhs), rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->size_of(subject_node(this->rs, lhs), rhs);}

  RDFTTYPE size_of(rdf::r_index subject, rdf::NamedResource const& rhs)const
  {
    auto * sess = this->rs->rdf_session();
    auto predicate = sess->rmgr()->get_resource(rhs.name);
    if(not subject or not predicate) return rdf::LInt32(0);
    auto itor = sess->find(subject, predicate, rdf::make_any());
    int size = 0;
    while(not itor.is_end()) {
      ++size;
      itor.next();
    }
    return rdf::LInt32(size);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    VLOG(40)<<"SizeOfVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";
    return setup_callback_for_visitors(rs, vertex, std::forward<ExprBase::ExprDataType>(rhs));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// IsLiteralVisitor
// --------------------------------------------------------------------------------------
struct IsLiteralVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  IsLiteralVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}

  RDFTTYPE operator()(rdf::RDFNull       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::BlankNode     lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::NamedResource lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LInt32        lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LUInt32       lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LInt64        lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LUInt64       lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LDouble       lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LString       lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LDate         lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LDatetime     lhs)const{return rdf::LInt32(1);}

  ReteSession * rs;
  BetaRow const* br;
};

// IsNullVisitor
// --------------------------------------------------------------------------------------
struct IsNullVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  IsNullVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}

  RDFTTYPE operator()(rdf::RDFNull       lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::BlankNode     lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::NamedResource lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LInt32        lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LUInt32       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LInt64        lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LUInt64       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LDouble       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LString       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LDate         lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LDatetime     lhs)const{return rdf::LInt32(0);}

  ReteSession * rs;
  BetaRow const* br;
};

// IsResourceVisitor
// --------------------------------------------------------------------------------------
struct IsResourceVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  IsResourceVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}

  RDFTTYPE operator()(rdf::RDFNull       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::BlankNode     lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::NamedResource lhs)const{return rdf::LInt32(1);}
  RDFTTYPE operator()(rdf::LInt32        lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LUInt32       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LInt64        lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LUInt64       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LDouble       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LString       lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LDate         lhs)const{return rdf::LInt32(0);}
  RDFTTYPE operator()(rdf::LDatetime     lhs)const{return rdf::LInt32(0);}

  ReteSession * rs;
  BetaRow const* br;
};

// RaiseExceptionVisitor
// --------------------------------------------------------------------------------------
struct RaiseExceptionVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  RaiseExceptionVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}

  RDFTTYPE operator()(rdf::RDFNull       lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("null");}
  RDFTTYPE operator()(rdf::BlankNode     lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("blank-node");}
  RDFTTYPE operator()(rdf::NamedResource lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.name);}
  RDFTTYPE operator()(rdf::LInt32        lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LUInt32       lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LInt64        lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LUInt64       lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LDouble       lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LString       lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LDate         lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}
  RDFTTYPE operator()(rdf::LDatetime     lhs)const{if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION(lhs.data);}

  ReteSession * rs;
  BetaRow const* br;
};


} // namespace jets::rete
#endif // JETS_RETE_EXPR_OP_RESOURCES_H
