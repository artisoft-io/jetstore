#ifndef JETS_RETE_EXPR_H
#define JETS_RETE_EXPR_H

#include <type_traits>
#include <string>
#include <memory>
#include <utility>
#include <vector>

#include <glog/logging.h>
#include "boost/variant.hpp"
#include <boost/variant/detail/apply_visitor_unary.hpp>

#include "../rdf/rdf_types.h"
#include "../rete/node_vertex.h"
#include "../rete/beta_row.h"

// This file contains the classes for rule expression.
// Abstract class hierarchy for representing an expression.
// Expression are used as:
//  - filter component of antecedent terms.
//  - object compoent of consequent terms.
// These classes are designed with consideration of expression evaluation speed and not
// building and manipulating the expression syntax tree.
// The expression parsing and transformation to it's final extression tree is done in the rule compiler.
namespace jets::rete {
// //////////////////////////////////////////////////////////////////////////////////////
// ExprBase class -- Abstract base class for an expression tree
// --------------------------------------------------------------------------------------
// Definition of ExprBasePtr is in node_vertex.h
class ReteSession;

// raise_exception records a rule-time error in the session as
// (jets:iState jets:exception "msg"), as substring_of does
// (expr_op_strings.h); the rule set carries on and the pipeline reports the
// exception under its on_error policy.
// Defined in rete_session.cc, where ReteSession is complete.
void raise_exception(ReteSession * rs, std::string const& msg);

// Truth is how a rule reads a value as a bool, and TruthOf is the one function that reads
// it, for a filter (truth_of), for each operand of `and` and `or`, and for `not`
// (expr_op_logics.h), so the four read every value alike (2026-12-13; until then a filter
// and `and`/`or` each had their own copy of one table, and `not` a third):
//  - a number is True when it is not zero, a NaN included, and False when it is zero;
//  - a named resource, a blank node, a date and a datetime are True;
//  - text is read with rdf::parse_bool: its spellings of true are True and of false
//    False; empty or blank text is Null, as null is (2026-12-13); any other text raises
//    a jets:exception naming it and is Error;
//  - null is Null.
// A filter passes on True only. `and` and `or` read Null as not true, as False, and give
// null on Error; `not` gives 0 for True, 1 for False, and null for Null and Error.
enum class Truth { False, True, Null, Error };

struct TruthOf: public boost::static_visitor<Truth>
{
  explicit TruthOf(ReteSession * rs): rs(rs) {}
  Truth operator()(rdf::RDFNull const&)const{return Truth::Null;}
  Truth operator()(rdf::LString const& v)const
  {
    switch(rdf::parse_bool(v.data)) {
    case rdf::ParsedBool::True:  return Truth::True;
    case rdf::ParsedBool::False: return Truth::False;
    case rdf::ParsedBool::Null:  return Truth::Null;
    default:
      raise_exception(rs, "error: a rule tested text for truth: " + rdf::not_a_bool_message(v.data));
      return Truth::Error;
    }
  }
  // every other type as rdf::to_bool_visitor reads it
  template<class T> Truth operator()(T const& v)const{return rdf::to_bool_visitor()(v) ? Truth::True : Truth::False;}
  ReteSession * rs;
};

inline Truth
truth_value(ReteSession * rs, rdf::RdfAstType const& v)
{
  return boost::apply_visitor(TruthOf(rs), v);
}

// truth_of is v's truth when a rule's filter tests it: true for Truth::True only. ok is
// false for Truth::Error, text outside the spellings of a bool, whose exception TruthOf
// raised, and the caller turns that into a null result.
inline bool
truth_of(ReteSession * rs, rdf::RdfAstType const& v, bool & ok)
{
  auto const t = truth_value(rs, v);
  ok = t != Truth::Error;
  return t == Truth::True;
}

// Utility function for operators that need to get a graph rdf::r_index.
// A name the session does not hold maps to nullptr: a resource built by
// create_resource or create_uuid_resource and not yet asserted is one.
inline 
std::pair<rdf::r_index, rdf::r_index>
get_resources(rdf::RManager *rmgr, std::string const& lhs, std::string const& rhs)
{
  auto * l = rmgr->get_resource(lhs);
  auto * r = rmgr->get_resource(rhs);
  return {l, r};
}

// ExprBase - Abstract base class for an expression tree
// The expression tree is performing operation on rdf::RdfAstType
// which is the rdf variant type
class ExprBase {
 public:
  using ExprDataType = rdf::RdfAstType;

