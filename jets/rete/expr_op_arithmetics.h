#ifndef JETS_RETE_EXPR_OP_ARITHMETICS_H
#define JETS_RETE_EXPR_OP_ARITHMETICS_H

#include <cctype>
#include <cmath>
#include <cstdint>
#include <limits>
#include <type_traits>
#include <algorithm>
#include <string>
#include <memory>
#include <optional>
#include <stdexcept>
#include <utility>
#include <regex>
#include <sstream>
#include <vector>

#include <boost/lexical_cast/try_lexical_convert.hpp>
#include <boost/numeric/conversion/cast.hpp>

#include "../rdf/rdf_types.h"
#include "../rete/rete_err.h"
#include "../rete/beta_row.h"
#include "../rete/rete_session.h"
#include "../rete/expr_op_logics.h"

// This file contains basic operator used in rule expression 
// see ExprUnaryOp and ExprBinaryOp classes.
namespace jets::rete {

inline 
rdf::r_index
get_resource(ReteSession * rs, rdf::RdfAstType && r)
{
  if( r.which() != rdf::rdf_named_resource_t) return nullptr;
  return rs->rdf_session()->rmgr()->get_resource(
    std::move<std::string>(boost::get<rdf::NamedResource>(std::forward<rdf::RdfAstType>(r)).name));
}

using RDFTTYPE = rdf::RdfAstType;

// Truth maintenance for the aggregate operators: min_of, max_of, sorted_head,
// sum_values and join_values.
// --------------------------------------------------------------------------------------
// All five fold a set of triples into one value, and all five take an rhs that is either
// an operator config carrying jets:entity_property and/or jets:value_property, or the
// multi-valued data property itself. This registers the graph callbacks that make the
// engine replay the rule term when that set changes.
//
// AN AGGREGATE OVER (s, entityP, ?o).(?o, valueP, ?v) DEPENDS ON BOTH PROPERTIES, and
// until 2026-09-09 each of these operators watched jets:value_property alone. Watching
// the value property is not enough, and the case it misses is the ordinary one: a child
// entity is materialised with its own value and THEN attached to the subject, so at the
// moment the (s, entityP, ?o) triple lands there is no value triple to notice, and the
// aggregate silently keeps the figure it had when the rule term was first evaluated.
// Only a change to an ALREADY LINKED child was seen. Measured against the C++ engine by
// AggregateTruthMaintenanceTest in expr_op_specialty_test.cc.
//
// `fallback_to_rhs` is for the operators that also accept the rhs as a multi-valued data
// property directly -- (?s sum_values someMultiValuedProperty). sorted_head passes false
// because its rhs must be a config: it needs jets:operator as well.
inline int
register_callbacks_for_aggregate(ReteSession * rs, int vertex, rdf::r_index rhs,
  bool fallback_to_rhs)
{
  if(not rs or not rhs) {
    return 0;
  }
  auto * rdf_session_p = rs->rdf_session();
  auto const* jr = rdf_session_p->rmgr()->jets();

  auto register_on = [rs, vertex, rdf_session_p](rdf::r_index p_filter) {
    if(not p_filter) return;
    auto cb = create_rete_callback_for_visitors(rs, vertex, p_filter);
    rdf_session_p->asserted_graph()->register_callback(cb);
    rdf_session_p->inferred_graph()->register_callback(cb);
  };

  auto value_p  = rdf_session_p->get_object(rhs, jr->jets__value_property);
  auto entity_p = rdf_session_p->get_object(rhs, jr->jets__entity_property);
  if(not value_p and not entity_p) {
    // The rhs is not a config. For the operators that accept it, it is itself the
    // multi-valued data property to watch.
    if(fallback_to_rhs) register_on(rhs);
    return 0;
  }
  // Either or both may be absent, and each valid config form is covered by registering
  // on whichever are present:
  //  - entity + value: the aggregate walks both, so watch both.
  //  - value alone:    the aggregate is over (s, valueP, ?v).
  //  - entity alone:   min_of/max_of over the objects themselves, no value involved.
  register_on(value_p);
  register_on(entity_p);
  return 0;
}

// The properties an aggregate's config names.
// --------------------------------------------------------------------------------------
// jets:entity_property and jets:value_property name the properties an aggregate walks,
// (?s entityProperty ?o).(?o valueProperty ?v), so each must be a resource. A literal
// there, the text "hasItem" for the property hasItem, was looked up as a property,
// matched no triple, and the aggregate was null with nothing said why, in all five
// aggregates until 2026-11-14.
inline bool
names_a_property(rdf::r_index p)
{
  return p != nullptr and p->which() == rdf::rdf_named_resource_t;
}

// The configuration error of min_of, max_of, sum_values and join_values when the config
// gives a literal for either property. A property that is absent is not checked here:
// which of the two an operator needs differs, and each says so itself. sorted_head,
// which needs both and jets:operator, has its own message naming all three.
inline void
check_aggregate_config_properties(char const* op, rdf::r_index config,
  rdf::r_index objp, rdf::r_index datap)
{
  if((objp and not names_a_property(objp)) or (datap and not names_a_property(datap))) {
    RETE_EXCEPTION(
      "Invalid config for "<<op<<": jets:entity_property and jets:value_property "
      "must be resources (properties), not literals; config "<<config<<" has "
      "jets:entity_property "<<objp<<" and jets:value_property "<<datap);
  }
}

// The two operands of an aggregate as the graph's resources.
// --------------------------------------------------------------------------------------
// The left operand is the subject and the right one the property or the configuration.
// Each is the session's node for it, or nullptr when the session does not hold it: a
// name an expression built and never asserted (create_resource("x") passed straight in,
// say) or a blank node it does not hold. A resource a rule names is created when the
// rule base is loaded, and a variable is bound to a node of a triple, so both are held.
// Each aggregate reads nullptr as a resource with no triple (2026-12-13):
//  - a subject the session does not hold has no values, and the aggregate is null, as for
//    a subject with no values;
//  - a property it does not hold names no value either, and min_of, max_of, sum_values
//    and join_values are null; sorted_head, whose right operand must be a configuration
//    (it needs jets:operator), throws its configuration error, as for a configuration
//    with none of the three properties.
// sorted_head checks its configuration before its subject (2026-12-13), so a broken
// configuration throws whatever the subject; until 2026-12-13 a subject the session did
// not hold returned null before the configuration was read, and a broken one went
// unreported for such subjects.
// Until 2026-12-13 a named subject or a property the session did not hold threw
// "Invalid argument for <op>, lhs and rhs must be existing resources", which failed the
// session, while a blank-node subject it did not hold was null (since 2026-12-11).
// sorted_head, sum_values and join_values had thrown it always; min_of and max_of gave
// null, silently, until 2026-11-14.
inline std::pair<rdf::r_index, rdf::r_index>
get_aggregate_operands(rdf::RManager * rmgr, rdf::NamedResource const& lhs, rdf::NamedResource const& rhs)
{
  return {rmgr->get_resource(lhs.name), rmgr->get_resource(rhs.name)};
}

// A blank-node subject, a row multi_lookup serves (2026-12-11)
inline std::pair<rdf::r_index, rdf::r_index>
get_aggregate_operands(rdf::RManager * rmgr, rdf::BlankNode const& lhs, rdf::NamedResource const& rhs)
{
  return {rmgr->get_bnode(lhs.key), rmgr->get_resource(rhs.name)};
}

// NullWhenOutOfRange: + - * / on two integer types convert the right operand to the left
// operand's type with boost::numeric_cast, which throws when it does not fit (int32 plus
// a large int64, uint32 plus -1). The exception failed the session; the operation is null
// instead, and the rule's consequent sees no value (2026-10-23), as an
// integer division by zero already was. Each of the four operators below is its
// Impl wrapped in this, and so is to_int, whose number out of int32's range threw the
// same way; the Impl's overloads are unchanged.
template<class Op>
struct NullWhenOutOfRange: public Op
{
  using Op::Op;
  template<class... T> RDFTTYPE operator()(T const&... args)const
  {
    try {
      return Op::operator()(args...);
    } catch(boost::numeric::bad_numeric_cast const&) {
      return rdf::Null();
    }
  }
};

// A type mismatch is null: + - * / and abs give null for operands they do not take, a
// number with text, a named resource, a blank node or null, either way round, or two
// operands neither of which they take (2026-10-24). Each catch-all below says so.
// Until then a catch-all gave null only with no beta row, as the shared tables call a
// visitor, and threw in a session's rule, which failed the session; earlier
// changes had made a few of those mixes null one overload at a time. Text first in + is
// not a mismatch: it concatenates, by design.

// An integer quotient. Division by zero is null, and so is the minimum signed
// integer divided by -1, whose quotient does not fit its type: it raised SIGFPE, which
// killed the process, for int32 and int64 and through the mixed integer types
// (2026-10-23).
template<class L, class T>
inline RDFTTYPE
integer_quotient(T lhs, T rhs)
{
  if(rhs == 0) return rdf::Null();
  if constexpr (std::is_signed_v<T>) {
    if(rhs == -1 and lhs == std::numeric_limits<T>::min()) return rdf::Null();
  }
  return L{lhs / rhs};
}

// An integer sum, difference or product of two operands of one type is null when it does
// not fit that type, as a right operand that does not fit the left operand's type is null
// (NullWhenOutOfRange). For a signed type INT32_MAX + 1 overflowed, which is undefined
// behaviour, and gave INT32_MIN on x86-64, until 2026-11-27. An unsigned type wrapped
// modulo 2^n, which is defined but no more meaningful: uint32 5 - 7 was 4294967294 and
// uint64 max + 1 was 0. It is null too since 2026-11-27, so that an integer result is
// either the exact value or null whatever the operands' signedness.
template<class L, class T>
inline RDFTTYPE
integer_sum(T lhs, T rhs)
{
  T r;
  if(__builtin_add_overflow(lhs, rhs, &r)) return rdf::Null();
  return L{r};
}
template<class L, class T>
inline RDFTTYPE
integer_difference(T lhs, T rhs)
{
  T r;
  if(__builtin_sub_overflow(lhs, rhs, &r)) return rdf::Null();
  return L{r};
}
template<class L, class T>
inline RDFTTYPE
integer_product(T lhs, T rhs)
{
  T r;
  if(__builtin_mul_overflow(lhs, rhs, &r)) return rdf::Null();
  return L{r};
}

// Date arithmetic: a date or a datetime plus or minus a number of days.
// --------------------------------------------------------------------------------------
// The day count is null when it is not a finite number, and so is a date the engine
// cannot hold, outside 1400-01-01 to 9999-12-31 (boost::gregorian's range); a datetime
// keeps its time of day. A double is truncated toward zero, as it was. Until 2026-11-27
// a double became an int by int(), undefined behaviour for a NaN, an infinity or 1e300; an
// int64 or a uint64 count was cut to an int silently, and a uint32 above INT32_MAX became
// negative; a minus negated the count first, undefined for the minimum int32 and int64;
// and a date past the range was a date boost could not print.
inline constexpr long long kMaxDayCount = 4000000;   // more than the 3,652,058 days of the range

template<class N>
inline std::optional<long long>
day_count(N n, bool negate)
{
  long long days;
  if constexpr (std::is_floating_point_v<N>) {
    if(not std::isfinite(n)) return std::nullopt;
    double const t = std::trunc(n);
    if(t > kMaxDayCount or t < -kMaxDayCount) return std::nullopt;
    days = static_cast<long long>(t);
  } else if constexpr (std::is_unsigned_v<N>) {
    if(n > static_cast<unsigned long long>(kMaxDayCount)) return std::nullopt;
    days = static_cast<long long>(n);
  } else {
    if(n > kMaxDayCount or n < -kMaxDayCount) return std::nullopt;
    days = static_cast<long long>(n);
  }
  return negate ? -days : days;
}

inline std::optional<rdf::date>
shifted_date(rdf::date const& d, std::optional<long long> days)
{
  static rdf::date const first(boost::gregorian::date(boost::date_time::min_date_time));
  static rdf::date const last(boost::gregorian::date(boost::date_time::max_date_time));
  if(not days or d.is_special()) return std::nullopt;
  try {
    auto r = rdf::add_days(d, static_cast<int>(*days));
    if(r.is_special() or r < first or r > last) return std::nullopt;
    return r;
  } catch(std::out_of_range const&) {
    return std::nullopt;
  }
}

template<class N>
inline RDFTTYPE
date_plus_days(rdf::date const& d, N n, bool negate = false)
{
  auto r = shifted_date(d, day_count(n, negate));
  if(not r) return rdf::Null();
  return rdf::LDate{*r};
}

template<class N>
inline RDFTTYPE
datetime_plus_days(rdf::datetime const& dt, N n, bool negate = false)
{
  if(dt.is_special()) return rdf::Null();
  auto r = shifted_date(dt.date(), day_count(n, negate));
  if(not r) return rdf::Null();
  return rdf::LDatetime{rdf::datetime{*r, dt.time_of_day()}};
}

// AddVisitor
// --------------------------------------------------------------------------------------
// + - * / on numbers: a double operand, on either side, makes the result a double. Until
// 2026-10 an integer met first truncated the double in + and - (2 + 0.5 was 2); * and /
// already gave a double. Integers alone keep the left operand's type, the right converted
// by numeric_cast, and / is integer division. The retired Go engine followed the same table.
struct AddVisitorImpl: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  AddVisitorImpl(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  AddVisitorImpl(): rs(nullptr), br(nullptr) {}
  template<class T, class U> RDFTTYPE operator()(T, U) const {return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt32  rhs)const{return integer_sum<rdf::LInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt32 rhs)const{return integer_sum<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt64  rhs)const{return integer_sum<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt64 rhs)const{return integer_sum<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)+rhs.data};}

  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt32  rhs)const{return integer_sum<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt32 rhs)const{return integer_sum<rdf::LUInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt64  rhs)const{return integer_sum<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt64 rhs)const{return integer_sum<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)+rhs.data};}

  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt32  rhs)const{return integer_sum<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt32 rhs)const{return integer_sum<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt64  rhs)const{return integer_sum<rdf::LInt64>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt64 rhs)const{return integer_sum<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)+rhs.data};}

  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt32  rhs)const{return integer_sum<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt32 rhs)const{return integer_sum<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt64  rhs)const{return integer_sum<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt64 rhs)const{return integer_sum<rdf::LUInt64>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)+rhs.data};}

  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt32  rhs)const{return rdf::LDouble{lhs.data+boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt32 rhs)const{return rdf::LDouble{lhs.data+boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt64  rhs)const{return rdf::LDouble{lhs.data+boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt64 rhs)const{return rdf::LDouble{lhs.data+boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LDouble rhs)const{return rdf::LDouble{lhs.data+rhs.data};}

  RDFTTYPE operator()(rdf::LString lhs, rdf::RDFNull  rhs)const{return rdf::LString{lhs.data+std::string("null")};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LInt32  rhs)const{return rdf::LString{lhs.data+std::to_string(rhs.data)};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LUInt32 rhs)const{return rdf::LString{lhs.data+std::to_string(rhs.data)};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LInt64  rhs)const{return rdf::LString{lhs.data+std::to_string(rhs.data)};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LUInt64 rhs)const{return rdf::LString{lhs.data+std::to_string(rhs.data)};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LDouble rhs)const{return rdf::LString{lhs.data+rdf::double_to_text(rhs.data)};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LString rhs)const{return rdf::LString{lhs.data+rhs.data};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LDate   rhs)const{return rdf::LString{lhs.data+rdf::to_string(rhs.data)};}
  RDFTTYPE operator()(rdf::LString lhs, rdf::LDatetime rhs)const{return rdf::LString{lhs.data+rdf::to_string(rhs.data)};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDate       rhs)const{return date_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDate       rhs)const{return date_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDate       rhs)const{return date_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDate       rhs)const{return date_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDate       rhs)const{return date_plus_days(rhs.data, lhs.data);}
  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDatetime   rhs)const{return datetime_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDatetime   rhs)const{return datetime_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDatetime   rhs)const{return datetime_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDatetime   rhs)const{return datetime_plus_days(rhs.data, lhs.data);}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDatetime   rhs)const{return datetime_plus_days(rhs.data, lhs.data);}
  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LInt32        rhs)const{return date_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LUInt32       rhs)const{return date_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LInt64        rhs)const{return date_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LUInt64       rhs)const{return date_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDouble       rhs)const{return date_plus_days(lhs.data, rhs.data);}
  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LInt32        rhs)const{return datetime_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LUInt32       rhs)const{return datetime_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LInt64        rhs)const{return datetime_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LUInt64       rhs)const{return datetime_plus_days(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDouble       rhs)const{return datetime_plus_days(lhs.data, rhs.data);}
  ReteSession * rs;
  BetaRow const* br;
};

