#ifndef JETS_RETE_EXPR_OP_OTHERS_H
#define JETS_RETE_EXPR_OP_OTHERS_H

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
#include "../rete/lookup_sql_helper.h"

// This file contains basic operator used in rule expression 
// see ExprUnaryOp and ExprBinaryOp classes.
namespace jets::rete {

using RDFTTYPE = rdf::RdfAstType;

// LookupVisitor
// --------------------------------------------------------------------------------------
struct LookupVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public ReadsGraph
{
  // This operator is used as: lookup_uri lookup key where lookup_uri is a resource and key is a text literal or a resource
  LookupVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  // A table or a key of a type it does not take is null, and looks nothing up
  // (2026-10-24): a key that is null, a blank node, a double or a date, or a table named by
  // anything but a resource or text. Each threw in a session's rule until then, and a null
  // or blank-node key was made null first.
  template<class T, class U> RDFTTYPE operator()(T, U) const {return rdf::Null();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->lookup(lhs.name, rhs.name);}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LInt32        rhs)const{return this->lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LUInt32       rhs)const{return this->lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LInt64        rhs)const{return this->lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LUInt64       rhs)const{return this->lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LString       rhs)const{return this->lookup(lhs.name, rhs.data);}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::NamedResource rhs)const{return this->lookup(lhs.data, rhs.name);}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LInt32        rhs)const{return this->lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LUInt32       rhs)const{return this->lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LInt64        rhs)const{return this->lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LUInt64       rhs)const{return this->lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return this->lookup(lhs.data, rhs.data);}
  
  RDFTTYPE lookup(std::string const& lookup_tbl, std::string const& key)const
  {
    RDFTTYPE out;
    auto helper = this->rs->rule_ms()->get_lookup_sql_helper();
    if(not helper) {
      RETE_EXCEPTION("Invalid lookup helper! Arguments: ("<<lookup_tbl<<", "<<key<<")");
    }
    if(helper->lookup(this->rs, lookup_tbl, key, &out)) {
      RETE_EXCEPTION("ERROR while calling lookup with arguments: ("<<lookup_tbl<<", "<<key<<")");
      return rdf::Null();
    }
    return out;
  }

  ReteSession * rs;
  BetaRow const* br;
};

// LookupRandVisitor
// --------------------------------------------------------------------------------------
// Visitor used to lookup table by random key
struct LookupRandVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public MintsResource
{
  explicit
  LookupRandVisitor(ReteSession * rs, BetaRow const* br): rs(rs){}
  template<class T> RDFTTYPE operator()(T) const{return rdf::Null();}
  RDFTTYPE operator()(rdf::NamedResource const&v)const{return this->lookup(v.name);}
  RDFTTYPE operator()(rdf::LString       const&v)const{return this->lookup(v.data);}
  
  RDFTTYPE lookup(std::string const& lookup_tbl)const
  {
    RDFTTYPE out;
    auto helper = this->rs->rule_ms()->get_lookup_sql_helper();
    if(not helper) {
      RETE_EXCEPTION("Invalid lookup helper! Arguments: ("<<lookup_tbl<<")");
    }
    if(helper->lookup_rand(this->rs, lookup_tbl, &out)) {
      RETE_EXCEPTION("ERROR while calling lookup_rand with arguments: ("<<lookup_tbl<<")");
      return rdf::Null();
    }
    return out;
  }

  ReteSession * rs;
};