  ExprBase(): key(-1) {}
  explicit ExprBase(int key): key(key) {}
  virtual ~ExprBase() {}

  /**
   * @brief Register callback with graph
   * 
   * Applicable to operator having predicates as argument
   * that need to participate to the truth maintenance
   * e.g. operators exists and exists_not
   * 
   * Only some binary operator do participate to the truth maintenance
   * 
   * @param rete_session 
   * @param vertex of the rule term (node_vertex) where the filter is attached to
   * @return int 
   */
  virtual int
  register_callback(ReteSession * rete_session, int vertex)const
  {
    return 0;
  }

  virtual ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const=0;

  /**
   * @brief True when an operator in the tree mints a resource: create_entity,
   * create_uuid_resource, range, lookup_rand or multi_lookup_rand.
   *
   * Evaluating such an expression a second time gives a different resource, so a
   * consequent carrying one records the triples it inferred on its beta row, and
   * retraction replays that record instead of evaluating the expression again (see
   * ReteSession::compute_consequent_triples). Operators that read the graph -- exist,
   * size_of, the aggregates -- are not in the set: they mint nothing, and their
   * consequents record for the reason reads_graph gives.
   */
  virtual bool
  mints_resource()const
  {
    return false;
  }

  /**
   * @brief True when an operator in the tree reads the graph: exist, exist_not,
   * size_of, the aggregates (min_of, max_of, sorted_head, sum_values, join_values),
   * lookup or multi_lookup.
   *
   * Evaluating such an expression after the graph has moved gives a different value,
   * so a consequent holding one records what it inferred, as a minting one does, and
   * retraction replays the record rather than recomputing it. The wide predicate of
   * 1d993844 (is_row_pure) is (not mints_resource() and not reads_graph()).
   */
  virtual bool
  reads_graph()const
  {
    return false;
  }

  inline bool
  eval_filter(ReteSession * rete_session, BetaRow const* beta_row)const
  {
    auto result = eval(rete_session, beta_row);
    bool ok;
    return truth_of(rete_session, result, ok);
  }
  virtual std::ostream & describe(std::ostream & out)const=0;

  int key;
};

inline std::ostream & operator<<(std::ostream & out, ExprBasePtr node)
{
  if(not node) out << "NULL";
  else {
    node->describe(out);
  }
  return out;
}

// Marker base for an operator visitor that mints a resource, so evaluating it twice
// gives two different results. An ExprBinaryOp or ExprUnaryOp over such a visitor
// reports mints_resource() true.
struct MintsResource {};

template<class Op>
inline constexpr bool op_mints_resource = std::is_base_of_v<MintsResource, Op>;

// Marker base for an operator visitor that reads the graph, so evaluating it after the
// graph has moved gives a different result. An ExprBinaryOp or ExprUnaryOp over such a
// visitor reports reads_graph() true.
struct ReadsGraph {};

template<class Op>
inline constexpr bool op_reads_graph = std::is_base_of_v<ReadsGraph, Op>;

// Marker base for a binary operator visitor whose left operand may decide its result:
// `and` and `or`. Such a visitor has a static member
//     std::optional<rdf::RdfAstType> left_decides(ReteSession * rs, rdf::RdfAstType const& lhs)
// that returns the result when the left operand decides it, whatever the right operand
// is, and nullopt otherwise. ExprBinaryOp then does not evaluate the right operand
// (expr_impl.h), so a right operand that would throw, or record a jets:exception, is
// guarded by a left operand that decides. It must return exactly what the visitor gives
// for that left operand and any right one, and record what the visitor records for the
// left operand: skipping the right operand changes no result. rs is where a left operand
// that is text outside the spellings of a bool records its jets:exception (2026-12-11).
struct ShortCircuits {};

template<class Op>
inline constexpr bool op_short_circuits = std::is_base_of_v<ShortCircuits, Op>;

// Whether any of the types is rdf::RDFNull. The catch-all of an operator that gives null
// for a null operand, null in, null out, tests it before throwing on a type it does not
// take (2026-12-11, for the binary string operators and the aggregates).
template<class... T>
inline constexpr bool any_null_v = (std::is_same_v<T, rdf::RDFNull> or ...);

// Utility class for operator visitor that don't need to register callbacks
// for truth maintenance
struct NoCallbackNeeded
{
  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    return 0;
  }
};