// SubsVisitor
// --------------------------------------------------------------------------------------
// A date or a datetime minus a double moves it back by the double truncated toward zero,
// as plus a double moves it on (date - 2.9 is two days back), with the same limits
// (date_plus_days). Until 2026-11-27 it was not an operation and was null, while minus an
// integer and plus a double both computed.
//
// A number minus a date or a datetime is not an operation, and null. Until 2026-11-28 an
// integer minus a datetime moved the datetime back (1 - dt was dt - 1), while an integer
// minus a date and a double minus either were already null.
struct SubsVisitorImpl: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  SubsVisitorImpl(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T, U) const {return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt32  rhs)const{return integer_difference<rdf::LInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt32 rhs)const{return integer_difference<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt64  rhs)const{return integer_difference<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt64 rhs)const{return integer_difference<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)-rhs.data};}

  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt32  rhs)const{return integer_difference<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt32 rhs)const{return integer_difference<rdf::LUInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt64  rhs)const{return integer_difference<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt64 rhs)const{return integer_difference<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)-rhs.data};}

  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt32  rhs)const{return integer_difference<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt32 rhs)const{return integer_difference<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt64  rhs)const{return integer_difference<rdf::LInt64>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt64 rhs)const{return integer_difference<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)-rhs.data};}

  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt32  rhs)const{return integer_difference<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt32 rhs)const{return integer_difference<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt64  rhs)const{return integer_difference<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt64 rhs)const{return integer_difference<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)-rhs.data};}

  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt32  rhs)const{return rdf::LDouble{lhs.data-boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt32 rhs)const{return rdf::LDouble{lhs.data-boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt64  rhs)const{return rdf::LDouble{lhs.data-boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt64 rhs)const{return rdf::LDouble{lhs.data-boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LDouble rhs)const{return rdf::LDouble{lhs.data-boost::numeric_cast<double>(rhs.data)};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LInt32        rhs)const{return date_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LUInt32       rhs)const{return date_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LInt64        rhs)const{return date_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LUInt64       rhs)const{return date_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDouble       rhs)const{return date_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{rdf::days(std::move(lhs.data), std::move(rhs.data))};}
  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LInt32        rhs)const{return datetime_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LUInt32       rhs)const{return datetime_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LInt64        rhs)const{return datetime_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LUInt64       rhs)const{return datetime_plus_days(lhs.data, rhs.data, true);}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDouble       rhs)const{return datetime_plus_days(lhs.data, rhs.data, true);}
  ReteSession * rs;
  BetaRow const* br;
};

// MultVisitor
// --------------------------------------------------------------------------------------
struct MultVisitorImpl: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  MultVisitorImpl(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T, U) const {return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt32  rhs)const{return integer_product<rdf::LInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt32 rhs)const{return integer_product<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt64  rhs)const{return integer_product<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt64 rhs)const{return integer_product<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)*rhs.data};}

  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt32  rhs)const{return integer_product<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt32 rhs)const{return integer_product<rdf::LUInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt64  rhs)const{return integer_product<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt64 rhs)const{return integer_product<rdf::LUInt32>(lhs.data, boost::numeric_cast<uint32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)*rhs.data};}

  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt32  rhs)const{return integer_product<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt32 rhs)const{return integer_product<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt64  rhs)const{return integer_product<rdf::LInt64>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt64 rhs)const{return integer_product<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)*rhs.data};}

  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt32  rhs)const{return integer_product<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt32 rhs)const{return integer_product<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt64  rhs)const{return integer_product<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt64 rhs)const{return integer_product<rdf::LUInt64>(lhs.data, boost::numeric_cast<uint64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)*rhs.data};}

  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt32  rhs)const{return rdf::LDouble{lhs.data*boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt32 rhs)const{return rdf::LDouble{lhs.data*boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt64  rhs)const{return rdf::LDouble{lhs.data*boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt64 rhs)const{return rdf::LDouble{lhs.data*boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LDouble rhs)const{return rdf::LDouble{lhs.data*boost::numeric_cast<double>(rhs.data)};}

  ReteSession * rs;
  BetaRow const* br;
};

// DivVisitor
// --------------------------------------------------------------------------------------
// An integer divided by an integer zero is null; until 2026-10 it raised SIGFPE,
// which killed the process. A division with a double operand follows IEEE: +inf, -inf,
// and NaN for 0/0. The retired Go engine followed the same table.
struct DivVisitorImpl: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  DivVisitorImpl(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T, U) const {return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt32  rhs)const{return integer_quotient<rdf::LInt32>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt32 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LInt32{lhs.data/boost::numeric_cast<int32_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LInt64  rhs)const{return integer_quotient<rdf::LInt32>(lhs.data, boost::numeric_cast<int32_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LUInt64 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LInt32{lhs.data/boost::numeric_cast<int32_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)/rhs.data};}

  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt32  rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt32{lhs.data/boost::numeric_cast<uint32_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt32 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt32{lhs.data/rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LInt64  rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt32{lhs.data/boost::numeric_cast<uint32_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LUInt64 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt32{lhs.data/boost::numeric_cast<uint32_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)/rhs.data};}

  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt32  rhs)const{return integer_quotient<rdf::LInt64>(lhs.data, boost::numeric_cast<int64_t>(rhs.data));}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt32 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LInt64{lhs.data/boost::numeric_cast<int64_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LInt64  rhs)const{return integer_quotient<rdf::LInt64>(lhs.data, rhs.data);}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LUInt64 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LInt64{lhs.data/boost::numeric_cast<int64_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64  lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)/rhs.data};}

  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt32  rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt64{lhs.data/boost::numeric_cast<uint64_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt32 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt64{lhs.data/boost::numeric_cast<uint64_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LInt64  rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt64{lhs.data/boost::numeric_cast<uint64_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LUInt64 rhs)const{if(rhs.data == 0) return rdf::Null(); return rdf::LUInt64{lhs.data/boost::numeric_cast<uint64_t>(rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs, rdf::LDouble rhs)const{return rdf::LDouble{boost::numeric_cast<double>(lhs.data)/rhs.data};}

  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt32  rhs)const{return rdf::LDouble{lhs.data/boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt32 rhs)const{return rdf::LDouble{lhs.data/boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LInt64  rhs)const{return rdf::LDouble{lhs.data/boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LUInt64 rhs)const{return rdf::LDouble{lhs.data/boost::numeric_cast<double>(rhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs, rdf::LDouble rhs)const{return rdf::LDouble{lhs.data/boost::numeric_cast<double>(rhs.data)};}

  ReteSession * rs;
  BetaRow const* br;
};

using AddVisitor  = NullWhenOutOfRange<AddVisitorImpl>;
using SubsVisitor = NullWhenOutOfRange<SubsVisitorImpl>;
using MultVisitor = NullWhenOutOfRange<MultVisitorImpl>;
using DivVisitor  = NullWhenOutOfRange<DivVisitorImpl>;

// AbsVisitor
// --------------------------------------------------------------------------------------
// abs of the minimum int32 or int64 is null: its absolute value does not fit the type,
// and abs() of it is undefined behaviour, which gave the minimum back on x86-64
// (2026-11-27).
template<class L, class T>
inline RDFTTYPE
integer_abs(T v)
{
  if(v == std::numeric_limits<T>::min()) return rdf::Null();
  return L{v < 0 ? static_cast<T>(-v) : v};
}

struct AbsVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  AbsVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T> RDFTTYPE operator()(T) const {return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return integer_abs<rdf::LInt32>(lhs.data);}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return integer_abs<rdf::LInt64>(lhs.data);}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LDouble lhs)const{return rdf::LDouble{fabs(lhs.data)};}

  ReteSession * rs;
  BetaRow const* br;
};

// exp, ln and pow (2026-12-10)
// --------------------------------------------------------------------------------------
// (exp ?x) is e to the power ?x, (ln ?x) the natural logarithm of ?x, and (?x pow ?y) ?x
// to the power ?y. Each reads a number of any type (int, uint, long, ulong, double) as a
// double and gives a double, two integers included: (2 pow 3) is the double 8, and
// to_int makes an integer of it. A long or a ulong past 2^53 is read to the nearest
// double.
//  - The result is null when it is not a finite double: ln of zero or of a negative
//    number, a negative number to a power that is not an integer, zero to a negative
//    power, a result past a double's range (exp of 1000), and an operand that is a NaN
//    or an infinity where the result is one. The division of doubles follows IEEE
//    instead (+inf, -inf, NaN); these give null because a factor computed from them
//    is meant to be multiplied into a stored value, where an infinity or a NaN would
//    pass unseen.
//  - An operand that is not a number (null, text, a resource, a blank node, a date) is
//    null, with a row or without, as a type mismatch is in + - * / and abs. Text is not
//    read as a number: to_double does that.
//  - There is no log. It is the natural logarithm in C, Go and Python and the base-10
//    one in a spreadsheet, so ln names the one given; a base-10 logarithm is
//    ((ln ?x) / (ln 10)).
template<class T>
inline std::optional<double>
number_as_double(T const&)
{
  return std::nullopt;
}
inline std::optional<double> number_as_double(rdf::LInt32  const& v){return static_cast<double>(v.data);}
inline std::optional<double> number_as_double(rdf::LUInt32 const& v){return static_cast<double>(v.data);}
inline std::optional<double> number_as_double(rdf::LInt64  const& v){return static_cast<double>(v.data);}
inline std::optional<double> number_as_double(rdf::LUInt64 const& v){return static_cast<double>(v.data);}
inline std::optional<double> number_as_double(rdf::LDouble const& v){return v.data;}

inline RDFTTYPE
finite_or_null(double v)
{
  if(not std::isfinite(v)) return rdf::Null();
  return rdf::LDouble{v};
}

struct ExpVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  ExpVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T> RDFTTYPE operator()(T const& x) const
  {
    auto const v = number_as_double(x);
    if(not v) return rdf::Null();   // not a number
    return finite_or_null(std::exp(*v));
  }
  ReteSession * rs;
  BetaRow const* br;
};

struct LnVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  LnVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T> RDFTTYPE operator()(T const& x) const
  {
    auto const v = number_as_double(x);
    if(not v) return rdf::Null();   // not a number
    return finite_or_null(std::log(*v));
  }
  ReteSession * rs;
  BetaRow const* br;
};

struct PowVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  PowVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T const& base, U const& exponent) const
  {
    auto const b = number_as_double(base);
    auto const e = number_as_double(exponent);
    if(not b or not e) return rdf::Null();   // not a number
    return finite_or_null(std::pow(*b, *e));
  }
  ReteSession * rs;
  BetaRow const* br;
};

// The order that breaks a tie between equal values in min_of, max_of and sorted_head,
// so that the object chosen does not depend on the order the graph holds them in (a hash
// set's, which varies from run to run). A total order, as it was in the Go engine:
//  - by kind: a named resource, then a blank node, then a literal, then null;
//  - a named resource by its name, a literal by its text (a double by double_to_text),
//    compared as bytes; two literals of equal text by type, signed integers before
//    unsigned ones (int32, int64, uint32, uint64, then double, string, date, datetime);
//  - blank nodes by key, last: a key follows the order blank nodes were made in.
// An entity minted with a UUID name still varies from run to run under this order.
struct TieBreakText: public boost::static_visitor<std::string>
{
  std::string operator()(rdf::RDFNull       const& )const{return {};}
  std::string operator()(rdf::BlankNode     const& )const{return {};}
  std::string operator()(rdf::NamedResource const&v)const{return v.name;}
  std::string operator()(rdf::LInt32        const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LUInt32       const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LInt64        const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LUInt64       const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LDouble       const&v)const{return rdf::double_to_text(v.data);}
  std::string operator()(rdf::LString       const&v)const{return v.data;}
  std::string operator()(rdf::LDate         const&v)const{return rdf::to_string(v.data);}
  std::string operator()(rdf::LDatetime     const&v)const{return rdf::to_string(v.data);}
};

inline int
tie_break_kind(rdf::RdfAstType const& v)
{
  switch(v.which()) {
  case rdf::rdf_named_resource_t: return 0;
  case rdf::rdf_blank_node_t:     return 1;
  case rdf::rdf_null_t:           return 3;
  default:                        return 2;
  }
}

// The type order between literals of equal text: signed, then unsigned, then the rest
inline int
tie_break_type(rdf::RdfAstType const& v)
{
  switch(v.which()) {
  case rdf::rdf_literal_int32_t:    return 0;
  case rdf::rdf_literal_int64_t:    return 1;
  case rdf::rdf_literal_uint32_t:   return 2;
  case rdf::rdf_literal_uint64_t:   return 3;
  case rdf::rdf_literal_double_t:   return 4;
  case rdf::rdf_literal_string_t:   return 5;
  case rdf::rdf_literal_date_t:     return 6;
  case rdf::rdf_literal_datetime_t: return 7;
  default:                          return 8;
  }
}

// true if a comes before b in the tie-break order
inline bool
tie_break_less(rdf::r_index a, rdf::r_index b)
{
  if(a == b) return false;
  int ka = tie_break_kind(*a), kb = tie_break_kind(*b);
  if(ka != kb) return ka < kb;
  if(ka == 1) return boost::get<rdf::BlankNode>(*a).key < boost::get<rdf::BlankNode>(*b).key;
  if(ka == 3) return false;
  TieBreakText text;
  int c = boost::apply_visitor(text, *a).compare(boost::apply_visitor(text, *b));
  if(c != 0) return c < 0;
  return tie_break_type(*a) < tie_break_type(*b);
}

struct ApplyMinMaxVisitor
{
  ApplyMinMaxVisitor(ReteSession * rs, bool is_min, bool ret_obj): rs(rs), is_min(is_min), ret_obj(ret_obj) {}

  // Apply the visitor to find the min/max value.
  //  - case datap == nullptr: return ?o such that min/max ?o in (s, objp, ?o)
  //  - case datap != nullptr: return ?o or ?v such that min/max ?v in (s, objp, ?o).(?o datap ?v)
  // Below in implementation we have:
  //  ?o is currentObj and ?v is currentValue with
  //  (s, objp, currentObj).(currentObj, datap, currentValue), with currentObj = currentValue if datap==nullptr
  RDFTTYPE operator()(rdf::r_index s, rdf::r_index objp, rdf::r_index datap=nullptr)const
  {
    if( not s or not objp) {
      RETE_EXCEPTION("Invalid arguments for min_of/max_of operator, cannot have null lhs or rhs");
    }
    GtVisitor visitor;
    EqVisitor equal;
    auto itor = rs->rdf_session()->find(s, objp);
    bool is_first = true;
    rdf::r_index resultObj = rdf::gnull();
    rdf::r_index resultValue = rdf::gnull();
    rdf::r_index lhs, rhs;
    while(!itor.is_end()) {
      rdf::r_index currentObj = itor.get_object();
      if(currentObj == nullptr) {
        RETE_EXCEPTION("BUG in ApplyMinMaxVisitor: unexpected null value");
      }
      rdf::r_index currentValue = currentObj;
      if(datap != nullptr) {
        currentValue = rs->rdf_session()->get_object(currentObj, datap);
        // Check if no object exist for the relation (currentObj, datap)
        // if so then skip it
      }
      // skip missing values (currentValue would be null)
      if(currentValue != nullptr) {
        if(is_first) {
          resultObj = currentObj;
          resultValue = currentValue;
          is_first = false;
        } else {
          // visitor is for: lhs > rhs
          // to have min, do if resultValue > currentValue, then resultValue = currentValue
          // to have max, do if currentValue > resultValue, then resultValue = currentValue
          if(this->is_min) {
            lhs = resultValue;
            rhs = currentValue;
          } else {
            lhs = currentValue;
            rhs = resultValue;
          }
          if(rdf::to_bool(boost::apply_visitor(visitor, *lhs, *rhs))) {
            resultObj = currentObj;
            resultValue = currentValue; 
          } else if(rdf::to_bool(boost::apply_visitor(equal, *lhs, *rhs)) and
                    tie_break_less(currentObj, resultObj)) {
            // equal values, by the rules' own == (EqVisitor): the object first in the
            // tie-break order, whatever the order they are met in. Until 2026-10 the first
            // met won. A tie is equality, not "neither is greater", which is not
            // transitive: a NaN or an infinity never ties, and values that cannot be
            // compared (text and a number) keep the first met, a known limit.
            resultObj = currentObj;
            resultValue = currentValue; 
          }
        }
      }
      itor.next();
    }
    if(datap and not this->ret_obj) return *resultValue;
    return *resultObj;
  }

  ReteSession * rs;
  bool is_min;
  bool ret_obj;
};

// The operands for which an aggregate (min_of, max_of, sorted_head, sum_values,
// join_values) is null rather than an error: a null operand, either side, null in, null
// out (2026-12-11). Until then it fell to the visitor's catch-all, which threw "Invalid
// arguments for max_of" (or its own name) in a session's rule and failed the session.
// A subject that is a literal still throws.
//
// A blank-node subject, a row multi_lookup serves, is aggregated over its values as a
// named resource is, since later on 2026-12-11: each visitor has an overload for it.
// Earlier that day it was null, as an aggregate over no values is, and before that it
// threw. A subject the session does not hold, blank or named, has no values: null
// (a named one since 2026-12-13; see get_aggregate_operands).
template<class T, class U>
inline constexpr bool aggregate_is_null_v = any_null_v<T, U>;

// MaxOfVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
inline RDFTTYPE
doMinMaxOf(ReteSession * rs, rdf::r_index lhs, rdf::r_index rhs, bool doMin)
{
  // Determine which mode the operator is to be used
  auto * sess = rs->rdf_session();
  auto const* jr = sess->rmgr()->jets();
  auto objp  = sess->get_object(rhs, jr->jets__entity_property);
  auto datap = sess->get_object(rhs, jr->jets__value_property);
  // rhs carries neither property: it is not a config but the multi value property
  // itself, min/max ?v in (lhs, rhs, ?v)
  if (objp == nullptr and datap == nullptr) {
    ApplyMinMaxVisitor av(rs, doMin, true);
    return av(lhs, rhs);
  }
  // rhs is a config: its properties must be resources, and jets:entity_property is
  // needed. A config with jets:value_property alone was read as the multi value
  // property itself, (lhs, config, ?v), and was null, silently, until 2026-11-14
  char const* op = doMin ? "min_of" : "max_of";
  check_aggregate_config_properties(op, rhs, objp, datap);
  if (objp == nullptr) {
    RETE_EXCEPTION(
      "Invalid config for "<<op<<": config "<<rhs<<" has jets:value_property and no "
      "jets:entity_property; a config needs jets:entity_property, with or without "
      "jets:value_property");
  }
  // Mode is min/max of multi value obj property, based on values of datap when present
  ApplyMinMaxVisitor av(rs, doMin, false);
  return av(lhs, objp, datap);
}

inline int
registerCallback4MinMaxOf(ReteSession * rs, int vertex, rdf::r_index lhs, rdf::r_index rhs)
{
  // The rhs is either a config carrying jets:entity_property and/or jets:value_property,
  // or the multi valued property itself -- see register_callbacks_for_aggregate, which
  // covers every one of those forms and, since 2026-09-09, watches the entity property
  // as well as the value property.
  return register_callbacks_for_aggregate(rs, vertex, rhs, true);
}

struct MaxOfVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  MaxOfVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(aggregate_is_null_v<T, U>) return rdf::Null();
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for max_of: ("<<lhs<<", "<<rhs<<")");
  }

  // The subject is a named resource or a blank node, a row multi_lookup serves
  // (2026-12-11; a blank node was null earlier that day, and threw before)
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}

  template<class S>
  RDFTTYPE aggregate(S const& lhs, rdf::NamedResource const& rhs)const
  {
    if(not this->rs) return rdf::Null();
    auto * sess = this->rs->rdf_session();
    // An operand the session does not hold is a resource with no triple, so no value:
    // null (2026-12-13, see get_aggregate_operands)
    auto pr = get_aggregate_operands(sess->rmgr(), lhs, rhs);
    if(not pr.first or not pr.second) return rdf::Null();
    return doMinMaxOf(this->rs, pr.first, pr.second, false);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    VLOG(40)<<"MaxOfVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";
    return registerCallback4MinMaxOf(rs, vertex, 
      get_resource(rs, std::forward<ExprBase::ExprDataType>(lhs)), 
      get_resource(rs, std::forward<ExprBase::ExprDataType>(rhs)));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// MinOfVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct MinOfVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  MinOfVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(aggregate_is_null_v<T, U>) return rdf::Null();
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for min_of: ("<<lhs<<", "<<rhs<<")");
  }

  // The subject is a named resource or a blank node, a row multi_lookup serves
  // (2026-12-11; a blank node was null earlier that day, and threw before)
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}

  template<class S>
  RDFTTYPE aggregate(S const& lhs, rdf::NamedResource const& rhs)const
  {
    if(not this->rs) return rdf::Null();
    auto * sess = this->rs->rdf_session();
    // An operand the session does not hold is a resource with no triple, so no value:
    // null (2026-12-13, see get_aggregate_operands)
    auto pr = get_aggregate_operands(sess->rmgr(), lhs, rhs);
    if(not pr.first or not pr.second) return rdf::Null();
    return doMinMaxOf(this->rs, pr.first, pr.second, true);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    VLOG(40)<<"MinOfVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";
    return registerCallback4MinMaxOf(rs, vertex, 
      get_resource(rs, std::forward<ExprBase::ExprDataType>(lhs)), 
      get_resource(rs, std::forward<ExprBase::ExprDataType>(rhs)));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// SortedHeadVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct SortedHeadVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  SortedHeadVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(aggregate_is_null_v<T, U>) return rdf::Null();
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for sorted_head: ("<<lhs<<", "<<rhs<<")");
  }

  // The subject is a named resource or a blank node, a row multi_lookup serves
  // (2026-12-11; a blank node was null earlier that day, and threw before)
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}

  template<class S>
  RDFTTYPE aggregate(S const& lhs, rdf::NamedResource const& rhs)const
  {
    if(not this->rs) return rdf::Null();   // no session, no values
    auto * sess = this->rs->rdf_session();
    // The configuration is checked first, so a broken one throws whatever the subject
    // (2026-12-13). A configuration the session does not hold has none of the three
    // properties: the configuration error below. A subject it does not hold has no
    // values: null, once the configuration is checked (see get_aggregate_operands)
    auto pr = get_aggregate_operands(sess->rmgr(), lhs, rhs);
    auto const* jr = sess->rmgr()->jets();
    auto config = [&](rdf::r_index p) { return pr.second ? sess->get_object(pr.second, p) : nullptr; };
    auto objp  = config(jr->jets__entity_property);
    auto datap = config(jr->jets__value_property);
    auto op    = config(jr->jets__operator);
    // op must be text literal with value "<" or ">"
    // objp and datap must be resources, the properties walked: a literal there (until
    // 2026-11-14) matched no triple and gave null silently. See names_a_property
    bool err = not names_a_property(objp) or not names_a_property(datap);
    bool is_min = true;
    // op is null when the config has no jets:operator: the config error below, not a
    // null dereference (until 2026-11-13 it crashed the process)
    if(op != nullptr and op->which() == rdf::rdf_literal_string_t) {
      auto const& opv = boost::get<rdf::LString>(op)->data;
      if(opv == "<") {
        is_min = true;
      } else if(opv == ">") {
        is_min = false;
      } else {
        err = true;
      }
    } else {
      err = true;
    }
    if(err) {
      RETE_EXCEPTION(
        "Invalid config for sorted_head, must have "
        "jets:operator, jets:entity_property, and jets:value_property set, "
        "jets:entity_property and jets:value_property must be resources (properties), not literals, and "
        "jets:operator must be a text literal with value '<' or '>' (single char text)"
      );
    }
    if(not pr.first) return rdf::Null();
    ApplyMinMaxVisitor av(this->rs, is_min, true);
    return av(pr.first, objp, datap);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    VLOG(40)<<"SortedHeadVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";

    // false: sorted_head has no direct-property form, its rhs must be a config since it
    // needs jets:operator as well.
    return register_callbacks_for_aggregate(rs, vertex,
      get_resource(rs, std::forward<ExprBase::ExprDataType>(rhs)), false);
  }

  ReteSession * rs;
  BetaRow const* br;
};