// MultiLookupVisitor
// --------------------------------------------------------------------------------------
struct MultiLookupVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public ReadsGraph
{
  // This operator is used as: lookup_uri lookup key where lookup_uri is a resource and key is a text literal or a resource
  MultiLookupVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  // A table or a key of a type it does not take is null, and looks nothing up
  // (2026-10-24): a key that is null, a blank node, a double or a date, or a table named by
  // anything but a resource or text. Each threw in a session's rule until then, and a null
  // or blank-node key was made null first.
  template<class T, class U> RDFTTYPE operator()(T, U) const {return rdf::Null();}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::NamedResource rhs)const{return this->multi_lookup(lhs.name, rhs.name);}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LInt32        rhs)const{return this->multi_lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LUInt32       rhs)const{return this->multi_lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LInt64        rhs)const{return this->multi_lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LUInt64       rhs)const{return this->multi_lookup(lhs.name, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::NamedResource lhs, rdf::LString       rhs)const{return this->multi_lookup(lhs.name, rhs.data);}

  RDFTTYPE operator()(rdf::LString       lhs, rdf::NamedResource rhs)const{return this->multi_lookup(lhs.data, rhs.name);}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LInt32        rhs)const{return this->multi_lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LUInt32       rhs)const{return this->multi_lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LInt64        rhs)const{return this->multi_lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LUInt64       rhs)const{return this->multi_lookup(lhs.data, std::to_string(rhs.data));}
  RDFTTYPE operator()(rdf::LString       lhs, rdf::LString       rhs)const{return this->multi_lookup(lhs.data, rhs.data);}
  
  RDFTTYPE multi_lookup(std::string const& lookup_tbl, std::string const& key)const
  {
    RDFTTYPE out;
    auto helper = this->rs->rule_ms()->get_lookup_sql_helper();
    if(not helper) {
      RETE_EXCEPTION("Invalid (multi)lookup helper! Arguments: ("<<lookup_tbl<<", "<<key<<")");
    }
    if(helper->multi_lookup(this->rs, lookup_tbl, key, &out)) {
      RETE_EXCEPTION("ERROR while calling multi_lookup with arguments: ("<<lookup_tbl<<", "<<key<<")");
      return rdf::Null();
    }
    return out;
  }

  ReteSession * rs;
  BetaRow const* br;
};

// MultiLookupRandVisitor
// --------------------------------------------------------------------------------------
struct MultiLookupRandVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public MintsResource
{
  // This operator is used as: lookup_uri lookup key where lookup_uri is a resource and key is a text literal or a resource
  MultiLookupRandVisitor(ReteSession * rs, BetaRow const* ): rs(rs) {}
  template<class T> RDFTTYPE operator()(T) const{return rdf::Null();}
  RDFTTYPE operator()(rdf::NamedResource const&v)const{return this->lookup(v.name);}
  RDFTTYPE operator()(rdf::LString       const&v)const{return this->lookup(v.data);}
  
  RDFTTYPE lookup(std::string const& lookup_tbl)const
  {
    RDFTTYPE out;
    auto helper = this->rs->rule_ms()->get_lookup_sql_helper();
    if(not helper) {
      RETE_EXCEPTION("Invalid lookup helper! Arguments: ("<<lookup_tbl<<")");
    }
    if(helper->multi_lookup_rand(this->rs, lookup_tbl, &out)) {
      RETE_EXCEPTION("ERROR while calling multi_lookup_rand with arguments: ("<<lookup_tbl<<")");
      return rdf::Null();
    }
    return out;
  }

  ReteSession * rs;
};