// Implementation Classes
// ======================================================================================
// ExprConjunction
// --------------------------------------------------------------------------------------
class ExprConjunction: public ExprBase {
 public:
  using ExprBase::ExprDataType;
  using data_type = std::vector<ExprBasePtr>;

  // ExprConjunction(data_type v): ExprBase(), data_(std::move(v)) {}
  explicit ExprConjunction(data_type const&v): ExprBase(), data_(v) {}
  explicit ExprConjunction(data_type &&v): ExprBase(), data_(std::forward<data_type>(v)) {}
  virtual ~ExprConjunction() {}

  int
  register_callback(ReteSession * rete_session, int vertex)const override
  {
    for(auto const& item: this->data_) {
      item->register_callback(rete_session, vertex);
    }
    return 0;
  }

  bool
  mints_resource()const override
  {
    for(auto const& item: this->data_) {
      if(item->mints_resource()) return true;
    }
    return false;
  }

  bool
  reads_graph()const override
  {
    for(auto const& item: this->data_) {
      if(item->reads_graph()) return true;
    }
    return false;
  }

  ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const override;

  std::ostream & 
  describe(std::ostream & out)const override
  {
    out << "conjunction("<< this->key << ")";
    return out;
  }

 private:
  
  data_type data_;
};
inline ExprBasePtr 
create_expr_conjunction(typename ExprConjunction::data_type const&v)
{
  return std::make_shared<ExprConjunction>(v);
}
inline ExprBasePtr 
create_expr_conjunction(typename ExprConjunction::data_type &&v)
{
  return std::make_shared<ExprConjunction>(std::forward<typename ExprConjunction::data_type>(v));
}

// ExprDisjunction
// --------------------------------------------------------------------------------------
class ExprDisjunction: public ExprBase {
 public:
  using ExprBase::ExprDataType;
  using data_type = std::vector<ExprBasePtr>;

  explicit ExprDisjunction(data_type const&v): ExprBase(), data_(v) {}
  explicit ExprDisjunction(data_type &&v): ExprBase(), data_(std::forward<data_type>(v)) {}
  virtual ~ExprDisjunction() {}

  int
  register_callback(ReteSession * rete_session, int vertex)const override
  {
    for(auto const& item: this->data_) {
      item->register_callback(rete_session, vertex);
    }
    return 0;
  }

  bool
  mints_resource()const override
  {
    for(auto const& item: this->data_) {
      if(item->mints_resource()) return true;
    }
    return false;
  }

  bool
  reads_graph()const override
  {
    for(auto const& item: this->data_) {
      if(item->reads_graph()) return true;
    }
    return false;
  }

  // defined in expr_impl.h
  ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const override;

  std::ostream & 
  describe(std::ostream & out)const override
  {
    out << "disjunction("<< this->key << ")";
    return out;
  }

 private:
  data_type data_;
};
inline ExprBasePtr 
create_expr_disjunction(typename ExprDisjunction::data_type const&v)
{
  return std::make_shared<ExprDisjunction>(v);
}
inline ExprBasePtr 
create_expr_disjunction(typename ExprDisjunction::data_type &&v)
{
  return std::make_shared<ExprDisjunction>(std::forward<typename ExprDisjunction::data_type>(v));
}

// ExprCst
// --------------------------------------------------------------------------------------
class ExprCst: public ExprBase {
 public:
  using ExprBase::ExprDataType;
  using data_type = ExprDataType;

  explicit ExprCst(data_type const&v): ExprBase(), data_(v) {}
  explicit ExprCst(data_type &&v): ExprBase(), data_(std::forward<data_type>(v)) {}
  virtual ~ExprCst() {}

  // defined in expr_impl.h
  ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const override;

  std::ostream & 
  describe(std::ostream & out)const override
  {
    out << "cst("<< this->data_ << ")";
    return out;
  }

  // the constant, for the factory, which reads the table a lookup operator names
  data_type const&
  data()const
  {
    return this->data_;
  }