// SUM VALUES ==========================================================================

// The sum of a property's values, which do not depend on the order the graph holds them
// in (a hash set's, which varies from run to run):
//  - a null is skipped wherever it comes; no value, or only nulls, is null. Until
//    2026-10 a null met first made the whole sum null and one met later was skipped;
//  - numbers: a double present makes the sum a double, every value converted, summed in
//    the order met, so the order can move the last bit only. Integers alone are summed
//    exactly and take the widest integer type present (int32 < uint32 < int64 < uint64),
//    or int64, then double, when the sum does not fit it. Until 2026-10 the first value
//    met set the type, so an int met before a double truncated the double;
//  - a value that is not a number (text, a date, a resource) cannot be summed, and makes
//    the sum null, wherever it comes. Until 2026-10 sum_values folded with +, so text
//    concatenated and a mix depended on the order (5, "x", 2 gave "x25" or no answer).
// The retired Go engine's SumValuesOp followed the same rules.
class SumOfValues {
 public:
  // false: a value that is not a number was met, and the sum is null
  inline bool add(rdf::RdfAstType const& v)
  {
    switch(v.which()) {
    case rdf::rdf_null_t:           return true;
    case rdf::rdf_literal_int32_t:  return add_int(boost::get<rdf::LInt32>(v).data, 0);
    case rdf::rdf_literal_uint32_t: return add_int(boost::get<rdf::LUInt32>(v).data, 1);
    case rdf::rdf_literal_int64_t:  return add_int(boost::get<rdf::LInt64>(v).data, 2);
    case rdf::rdf_literal_uint64_t: return add_int(boost::get<rdf::LUInt64>(v).data, 3);
    case rdf::rdf_literal_double_t:
      count_++;
      has_double_ = true;
      dsum_ += boost::get<rdf::LDouble>(v).data;
      return true;
    default: return false;
    }
  }

