#ifndef JETS_RETE_EXPR_OP_LOGICS_H
#define JETS_RETE_EXPR_OP_LOGICS_H

#include <cctype>
#include <cstdint>
#include <type_traits>
#include <algorithm>
#include <string>
#include <memory>
#include <optional>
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

using RDFTTYPE = rdf::RdfAstType;

// EqVisitor
// --------------------------------------------------------------------------------------
// Comparing numbers (2026-10): integers with integers by value (std::cmp_*); any
// double operand compares as two doubles, by rdf::is_eq, is_lt, ... (15 significant
// digits), so a NaN or an infinity is never equal or ordered. Until 2026-10 == cast the
// double to the integer's type (5 == 5.5 was true, a double out of the type's range
// threw) and < <= > >= compared without rounding. The retired Go engine followed the same table.
struct EqVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  // Fully expanded example to serve as template
  EqVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  EqVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::RDFNull       rhs)const{return rdf::True();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LInt32        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LUInt32       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LInt64        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LUInt64       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LDouble       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::BlankNode     rhs)const{return rdf::LInt32{lhs.key == rhs.key};}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LInt32        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LUInt32       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LInt64        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LUInt64       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LDouble       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return rdf::LInt32{lhs.name == rhs.name};}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LInt32        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LUInt32       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LInt64        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LUInt64       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LDouble       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{is_eq(lhs, rhs)};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LString       rhs)const{return rdf::False();}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LInt32        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LUInt32       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LInt64        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LUInt64       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LDouble       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{lhs.data == rhs.data};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDate       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LDate       rhs)const{return rdf::False();}
  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LDatetime   rhs)const{return rdf::False();}
  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LInt32        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LUInt32       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LInt64        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LUInt64       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDouble       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LString       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data == rhs.data};}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{rdf::to_datetime(std::move(lhs.data)) == rhs.data};}
  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::BlankNode     rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::NamedResource rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LInt32        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LUInt32       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LInt64        rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LUInt64       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDouble       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LString       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data == rdf::to_datetime(std::move(rhs.data))};}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{lhs.data == rhs.data};}
  
  ReteSession * rs;
  BetaRow const* br;
};

// NeVisitor
// --------------------------------------------------------------------------------------
struct NeVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  NeVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  NeVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::True();};
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::BlankNode     rhs)const{return rdf::LInt32{lhs.key != rhs.key};}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return rdf::LInt32{lhs.name != rhs.name};}

  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_not_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{!rdf::is_eq(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{!is_eq(lhs, rhs)};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{lhs.data != rhs.data};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data != rhs.data};}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{rdf::to_datetime(std::move(lhs.data)) != rhs.data};}  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data != rdf::to_datetime(std::move(rhs.data))};}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{lhs.data != rhs.data};}
  
  ReteSession * rs;
  BetaRow const* br;
};

// LeVisitor
// --------------------------------------------------------------------------------------
struct LeVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  LeVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  LeVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::False();};
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::RDFNull       rhs)const{return rdf::True();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::BlankNode     rhs)const{return rdf::LInt32{lhs.key <= rhs.key};}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return rdf::LInt32{lhs.name <= rhs.name};}

  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{rdf::is_le(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{is_le(lhs, rhs)};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{lhs.data <= rhs.data};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data <= rhs.data};}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{rdf::to_datetime(std::move(lhs.data)) <= rhs.data};}  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data <= rdf::to_datetime(std::move(rhs.data))};}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{lhs.data <= rhs.data};}

  ReteSession * rs;
  BetaRow const* br;
};

// LtVisitor
// --------------------------------------------------------------------------------------
struct LtVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  LtVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  LtVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::False();};
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::BlankNode     rhs)const{return rdf::LInt32{lhs.key < rhs.key};}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return rdf::LInt32{lhs.name < rhs.name};}

  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_less(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{rdf::is_lt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{is_lt(lhs, rhs)};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{lhs.data < rhs.data};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data < rhs.data};}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{rdf::to_datetime(std::move(lhs.data)) < rhs.data};}  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data < rdf::to_datetime(std::move(rhs.data))};}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{lhs.data < rhs.data};}

  ReteSession * rs;
  BetaRow const* br;
};

// GeVisitor
// --------------------------------------------------------------------------------------
struct GeVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  GeVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  GeVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::False();};
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::RDFNull       rhs)const{return rdf::True();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::BlankNode     rhs)const{return rdf::LInt32{lhs.key >= rhs.key};}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return rdf::LInt32{lhs.name >= rhs.name};}

  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater_equal(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{rdf::is_ge(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{is_ge(lhs, rhs)};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{lhs.data >= rhs.data};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data >= rhs.data};}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{rdf::to_datetime(std::move(lhs.data)) >= rhs.data};}  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data >= rdf::to_datetime(std::move(rhs.data))};}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{lhs.data >= rhs.data};}

  ReteSession * rs;
  BetaRow const* br;
};

// GtVisitor
// --------------------------------------------------------------------------------------
struct GtVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  GtVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  GtVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::False();};
  RDFTTYPE operator()(rdf::RDFNull       lhs, rdf::RDFNull       rhs)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode     lhs, rdf::BlankNode     rhs)const{return rdf::LInt32{lhs.key > rhs.key};}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return rdf::LInt32{lhs.name > rhs.name};}

  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{std::cmp_greater(lhs.data, rhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{rdf::is_gt(rdf::LDouble{static_cast<double>(lhs.data)}, rdf::LDouble{static_cast<double>(rhs.data)})};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{is_gt(lhs, rhs)};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{lhs.data > rhs.data};}

  // -------------------------------------------------------------------------------------------
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data > rhs.data};}
  RDFTTYPE operator()(rdf::LDate       lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{rdf::to_datetime(std::move(lhs.data)) > rhs.data};}  
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDate         rhs)const{return rdf::LInt32{lhs.data > rdf::to_datetime(std::move(rhs.data))};}
  RDFTTYPE operator()(rdf::LDatetime   lhs, rdf::LDatetime     rhs)const{return rdf::LInt32{lhs.data > rhs.data};}

  ReteSession * rs;
  BetaRow const* br;
};