// AgeAsOfVisitor
// Calculate the age (in years), typical use:  (dob age_as_of serviceDate)
// where dob and serviceDate are date literals
//
// age_as_of and age_in_months_as_of of operands they do not take are null, with a row
// or without (2026-11-27): anything but two dates, and for age_in_months_as_of also
// text that does not read as a date. So are + - * / and abs of a type mismatch, and
// to_int and to_double of what they cannot read (expr_op_arithmetics.h). Until then
// each threw in a session's rule, which failed the session, and was null only with no
// beta row; text that is not a date threw with no row too.
//
// A date that is not a date (not-a-date, or an infinity) is null too, either operand
// (2026-11-27), as date arithmetic on one is (date_plus_days in expr_op_arithmetics.h):
// boost threw std::out_of_range from year() of it, which failed the session.
//
// The age is the difference of the years, less one when the as-of date's month and day
// come before the birth date's (2026-12-20), so it goes up by one on the birthday itself.
// Someone born on 29 February is a year older on 1 March in a year that has no 29
// February, not on 28 February: (3, 1) is the first month and day not before (2, 29).
// That is what PostgreSQL's age() gives, and what this operator gave before.
// Until 2026-12-20 it compared the day of the year, which counts 29 February in a leap
// year, so when one of the two years was a leap year and the other not, a birthday after
// February was a day off: born 2000-03-01 (a leap year) was 24 on 2025-03-01 rather than
// 25, and born 2001-03-02 was 23 on 2024-03-01, a day early. Every other date is as it was.
// --------------------------------------------------------------------------------------
struct AgeAsOfVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  AgeAsOfVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  AgeAsOfVisitor(): rs(nullptr), br(nullptr) {}
  template<class T, class U> RDFTTYPE operator()(T, U)const{return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LDate lhs, rdf::LDate rhs)const
  {
    if(lhs.data.is_special() or rhs.data.is_special()) return rdf::Null();
    auto birthday = lhs.data;
    auto asOf = rhs.data;
    int age = asOf.year() - birthday.year();
    int asOfMonth = asOf.month().as_number();
    int birthMonth = birthday.month().as_number();
    if(asOfMonth < birthMonth or (asOfMonth == birthMonth and asOf.day() < birthday.day())) age -= 1;
    return rdf::LInt32{ age };
  }

  ReteSession * rs;
  BetaRow const* br;
};

// AgeInMonthsAsOfVisitor
// Calculate the age in whole months, typical use:  (dob age_in_months_as_of serviceDate)
// where dob is a date, or text that reads as one, and serviceDate a date.
//
// The age is the number of months from the birth month to the as-of month, less one when
// the as-of date's day comes before the birth date's (2026-12-20), so the age goes up by
// one each month on the day of the month the person was born on. A day the as-of
// month does not have is not reached in it: born on the 31st, the month counts on the 1st
// of the month after a shorter month, as someone born on 29 February is a year older on
// 1 March (AgeAsOfVisitor). That is what PostgreSQL's age() gives, and the age in months
// divided by 12, rounded down, is age_as_of. Before the birth date it is negative, -1 on
// the day before, as age_as_of is.
// Until 2026-12-20 it compared the day of the year: when the as-of date's was at most the
// birth date's it gave (years - 1) * 12 plus the as-of month, leaving out the months from
// the birth month to the end of that year, and otherwise it ignored the day. So it was up
// to 11 months too young, or a month too old: born 2000-07-27, on 2020-04-27 it gave 232
// for 237.
// --------------------------------------------------------------------------------------
struct AgeInMonthsAsOfVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  AgeInMonthsAsOfVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  AgeInMonthsAsOfVisitor(): rs(nullptr), br(nullptr) {}
  template<class T, class U> RDFTTYPE operator()(T, U)const{return rdf::Null();}   // a type mismatch

  RDFTTYPE operator()(rdf::LString lhs, rdf::LDate rhs)const
  {
    // text that does not read as a date is null
    return age_in_months(rdf::parse_date(lhs.data), rhs.data);
  }

  RDFTTYPE operator()(rdf::LDate lhs, rdf::LDate rhs)const
  {
    return age_in_months(lhs.data, rhs.data);
  }

  static RDFTTYPE age_in_months(rdf::date const& birthday, rdf::date const& asOf)
  {
    if(birthday.is_special() or asOf.is_special()) return rdf::Null();
    int months = (asOf.year() - birthday.year()) * 12
      + asOf.month().as_number() - birthday.month().as_number();
    if(asOf.day() < birthday.day()) months -= 1;
    return rdf::LInt32{ months };
  }

  ReteSession * rs;
  BetaRow const* br;
};