  inline RDFTTYPE result()const
  {
    if(count_ == 0) return rdf::Null();
    if(has_double_) return rdf::LDouble{dsum_};
    switch(rank_) {
    case 0: if(fits<int32_t>())  return rdf::LInt32{static_cast<int32_t>(isum_)};   break;
    case 1: if(fits<uint32_t>()) return rdf::LUInt32{static_cast<uint32_t>(isum_)}; break;
    case 2: break;
    default: if(fits<uint64_t>()) return rdf::LUInt64{static_cast<uint64_t>(isum_)}; break;
    }
    if(fits<int64_t>()) return rdf::LInt64{static_cast<int64_t>(isum_)};
    return rdf::LDouble{static_cast<double>(isum_)};
  }

 private:
  template<class I>
  inline bool add_int(I v, int rank)
  {
    count_++;
    isum_ += v;
    dsum_ += static_cast<double>(v);
    if(rank > rank_) rank_ = rank;
    return true;
  }

  template<class I>
  inline bool fits()const
  {
    return isum_ >= static_cast<__int128>(std::numeric_limits<I>::min()) and
           isum_ <= static_cast<__int128>(std::numeric_limits<I>::max());
  }

  int count_{0};
  int rank_{-1};
  bool has_double_{false};
  __int128 isum_{0};
  double dsum_{0};
};