// Whether v is a number other than zero, a NaN included, as `and` and `or` read one
struct IsNonZeroNumber: public boost::static_visitor<bool>
{
  template<class T> bool operator()(T const&)const{return false;}
  bool operator()(rdf::LInt32  const& v)const{return v.data != 0;}
  bool operator()(rdf::LUInt32 const& v)const{return v.data != 0;}
  bool operator()(rdf::LInt64  const& v)const{return v.data != 0;}
  bool operator()(rdf::LUInt64 const& v)const{return v.data != 0;}
  bool operator()(rdf::LDouble const& v)const{return v.data != 0;}
};
inline bool
is_number(RDFTTYPE const& v)
{
  switch(v.which()) {
    case rdf::rdf_literal_int32_t:
    case rdf::rdf_literal_uint32_t:
    case rdf::rdf_literal_int64_t:
    case rdf::rdf_literal_uint64_t:
    case rdf::rdf_literal_double_t:
      return true;
    default:
      return false;
  }
}

// AndVisitor
// --------------------------------------------------------------------------------------
// The table: two numbers are true when both are not zero, two texts when both are not
// empty, and anything else is false.
//
// Short circuit (2026-12-10): the right operand is not evaluated when the left one
// decides, which is when the table gives false whatever the right one is: a left operand
// that is zero, empty text, null, a resource, a blank node, a date or a datetime. So
// (is_literal ?x) and ((trim ?x) == "") no longer evaluates trim when ?x is not a
// literal. The result is the table's in every case; only a right operand that threw, or
// recorded a jets:exception, or minted a resource, behaves differently: it is not
// evaluated. Until then both operands were evaluated.
struct AndVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public ShortCircuits
{
  AndVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  AndVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  static std::optional<RDFTTYPE> left_decides(RDFTTYPE const& lhs)
  {
    if(is_number(lhs)) {
      if(boost::apply_visitor(IsNonZeroNumber(), lhs)) return std::nullopt;
      return rdf::False();
    }
    if(auto const* text = boost::get<rdf::LString>(&lhs)) {
      if(not text->data.empty()) return std::nullopt;
    }
    return rdf::False();
  }
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::False();};
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data and rhs.data};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{!lhs.data.empty() and !rhs.data.empty()};}

  ReteSession * rs;
  BetaRow const* br;
};

// OrVisitor
// --------------------------------------------------------------------------------------
// The table: two numbers are true when either is not zero, two texts when either is not
// empty, and anything else is false, a number that is not zero with an operand that is
// not a number included.
//
// Short circuit (2026-12-10): the right operand is not evaluated when the left one
// decides, which is when the table gives false whatever the right one is: a left operand
// that is neither a number nor text (null, a resource, a blank node, a date, a
// datetime). A left operand that is true does NOT decide: the table then gives true for a
// right operand that is a number and false for one that is not, so the right operand is
// still evaluated. The result is the table's in every case.
struct OrVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public ShortCircuits
{
  OrVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  OrVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  static std::optional<RDFTTYPE> left_decides(RDFTTYPE const& lhs)
  {
    if(is_number(lhs) or lhs.which() == rdf::rdf_literal_string_t) return std::nullopt;
    return rdf::False();
  }
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const {return rdf::False();};
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt32        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}

  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt32       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}

  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LInt64        lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}

  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LUInt64       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}

  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt32        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt32       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LInt64        rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LUInt64       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}
  RDFTTYPE operator()(rdf::LDouble       lhs, rdf::LDouble       rhs)const{return rdf::LInt32{lhs.data or rhs.data};}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return rdf::LInt32{!lhs.data.empty() or !rhs.data.empty()};}

  ReteSession * rs;
  BetaRow const* br;
};

// NotVisitor
// --------------------------------------------------------------------------------------
struct NotVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  NotVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  NotVisitor(): rs(nullptr), br(nullptr) {}
  template<class T> RDFTTYPE operator()(T lhs) const {if(br==nullptr) return rdf::Null(); else RETE_EXCEPTION("Invalid arguments for not: ("<<lhs<<")");};

  RDFTTYPE operator()(rdf::LInt32  lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(not lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt32 lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(not lhs.data)};}
  RDFTTYPE operator()(rdf::LInt64  lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(not lhs.data)};}
  RDFTTYPE operator()(rdf::LUInt64 lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(not lhs.data)};}
  RDFTTYPE operator()(rdf::LDouble lhs)const{return rdf::LInt32{boost::numeric_cast<int32_t>(not lhs.data)};}
  // Text is read as a bool. It raised "Invalid arguments for not" until
  // 2026-10-11, even for "false". Empty text is null; text outside the accepted
  // spellings raises a jets:exception; both give null.
  RDFTTYPE operator()(rdf::LString lhs)const
  {
    switch(rdf::parse_bool(lhs.data)) {
    case rdf::ParsedBool::True:  return rdf::LInt32{0};
    case rdf::ParsedBool::False: return rdf::LInt32{1};
    case rdf::ParsedBool::Null:  return rdf::Null();
    default:
      raise_exception(rs, "error: a rule tested text for truth: " + rdf::not_a_bool_message(lhs.data));
      return rdf::Null();
    }
  }

  ReteSession * rs;
  BetaRow const* br;
};

} // namespace jets::rete
#endif // JETS_RETE_EXPR_OP_LOGICS_H
