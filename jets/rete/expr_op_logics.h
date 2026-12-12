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

// The truth of an operand of `and` and `or`, which is a filter's truth (truth_of,
// rete_session.cc), so that the compiler joining an antecedent's filters with `and`
// (jet_rule_listener_optimization.go) never changes what one of them means:
//  - a number is true when it is not zero, a NaN included;
//  - text is read with rdf::parse_bool: the spellings of true are true, those of false
//    are false, and empty text (parse_bool's Null) is not true. Text outside the
//    spellings raises a jets:exception naming it, as NotVisitor does, and the
//    expression is null (LogicalTruth::Error);
//  - a named resource, a blank node, a date and a datetime are true (2026-12-11);
//  - null is not true.
// Every type but text is read by rdf::to_bool_visitor, as a filter reads it.
// Earlier on 2026-12-11 (jetstore#2829) `and` and `or` read a resource, a blank node,
// a date and a datetime as not true, so a bare filter [?x] on one passed alone and
// failed once the compiler joined it to another filter. Before jetstore#2829 they read
// any text that was not empty as true, so "false" and "false" was true, and gave false
// for any pair that was not two numbers or two texts, so 1 or null, and 1 or "x", were
// false; a resource with a resource, and a date with a date, were false too.
enum class LogicalTruth { False, True, Error };

struct LogicalTruthOf: public boost::static_visitor<LogicalTruth>
{
  explicit LogicalTruthOf(ReteSession * rs): rs(rs) {}
  template<class T> LogicalTruth operator()(T const& v)const{return of(rdf::to_bool_visitor()(v));}
  LogicalTruth operator()(rdf::LString const& v)const
  {
    switch(rdf::parse_bool(v.data)) {
    case rdf::ParsedBool::True:  return LogicalTruth::True;
    case rdf::ParsedBool::False: return LogicalTruth::False;
    case rdf::ParsedBool::Null:  return LogicalTruth::False;
    default:
      raise_exception(rs, "error: a rule tested text for truth: " + rdf::not_a_bool_message(v.data));
      return LogicalTruth::Error;
    }
  }
  static LogicalTruth of(bool b) {return b ? LogicalTruth::True : LogicalTruth::False;}
  ReteSession * rs;
};

// The result of `and` or `or` once one operand's truth decides it, or of the right
// operand's truth when it is the last to be read
inline RDFTTYPE
logical_result(LogicalTruth t)
{
  switch(t) {
  case LogicalTruth::True:  return rdf::True();
  case LogicalTruth::False: return rdf::False();
  default:                  return rdf::Null();
  }
}

// AndVisitor
// --------------------------------------------------------------------------------------
// The table (2026-12-11): each operand is read by LogicalTruthOf, the left one first.
// The result is 1 when both are true and 0 when one is not; an operand that is text
// outside the spellings of a bool raises a jets:exception and the result is null.
//
// Short circuit: the right operand is not evaluated when the left one decides, which is
// when the left one is not true (the result is 0) or raised an exception (the result is
// null, and only the left operand's exception is raised). So
// (is_literal ?x) and ((trim ?x) == "") does not evaluate trim when ?x is not a literal.
//
// Until 2026-12-11 (since 2026-12-10, when the short circuit was added) the table read
// two numbers by whether they were zero, two texts by whether they were empty, and gave
// 0 for any other pair; the left operand decided when it was zero, empty text, or
// neither a number nor text. Until 2026-12-10 both operands were always evaluated.
struct AndVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public ShortCircuits
{
  AndVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  AndVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  static std::optional<RDFTTYPE> left_decides(ReteSession * rs, RDFTTYPE const& lhs)
  {
    return decides(boost::apply_visitor(LogicalTruthOf(rs), lhs));
  }
  static std::optional<RDFTTYPE> decides(LogicalTruth left)
  {
    if(left == LogicalTruth::True) return std::nullopt;
    return logical_result(left);
  }
  template<class T, class U> RDFTTYPE operator()(T const& lhs, U const& rhs)const
  {
    if(auto decided = decides(LogicalTruthOf(rs)(lhs))) return *std::move(decided);
    return logical_result(LogicalTruthOf(rs)(rhs));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// OrVisitor
// --------------------------------------------------------------------------------------
// The table (2026-12-11): each operand is read by LogicalTruthOf, the left one first.
// The result is 1 when either is true and 0 when neither is; an operand that is text
// outside the spellings of a bool raises a jets:exception and the result is null.
//
// Short circuit: the right operand is not evaluated when the left one decides, which is
// when the left one is true (the result is 1) or raised an exception (the result is
// null, and only the left operand's exception is raised).
//
// Until 2026-12-11 (since 2026-12-10, when the short circuit was added) the table read
// two numbers by whether either was not zero, two texts by whether either was not empty,
// and gave 0 for any other pair, so 1 or null was 0; the left operand decided only when
// it was neither a number nor text. Until 2026-12-10 both operands were always
// evaluated.
struct OrVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public ShortCircuits
{
  OrVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  OrVisitor(): rs(nullptr), br(nullptr) {} // for use by other operators
  static std::optional<RDFTTYPE> left_decides(ReteSession * rs, RDFTTYPE const& lhs)
  {
    return decides(boost::apply_visitor(LogicalTruthOf(rs), lhs));
  }
  static std::optional<RDFTTYPE> decides(LogicalTruth left)
  {
    if(left == LogicalTruth::False) return std::nullopt;
    return logical_result(left);
  }
  template<class T, class U> RDFTTYPE operator()(T const& lhs, U const& rhs)const
  {
    if(auto decided = decides(LogicalTruthOf(rs)(lhs))) return *std::move(decided);
    return logical_result(LogicalTruthOf(rs)(rhs));
  }

  ReteSession * rs;
  BetaRow const* br;
};

// NotVisitor
// --------------------------------------------------------------------------------------
// not is 0 for an operand a filter reads as true and 1 for one it reads as not true
// (LogicalTruthOf), and null for null and for text that is empty or not a bool. So not
// of a named resource, a blank node, a date or a datetime is 0 (2026-12-11): until then
// it threw "Invalid arguments for not" in a session's rule, which failed the session,
// and was null with no row. Every type has an overload, so there is no catch-all.
struct NotVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  NotVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  NotVisitor(): rs(nullptr), br(nullptr) {}
  // null in, null out (2026-12-11): until then not of null threw "Invalid arguments
  // for not" in a session's rule, which failed the session
  RDFTTYPE operator()(rdf::RDFNull)const{return rdf::Null();}
  RDFTTYPE operator()(rdf::NamedResource)const{return rdf::False();}
  RDFTTYPE operator()(rdf::BlankNode)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDate)const{return rdf::False();}
  RDFTTYPE operator()(rdf::LDatetime)const{return rdf::False();}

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