struct ApplySumValuesVisitor
{
  ApplySumValuesVisitor(ReteSession * rs): rs(rs) {}

  // Apply the visitor to find:
  //  - case objp is nullptr: the sum of ?v in (s, datap, ?v)
  //  - case datap is not nullptr: the sum of ?v in (s, objp, ?o).(?o, datap, ?v)
  RDFTTYPE operator()(rdf::r_index s, rdf::r_index objp, rdf::r_index datap)const
  {
    if(not datap) {
      RETE_EXCEPTION("Invalid arguments for ApplySumValuesVisitor, cannot have null datap");
    }
    SumOfValues sum;
    bool numbers = true;
    for_each_value(s, objp, datap, [&](rdf::RdfAstType const& v) {
      numbers = numbers and sum.add(v);
    });
    if(not numbers) return rdf::Null();
    return sum.result();
  }

  // f(value) for each value, in the order the graph holds them
  template<class F>
  void for_each_value(rdf::r_index s, rdf::r_index objp, rdf::r_index datap, F && f)const
  {
    if(objp == nullptr) {
      // ?v: (s, datap, ?v)
      auto itor = rs->rdf_session()->find(s, datap);
      while(!itor.is_end()) {
        auto val = itor.get_object();
        if(not val) {
          RETE_EXCEPTION("BUG in ApplySumValuesVisitor: unexpected null value");
        }
        f(*val);
        itor.next();
      }
    } else {
      // ?v: (s, objp, ?o).(?o, datap, ?v)
      auto itor = rs->rdf_session()->find(s, objp);
      while(!itor.is_end()) {
        auto val = rs->rdf_session()->get_object(itor.get_object(), datap);
        if(val) f(*val);
        itor.next();
      }
    }
  }