// to_timestamp, month_period_of, week_period_of and day_period_of
// --------------------------------------------------------------------------------------
// Each takes a date. The three periods are those the platform computes for a session's
// source period (CalculatePeriod in jets/datatable/source_period.go, which fills
// source_period, session_registry's periods and $DAY_PERIOD), so a rule can compare its
// dates with the session's period:
//   month_period_of = (year - 1970) * 12 + month
//   week_period_of  = unix time / 604800 + 1     (7 * 86400 seconds a week)
//   day_period_of   = unix time / 86400 + 1      (24 * 60 * 60 seconds a day)
// the division truncating toward zero in both languages, so 1970-01-01 is month 1, week 1
// and day 1, and the day before it is day 0. Until 2026-11-27 day_period_of divided by
// 84400, a typing slip: it ran ahead of the platform's day period by one more day about
// every 42 days from 1970, skipping an integer each time, so that 2026-11-27 was 21277
// against the platform's 20785; only 1969-11-20 to 1970-02-12 agreed.
//
// A date that is not a date (not-a-date, or an infinity) is null since 2026-11-27, as date
// arithmetic on one is: to_timestamp, week_period_of and day_period_of of it gave a
// meaningless number (to_timestamp 9223372036854 for not-a-date), and month_period_of
// threw from boost, which failed the session.
//
// Anything but a date is null since 2026-11-28, in a session's rule as with no row, as it
// is for age_as_of and to_text: a datetime, text, a number, a resource, a blank node or
// null. Until then it threw in a session's rule, which failed the session, and was null
// only with no beta row. A datetime is turned into its date with cast_to (ToTypeOfVisitor).

// ToTimestampVisitor
// --------------------------------------------------------------------------------------
struct ToTimestampVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  ToTimestampVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  ToTimestampVisitor(): rs(nullptr), br(nullptr) {}
  template<class T>RDFTTYPE operator()(T)const{return rdf::Null();}   // not a date
  RDFTTYPE operator()(rdf::LDate lhs)const
  {
    if(lhs.data.is_special()) return rdf::Null();
    return rdf::LInt64(rdf::to_timestamp(lhs.data));
  }
  ReteSession * rs;
  BetaRow const* br;
};

// MonthPeriodVisitor
// --------------------------------------------------------------------------------------
struct MonthPeriodVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  MonthPeriodVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  MonthPeriodVisitor(): rs(nullptr), br(nullptr) {}
  template<class T>RDFTTYPE operator()(T)const{return rdf::Null();}   // not a date
  RDFTTYPE operator()(rdf::LDate lhs)const
  {
    // monthPeriod = (year-1970)*12 + month
    if(lhs.data.is_special()) return rdf::Null();
    auto date = lhs.data;
    auto ymd = date.year_month_day();
    int month = ymd.month.as_number();
    int year = ymd.year;
    return rdf::LInt32((year-1970)*12 + month);
  }
  ReteSession * rs;
  BetaRow const* br;
};

// WeekPeriodVisitor
// --------------------------------------------------------------------------------------
struct WeekPeriodVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  WeekPeriodVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  WeekPeriodVisitor(): rs(nullptr), br(nullptr) {}
  template<class T>RDFTTYPE operator()(T)const{return rdf::Null();}   // not a date
  RDFTTYPE operator()(rdf::LDate lhs)const
  {
    // secPerDay = 24 * 60 * 60 = 86400
    // secPerWeek = 7 * secPerDay = 604800
    // weekPeriod = int(unixTime/secPerWeek + 1)
    if(lhs.data.is_special()) return rdf::Null();
    auto timestamp = rdf::to_timestamp(lhs.data);
    return rdf::LInt32(int((timestamp / 604800L) + 1L));
  }
  ReteSession * rs;
  BetaRow const* br;
};

// DayPeriodVisitor
// --------------------------------------------------------------------------------------
struct DayPeriodVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  DayPeriodVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  DayPeriodVisitor(): rs(nullptr), br(nullptr) {}
  template<class T>RDFTTYPE operator()(T)const{return rdf::Null();}   // not a date
  RDFTTYPE operator()(rdf::LDate lhs)const
  {
    // secPerDay = 24 * 60 * 60 = 86400
    // dayPeriod = int(unixTime/secPerDay + 1)
    if(lhs.data.is_special()) return rdf::Null();
    auto timestamp = rdf::to_timestamp(lhs.data);
    return rdf::LInt32(int((timestamp / 86400L) + 1L));
  }
  ReteSession * rs;
  BetaRow const* br;
};