 private:
  data_type data_;
};
inline ExprBasePtr 
create_expr_cst(typename ExprCst::data_type const&v)
{
  return std::make_shared<ExprCst>(v);
}
inline ExprBasePtr 
create_expr_cst(typename ExprCst::data_type &&v)
{
  return std::make_shared<ExprCst>(std::forward<typename ExprCst::data_type>(v));
}

// ExprBindedVar
// --------------------------------------------------------------------------------------
/**
 * @brief Expr with a F_binded functor, binded to BetaRow value
 * 
 */
class ExprBindedVar: public ExprBase {
 public:
 using ExprBase::ExprDataType;
 using data_type = int;

  explicit ExprBindedVar(data_type v): ExprBase(), data_(v) {}
  virtual ~ExprBindedVar() {}

  // defined in expr_impl.h
  ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const override;

  std::ostream & 
  describe(std::ostream & out)const override
  {
    out << "binded("<< this->data_ << ")";
    return out;
  }

 private:
  data_type data_;
};
inline ExprBasePtr 
create_expr_binded_var(typename ExprBindedVar::data_type v)
{
  return std::make_shared<ExprBindedVar>(v);
}

// ExprBinaryOp
// --------------------------------------------------------------------------------------
/**
 * @brief Binary operator
 * 
 * @tparam Op is a visitor pattern for the binary operator
 */
template<class Op>
class ExprBinaryOp: public ExprBase {
 public:
 using ExprBase::ExprDataType;

  ExprBinaryOp(int key, ExprBasePtr lhs, ExprBasePtr rhs)
    : ExprBase(key), lhs_(lhs), rhs_(rhs) {}
  virtual ~ExprBinaryOp() {}

  int
  register_callback(ReteSession * rete_session, int vertex)const override
  {
    auto err = this->lhs_->register_callback(rete_session, vertex);
    if(err) return err;
    err = this->rhs_->register_callback(rete_session, vertex);
    if(err) return err;
    return Op(rete_session, nullptr).register_callback(vertex, this->lhs_->eval(rete_session, nullptr), 
      this->rhs_->eval(rete_session, nullptr));
  }

  bool
  mints_resource()const override
  {
    return op_mints_resource<Op> or this->lhs_->mints_resource() or this->rhs_->mints_resource();
  }

  bool
  reads_graph()const override
  {
    return op_reads_graph<Op> or this->lhs_->reads_graph() or this->rhs_->reads_graph();
  }

  // defined in expr_impl.h
  ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const override;

  std::ostream & 
  describe(std::ostream & out)const override
  {
    out << "binary("<< this->key << ")";
    return out;
  }

 private:
  ExprBasePtr lhs_;
  ExprBasePtr rhs_;
};
template<class Op>
ExprBasePtr 
create_expr_binary_operator(int key, ExprBasePtr lhs, ExprBasePtr rhs)
{
  return std::make_shared<ExprBinaryOp<Op>>(key, lhs, rhs);
}

// ExprUnaryOp
// --------------------------------------------------------------------------------------
/**
 * @brief Unary operator
 * 
 * @tparam Op is a visitor pattern for the unary operator
 */
template<class Op>
class ExprUnaryOp: public ExprBase {
 public:
 using ExprBase::ExprDataType;

  ExprUnaryOp(int key, ExprBasePtr arg)
    : ExprBase(key), arg_(arg) {}
  virtual ~ExprUnaryOp() {}

  bool
  mints_resource()const override
  {
    return op_mints_resource<Op> or this->arg_->mints_resource();
  }

  bool
  reads_graph()const override
  {
    return op_reads_graph<Op> or this->arg_->reads_graph();
  }

  // defined in expr_impl.h
  ExprDataType
  eval(ReteSession * rete_session, BetaRow const* beta_row)const override;

  std::ostream & 
  describe(std::ostream & out)const override
  {
    out << "unary("<< this->key << ")";
    return out;
  }

 private:
  ExprBasePtr arg_;
};
template<class Op>
ExprBasePtr create_expr_unary_operator(int key, ExprBasePtr arg)
{
  return std::make_shared<ExprUnaryOp<Op>>(key, arg);
}

} // namespace jets::rete
#endif // JETS_RETE_EXPR_H