  ReteSession * rs;
};

// SumValuesVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct SumValuesVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  SumValuesVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(aggregate_is_null_v<T, U>) return rdf::Null();
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for sum_values: ("<<lhs<<", "<<rhs<<")");
  }

  // The subject is a named resource or a blank node, a row multi_lookup serves
  // (2026-12-11; a blank node was null earlier that day, and threw before)
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}

  template<class S>
  RDFTTYPE aggregate(S const& lhs, rdf::NamedResource const& rhs)const
  {
    if(not this->rs) return rdf::Null();   // no session, no values
    auto * sess = this->rs->rdf_session();
    // An operand the session does not hold is a resource with no triple, so no value:
    // null (2026-12-13, see get_aggregate_operands)
    auto pr = get_aggregate_operands(sess->rmgr(), lhs, rhs);
    if(not pr.first or not pr.second) return rdf::Null();
    ApplySumValuesVisitor av(this->rs);
    auto const* jr = sess->rmgr()->jets();
    auto datap = sess->get_object(pr.second, jr->jets__value_property);
    auto objp = sess->get_object(pr.second, jr->jets__entity_property);
    if(objp or datap) {
      // rhs is a config: its properties must be resources, and jets:entity_property
      // needs jets:value_property, as for join_values. A config with
      // jets:entity_property alone summed (lhs, objp, ?o).(?o, config, ?v), which is
      // nothing, and was null, silently, until 2026-11-14
      check_aggregate_config_properties("sum_values", pr.second, objp, datap);
      if(not datap) {
        RETE_EXCEPTION(
          "Invalid config for sum_values: config "<<pr.second<<" has jets:entity_property "
          "and no jets:value_property");
      }
    } else {
      // use rhs as data property, i.e. do the sum of ?v in (lhs, rhs, ?v)
      datap = pr.second;
    }
    return av(pr.first, objp, datap);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    VLOG(40)<<"SumValuesVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";

    // Until 2026-09-09 this returned 0 whenever the rhs carried no jets:value_property,
    // so (?s sum_values someMultiValuedProperty) had no truth maintenance at all in the
    // C++ engine while the Go SumValuesOp recomputed it. That fallback is now in
    // register_callbacks_for_aggregate, which also watches the entity property.
    return register_callbacks_for_aggregate(rs, vertex,
      get_resource(rs, std::forward<ExprBase::ExprDataType>(rhs)), true);
  }

  ReteSession * rs;
  BetaRow const* br;
};