// to_type_of and cast_to: ToTypeOfVisitor
// --------------------------------------------------------------------------------------
//   value cast_to type        type is a type name as text ("date", "datetime", "text",
//                             "int", "uint", "long", "ulong", "double", "resource"; "bool"
//                             is "int") or its number (rdf::rdf_literal_date_t, ...)
//   value to_type_of property property is a data property: the value is converted to the
//                             type the workspace declares for it (data_properties.type)
// Both convert the value with CastVisitor: a datetime to its date, text to a date or a
// datetime as a literal of that type is read (rdf::parse_date, rdf::parse_datetime), a
// date to a datetime at midnight, numbers to one another and anything to text. What does
// not convert is null, in a session's rule as with no row: text that is not a date or a
// number, a number out of the type's range, a conversion CastVisitor has no case for, and
// a type that is not a type (an unknown name or property). Enabled 2026-11-28. They were
// commented out of create_binary_expr in 2022, when the binary operators became visitors
// of values and ToTypeOfOperator, a struct over r_index, was not ported.

// DataTypeVisitor: the type the right operand names, or -1 when it names none.
struct DataTypeVisitor: public boost::static_visitor<int>, public NoCallbackNeeded
{
  DataTypeVisitor(ReteSession * rs, BetaRow const* ): rs(rs){}
  int operator()(rdf::RDFNull       const& )const{return rdf::rdf_null_t;}
  int operator()(rdf::BlankNode     const&v)const{return rdf::rdf_blank_node_t;}
  int operator()(rdf::NamedResource const&v)const
  {
    if(not this->rs or not this->rs->rule_ms()) return -1;
    auto helper = this->rs->rule_ms()->get_lookup_sql_helper();
    if(not helper) return -1;
    return helper->type_of(this->rs, v.name);
  }
  // a type's number, rdf::rdf_null_t to rdf::rdf_literal_datetime_t; any other is no type
  template<class N> static int type_number(N n)
  {
    if constexpr (std::is_signed_v<N>) {
      if(n < 0) return -1;
    }
    if(n > static_cast<N>(rdf::rdf_literal_datetime_t)) return -1;
    return static_cast<int>(n);
  }
  int operator()(rdf::LInt32        const&v)const{return type_number(v.data);}
  int operator()(rdf::LUInt32       const&v)const{return type_number(v.data);}
  int operator()(rdf::LInt64        const&v)const{return type_number(v.data);}
  int operator()(rdf::LUInt64       const&v)const{return type_number(v.data);}
  int operator()(rdf::LDouble       const& )const{return rdf::rdf_literal_double_t;}
  int operator()(rdf::LString       const&v)const{return rdf::type_name2which(v.data);}
  int operator()(rdf::LDate         const& )const{return rdf::rdf_literal_date_t;}
  int operator()(rdf::LDatetime     const& )const{return rdf::rdf_literal_datetime_t;}
  ReteSession * rs;
};
struct CastVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  CastVisitor(ReteSession * rs, int type): rs(rs), type(type){}
  RDFTTYPE operator()(rdf::RDFNull       const&v)const{return v;}
  RDFTTYPE operator()(rdf::BlankNode     const&v)const{return type==rdf::rdf_blank_node_t ? v : rdf::Null();}
  RDFTTYPE operator()(rdf::NamedResource const&v)const
  {
    switch (this->type) {
    case rdf::rdf_named_resource_t   : return v;
    case rdf::rdf_literal_string_t   : return rdf::LString(v.name);
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LInt32        const&v)const
  {
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(std::to_string(v.data));
    case rdf::rdf_literal_int32_t    : return v;
    case rdf::rdf_literal_uint32_t   : return rdf::LUInt32(boost::numeric_cast<uint32_t>(v.data));
    case rdf::rdf_literal_int64_t    : return rdf::LInt64(v.data);
    case rdf::rdf_literal_uint64_t   : return rdf::LUInt64(boost::numeric_cast<uint64_t>(v.data));
    case rdf::rdf_literal_double_t   : return rdf::LDouble(boost::numeric_cast<double>(v.data));
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LUInt32       const&v)const
  {
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(std::to_string(v.data));
    case rdf::rdf_literal_int32_t    : return rdf::LInt32(boost::numeric_cast<int32_t>(v.data));
    case rdf::rdf_literal_uint32_t   : return v;
    case rdf::rdf_literal_int64_t    : return rdf::LInt64(boost::numeric_cast<int64_t>(v.data));
    case rdf::rdf_literal_uint64_t   : return rdf::LUInt64(boost::numeric_cast<uint64_t>(v.data));
    case rdf::rdf_literal_double_t   : return rdf::LDouble(boost::numeric_cast<double>(v.data));
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LInt64        const&v)const
  {
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(std::to_string(v.data));
    case rdf::rdf_literal_int32_t    : return rdf::LInt32(boost::numeric_cast<int32_t>(v.data));
    case rdf::rdf_literal_uint32_t   : return rdf::LUInt32(boost::numeric_cast<uint32_t>(v.data));
    case rdf::rdf_literal_int64_t    : return v;
    case rdf::rdf_literal_uint64_t   : return rdf::LUInt64(boost::numeric_cast<uint64_t>(v.data));
    case rdf::rdf_literal_double_t   : return rdf::LDouble(boost::numeric_cast<double>(v.data));
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LUInt64       const&v)const
  {
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(std::to_string(v.data));
    case rdf::rdf_literal_int32_t    : return rdf::LInt32(boost::numeric_cast<int32_t>(v.data));
    case rdf::rdf_literal_uint32_t   : return rdf::LUInt32(boost::numeric_cast<uint32_t>(v.data));
    case rdf::rdf_literal_int64_t    : return rdf::LInt64(boost::numeric_cast<int64_t>(v.data));
    case rdf::rdf_literal_uint64_t   : return v;
    case rdf::rdf_literal_double_t   : return rdf::LDouble(boost::numeric_cast<double>(v.data));
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LDouble       const&v)const
  {
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(rdf::double_to_text(v.data));
    case rdf::rdf_literal_int32_t    : return rdf::LInt32(boost::numeric_cast<int32_t>(v.data));
    case rdf::rdf_literal_uint32_t   : return rdf::LUInt32(boost::numeric_cast<uint32_t>(v.data));
    case rdf::rdf_literal_int64_t    : return rdf::LInt64(boost::numeric_cast<int64_t>(v.data));
    case rdf::rdf_literal_uint64_t   : return rdf::LUInt64(boost::numeric_cast<uint64_t>(v.data));
    case rdf::rdf_literal_double_t   : return v;
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LString       const&v)const
  {
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return v;
    case rdf::rdf_literal_date_t     : {
      auto d = rdf::parse_date(v.data);
      if(d.is_special()) return rdf::Null();   // text that is not a date
      return rdf::LDate(d);
    }
    case rdf::rdf_literal_datetime_t : {
      auto dt = rdf::parse_datetime(v.data);
      if(dt.is_special()) return rdf::Null();   // text that is not a datetime
      return rdf::LDatetime(dt);
    }
    }

    auto view = rdf::trim_view(v.data);
    if(view.empty()) return rdf::RDFNull();

    // Text to an unsigned type is read as a signed number when it has a minus sign, so a
    // negative value is out of range (boost::bad_numeric_cast, null) and -0 is 0:
    // boost::lexical_cast to an unsigned type accepts a minus sign and wraps, "-1" to
    // 4294967295. Until 2026-11-28 uint read the text as int32_t, so "-1" was a uint
    // holding -1 and a uint above 2147483647 did not read.
    bool const negative = view.front() == '-';
    switch (this->type) {
    case rdf::rdf_literal_int32_t    : return rdf::LInt32(boost::lexical_cast<int32_t>(view));
    case rdf::rdf_literal_uint32_t   :
      if(negative) return rdf::LUInt32(boost::numeric_cast<uint32_t>(boost::lexical_cast<int64_t>(view)));
      return rdf::LUInt32(boost::lexical_cast<uint32_t>(view));
    case rdf::rdf_literal_int64_t    : return rdf::LInt64(boost::lexical_cast<int64_t>(view));
    case rdf::rdf_literal_uint64_t   :
      if(negative) return rdf::LUInt64(boost::numeric_cast<uint64_t>(boost::lexical_cast<int64_t>(view)));
      return rdf::LUInt64(boost::lexical_cast<uint64_t>(view));
    case rdf::rdf_literal_double_t   : return rdf::LDouble(boost::lexical_cast<double>(view));
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LDate         const&v)const
  {
    if(v.data.is_special()) return this->type == rdf::rdf_literal_date_t ? RDFTTYPE(v) : rdf::Null();
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(rdf::to_string(v.data));
    case rdf::rdf_literal_date_t     : return v;
    case rdf::rdf_literal_datetime_t : return rdf::LDatetime(rdf::to_datetime(v.data));
    default: return rdf::Null(); // return null by default
    }
  }
  RDFTTYPE operator()(rdf::LDatetime     const&v)const
  {
    if(v.data.is_special()) return this->type == rdf::rdf_literal_datetime_t ? RDFTTYPE(v) : rdf::Null();
    switch (this->type) {
    case rdf::rdf_literal_string_t   : return rdf::LString(rdf::to_string(v.data));
    case rdf::rdf_literal_date_t     : return rdf::LDate(v.data.date());
    case rdf::rdf_literal_datetime_t : return v;
    default: return rdf::Null(); // return null by default
    }
  }
  ReteSession * rs;
  int type;
};
struct ToTypeOfVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded
{
  ToTypeOfVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  ToTypeOfVisitor(): rs(nullptr), br(nullptr) {}
  template<class T, class U> RDFTTYPE operator()(T const& lhs, U const& rhs)const
  {
    int const type = DataTypeVisitor(this->rs, this->br)(rhs);
    if(type < 0) return rdf::Null();
    try {
      return CastVisitor(this->rs, type)(lhs);
    } catch(...) {
      // boost::bad_lexical_cast of text that is not a number, boost::bad_numeric_cast of
      // a number out of the type's range
      return rdf::Null();
    }
  }
  ReteSession * rs;
  BetaRow const* br;
};