// JOIN VALUES =========================================================================
// Fold a multi-valued property into ONE ordered string.
//
// Mirrors sum_values (see ApplySumValuesVisitor above) rather than inventing a shape:
// the same two config forms, the same truth-maintenance callback. What it adds is a
// jets:separator triple on the config and a sort.
//
// THE OUTPUT IS SORTED, AND THE REASON IS REPRODUCIBILITY RATHER THAN TASTE.
// An rdf multi-valued property is a *set* and has no order, so the iteration order is
// an implementation detail of the graph container. An unsorted join would therefore
// make the same entity produce a different string — and, downstream, a different LLM
// prompt — between two runs over identical data, which is noise injected straight into
// an experiment whose design is one variable. Sorting is on the *rendered* strings,
// byte-wise ascending, which is also what the Go engine did; ISO-8601 dates sort
// lexically into chronological order, so the sort costs nothing for the date case that
// motivated the operator.
//
// BEHAVIOUR, DECIDED AND DOCUMENTED:
//  - empty set   -> rdf::Null(). Nothing is asserted, exactly as sum_values does when it
//                   finds no value. An empty string would assert "this entity has an
//                   empty list", which is a different claim from "this entity has no
//                   list", and the rule author can still test for the absence.
//  - single value-> that value rendered, with no separator. A separator separates.
//  - null/absent -> skipped, and no empty slot is left behind. In the
//    values          entity_property+value_property form an object that carries no value
//                    property contributes nothing rather than an empty string, which
//                    matches min_of/max_of/sum_values, all of which skip nulls.
//  - duplicates  -> kept. This is a fold, not a distinct: two pharmacy claims filled on
//                   the same day are two fills, and dropping one would lose a fact.
//  - non-string  -> rendered by JoinTextVisitor below. Dates and datetimes render
//    values         ISO-8601 (YYYY-MM-DD, YYYY-MM-DDTHH:MM:SS), integers as decimal,
//                   doubles by rdf::double_to_text (shortest digits), named resources by
//                   name. The Go engine, since retired, rendered identically until its
//                   retirement: two engines that rendered a date differently would
//                   have been the same defect as two engines that supported
//                   different operators.
//
// The separator comes from (config, jets:separator, "..."). It is OPTIONAL and defaults
// to ", ": a missing separator running the values together is a worse failure than a
// sensible default, and the default is the one the fill-date case wants.

// Render one rdf value the way join_values wants it in the joined string.
// Not ToTextVisitor, which returns a literal; the text is the same: a double is written
// by rdf::double_to_text, as the Go engine's join_values wrote it. Until 2026-10 it was
// %g's six significant digits.
struct JoinTextVisitor: public boost::static_visitor<std::string>
{
  std::string operator()(rdf::RDFNull       const& )const{return {};}
  std::string operator()(rdf::BlankNode     const&v)const{return {"bn("+std::to_string(v.key)+")"};}
  std::string operator()(rdf::NamedResource const&v)const{return v.name;}
  std::string operator()(rdf::LInt32        const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LUInt32       const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LInt64        const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LUInt64       const&v)const{return std::to_string(v.data);}
  std::string operator()(rdf::LDouble       const&v)const{return rdf::double_to_text(v.data);}
  std::string operator()(rdf::LString       const&v)const{return v.data;}
  std::string operator()(rdf::LDate         const&v)const{return rdf::to_string(v.data);}
  std::string operator()(rdf::LDatetime     const&v)const{return rdf::to_string(v.data);}
};

inline std::string
join_render_value(rdf::r_index v)
{
  if(not v) return {};
  return boost::apply_visitor(JoinTextVisitor(), *v);
}

struct ApplyJoinValuesVisitor
{
  ApplyJoinValuesVisitor(ReteSession * rs, std::string separator)
    : rs(rs), separator(std::move(separator)) {}

  // Apply the visitor to find:
  //  - case objp is nullptr: the sorted join of ?v in (s, datap, ?v)
  //  - case objp is not nullptr: the sorted join of ?v in (s, objp, ?o).(?o, datap, ?v)
  RDFTTYPE operator()(rdf::r_index s, rdf::r_index objp, rdf::r_index datap)const
  {
    if(not datap) {
      RETE_EXCEPTION("Invalid arguments for ApplyJoinValuesVisitor, cannot have null datap");
    }
    std::vector<std::string> items;
    if(objp == nullptr) {
      // join ?v: (s, datap, ?v)
      auto itor = rs->rdf_session()->find(s, datap);
      while(!itor.is_end()) {
        auto val = itor.get_object();
        if(val and val->which() != rdf::rdf_null_t) {
          items.push_back(join_render_value(val));
        }
        itor.next();
      }
    } else {
      // join ?v: (s, objp, ?o).(?o, datap, ?v)
      auto itor = rs->rdf_session()->find(s, objp);
      while(!itor.is_end()) {
        auto val = rs->rdf_session()->get_object(itor.get_object(), datap);
        if(val and val->which() != rdf::rdf_null_t) {
          items.push_back(join_render_value(val));
        }
        itor.next();
      }
    }
    if(items.empty()) return rdf::RDFNull();
    std::sort(items.begin(), items.end());
    std::string res;
    bool is_first = true;
    for(auto const& item: items) {
      if(is_first) {
        is_first = false;
      } else {
        res += this->separator;
      }
      res += item;
    }
    return rdf::LString(std::move(res));
  }

  ReteSession * rs;
  std::string separator;
};

// JoinValuesVisitor * Add truth maintenance
// --------------------------------------------------------------------------------------
struct JoinValuesVisitor: public boost::static_visitor<RDFTTYPE>, public ReadsGraph
{
  JoinValuesVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(aggregate_is_null_v<T, U>) return rdf::Null();
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for join_values: ("<<lhs<<", "<<rhs<<")");
  }

  // The subject is a named resource or a blank node, a row multi_lookup serves
  // (2026-12-11; a blank node was null earlier that day, and threw before)
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return this->aggregate(lhs, rhs);}

  template<class S>
  RDFTTYPE aggregate(S const& lhs, rdf::NamedResource const& rhs)const
  {
    if(not this->rs) return rdf::Null();   // no session, no values
    auto * sess = this->rs->rdf_session();
    // An operand the session does not hold is a resource with no triple, so no value:
    // null (2026-12-13, see get_aggregate_operands)
    auto pr = get_aggregate_operands(sess->rmgr(), lhs, rhs);
    if(not pr.first or not pr.second) return rdf::Null();
    auto const* jr = sess->rmgr()->jets();
    // The separator is optional, defaulting to ", ".
    std::string separator{", "};
    auto sep = sess->get_object(pr.second, jr->jets__separator);
    if(sep) {
      if(sep->which() != rdf::rdf_literal_string_t) {
        RETE_EXCEPTION("Invalid argument for join_values: jets:separator must be a text literal, got "<<sep);
      }
      separator = boost::get<rdf::LString>(*sep).data;
    }
    ApplyJoinValuesVisitor av(this->rs, std::move(separator));
    // Three config forms, stated explicitly rather than fallen into, since a config
    // carrying jets:entity_property and no jets:value_property is a misconfiguration
    // (which sum_values, until 2026-11-14, silently turned into a null result).
    auto objp = sess->get_object(pr.second, jr->jets__entity_property);
    auto datap = sess->get_object(pr.second, jr->jets__value_property);
    // either property, when present, must be a resource: a literal gave null, silently,
    // until 2026-11-14
    check_aggregate_config_properties("join_values", pr.second, objp, datap);
    if(objp) {
      // (lhs, objp, ?o).(?o, datap, ?v) -- objp non functional, datap functional
      if(not datap) {
        RETE_EXCEPTION(
          "Invalid argument for join_values: config "<<rhs<<" has jets:entity_property "
          "and no jets:value_property");
      }
    } else if(datap) {
      // config carrying only jets:value_property: join ?v in (lhs, datap, ?v)
    } else {
      // rhs is itself the non functional data property: join ?v in (lhs, rhs, ?v)
      datap = pr.second;
    }
    return av(pr.first, objp, datap);
  }

  int
  register_callback(int vertex, ExprBase::ExprDataType && lhs, ExprBase::ExprDataType && rhs)const
  {
    VLOG(40)<<"JoinValuesVisitor::register callback for vertex "<<vertex<<" with pattern (*,"<<rhs<<",*)";

    // The properties to watch are jets:entity_property and jets:value_property when the
    // rhs is a config, and the rhs itself when it is the multi-valued property.
    //
    // The second case used to be join_values' own: SumValuesVisitor registered nothing
    // for it while the Go SumValuesOp did. That is fixed as of 2026-09-09 and both
    // go through register_callbacks_for_aggregate, which additionally watches the
    // entity property -- which none of these operators did, on either side.
    return register_callbacks_for_aggregate(rs, vertex,
      get_resource(rs, std::forward<ExprBase::ExprDataType>(rhs)), true);
  }

  ReteSession * rs;
  BetaRow const* br;
};

// ToIntVisitor
// --------------------------------------------------------------------------------------
// to_int and to_double of what they cannot read are null (2026-10-24): text that
// does not read as their type, empty or blank text, null, a named resource, a blank node
// or a date; and to_int of a NaN. Until then each threw in a session's rule,
// lexical_cast's bad_lexical_cast or "NULL arguments for to_int", and a NaN was converted
// to int32 by undefined behaviour, which numeric_cast does not check.
struct ToIntVisitorImpl: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  ToIntVisitorImpl(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T> RDFTTYPE operator()(T) const {return rdf::Null();}   // nothing to read

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs)const
  {
    if(std::isnan(lhs.data)) return rdf::Null();
    return rdf::LInt32{boost::numeric_cast<int32_t>(lhs.data)};
  }
  RDFTTYPE operator()(rdf::LString lhs)const
  {
    int32_t v;
    auto view = rdf::trim_view(lhs.data);
    if(view.empty() or not boost::conversion::try_lexical_convert(view, v)) return rdf::Null();
    return rdf::LInt32(v);
  }

  ReteSession * rs;
  BetaRow const* br;
};

// a number out of int32's range is null
using ToIntVisitor = NullWhenOutOfRange<ToIntVisitorImpl>;

// ToDoubleVisitor
// --------------------------------------------------------------------------------------
struct ToDoubleVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  ToDoubleVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T> RDFTTYPE operator()(T) const {return rdf::Null();}   // nothing to read

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return rdf::LDouble{boost::numeric_cast<double_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return rdf::LDouble{boost::numeric_cast<double_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return rdf::LDouble{boost::numeric_cast<double_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return rdf::LDouble{boost::numeric_cast<double_t>(lhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LString lhs)const
  {
    double_t v;
    auto view = rdf::trim_view(lhs.data);
    if(view.empty() or not boost::conversion::try_lexical_convert(view, v)) return rdf::Null();
    return rdf::LDouble(v);
  }

  ReteSession * rs;
  BetaRow const* br;
};

// ToTextVisitor
// --------------------------------------------------------------------------------------
// to_text of a blank node, the one value it does not write, is null, with a row or
// without (2026-11-27), as a type mismatch is in + - * / and abs, and as to_int and
// to_double are of what they cannot read. Until then it threw in a session's rule,
// which failed the session, and was null only with no beta row.
struct ToTextVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  ToTextVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T> RDFTTYPE operator()(T) const {return rdf::Null();}   // a blank node

  RDFTTYPE operator()(rdf::RDFNull   lhs)const{return rdf::LString{std::string("null")};}
  RDFTTYPE operator()(rdf::LInt32    lhs)const{return rdf::LString{std::to_string(lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32   lhs)const{return rdf::LString{std::to_string(lhs.data)};}
  RDFTTYPE operator()(rdf::LInt64    lhs)const{return rdf::LString{std::to_string(lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64   lhs)const{return rdf::LString{std::to_string(lhs.data)};}
  RDFTTYPE operator()(rdf::LDouble   lhs)const{return rdf::LString{rdf::double_to_text(lhs.data)};}
  RDFTTYPE operator()(rdf::LString   lhs)const{return lhs;}
  RDFTTYPE operator()(rdf::LDate     lhs)const{return rdf::LString{rdf::to_string(lhs.data)};}
  RDFTTYPE operator()(rdf::LDatetime lhs)const{return rdf::LString{rdf::to_string(lhs.data)};}
  RDFTTYPE operator()(rdf::NamedResource lhs)const{return rdf::LString{lhs.name};}
  ReteSession * rs;
  BetaRow const* br;
};



} // namespace jets::rete
#endif // JETS_RETE_EXPR_OP_ARITHMETICS_H