// RangeVisitor
// --------------------------------------------------------------------------------------
struct RangeVisitor: public boost::static_visitor<RDFTTYPE>, public NoCallbackNeeded, public MintsResource
{
  // This operator is used as: (start_value range count)
  // It returns an iterator, i.e. it returns the subject (a blank node) of a set of triples:
  //      (subject, jets:range_value, value1)
  //      (subject, jets:range_value, value2)
  //                    . . .
  //      (subject, jets:range_value, valueN)
  // Where value1..N is: for(i=0; i<count; i++) start_value + i;
  //
  // A null operand, either side, is null in, null out (2026-12-11): until then it threw
  // "Invalid arguments for range" in a session's rule, which failed the session. Any
  // operand that is neither null nor an int (32 bits) still throws.
  RangeVisitor(ReteSession * rs, BetaRow const* br): rs(rs), br(br) {}
  template<class T, class U> RDFTTYPE operator()(T lhs, U rhs) const
  {
    if constexpr(any_null_v<T, U>) return rdf::Null();   // null in, null out
    else if(br==nullptr) return rdf::Null();
    else RETE_EXCEPTION("Invalid arguments for range: ("<<lhs<<", "<<rhs<<")");
  }
  RDFTTYPE operator()(rdf::LInt32 lhs, rdf::LInt32        rhs)const{return this->range(lhs.data, rhs.data);}
  
  RDFTTYPE range(int start_value, int count)const
  {
    // min of validation
    if(not rs) return rdf::Null();
    auto * rdf_session = rs->rdf_session();
    auto * rmgr = rdf_session->rmgr();

    // The subject resource for the triples to return
    rdf::r_index subject = rmgr->create_bnode();
    for(int i=0; i<count; i++) {
      rdf_session->insert_inferred(subject, rmgr->jets()->jets__range_value, start_value+i);
    }

    return *subject;
  }

  ReteSession * rs;
  BetaRow const* br;
};

} // namespace jets::rete
#endif // JETS_RETE_EXPR_OP_OTHERS_H
