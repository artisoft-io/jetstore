
#include <cctype>
#include <string>
#include <glog/logging.h>

#include "../rdf/rdf_err.h"
#include "../rdf/rdf_date_time.h"


namespace jets::rdf {

int month_2_int(std::string const& month_str) {
  if (month_str.size() == 3) {
    // std::string str = boost::to_upper_copy<std::string>(month_str);
    if (month_str == "JAN") return boost::gregorian::Jan;
    if (month_str == "FEB") return boost::gregorian::Feb;
    if (month_str == "MAR") return boost::gregorian::Mar;
    if (month_str == "APR") return boost::gregorian::Apr;
    if (month_str == "MAY") return boost::gregorian::May;
    if (month_str == "JUN") return boost::gregorian::Jun;
    if (month_str == "JUL") return boost::gregorian::Jul;
    if (month_str == "AUG") return boost::gregorian::Aug;
    if (month_str == "SEP") return boost::gregorian::Sep;
    if (month_str == "OCT") return boost::gregorian::Oct;
    if (month_str == "NOV") return boost::gregorian::Nov;
    if (month_str == "DEC") return boost::gregorian::Dec;
    return boost::gregorian::NotAMonth;
  } else {
    return boost::lexical_cast<int>(month_str);
  }
}

std::regex const internal::date_regex(
    R"X((\d{1,4})-?\/?(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|\d{1,2})-?\/?(\d{1,4}))X");

// An all-digit value is a date only as YYYYMMDD, eight digits; any other length
// (an identifier, a compact datetime such as 20250307103000) is refused rather
// than read in part, which date_regex would do from its greedy day token. The
// scan stops at the first character that is not a digit, so a date written with
// separators pays a few comparisons, and an eight-digit date skips the regex.
// Same rule as digitsDate in jets/jetrules/rdf/datetime_parser.go.
static bool is_all_digits(std::string const& text) {
  if (text.empty()) return false;
  for (char c : text) {
    if (c < '0' or c > '9') return false;
  }
  return true;
}

static int digits_value(std::string const& text, int from, int to) {
  int v = 0;
  for (int i = from; i < to; i++) v = v * 10 + (text[i] - '0');
  return v;
}

// The date of three tokens, or not-a-date. A first token of four digits is the year
// (YYYY-MM-DD, YYYY-MON-DD); otherwise the year is last, and the first token is the
// day when the second is a month name (DD-MON-YYYY, DDMONYYYY) and the month when it is
// not (MM-DD-YYYY). Until 2026-11-28 the first was always read as the month, so
// 07-MAR-2025 was never a date. Same rule as getDateComponents in
// jets/jetrules/rdf/datetime_parser.go.
static bool is_month_name(std::string const& tok) {
  return tok.size() == 3 and std::isalpha(static_cast<unsigned char>(tok[0]));
}

// A date the engine holds: year 1400 to 9999 (boost::gregorian's range), month 1 to 12,
// and a day the month has, leap years included. The Go engine applies the same rule
// (validateYMD in jets/jetrules/rdf/datetime_parser.go), so a two-digit year (03/07/25)
// and an impossible day (2025-02-30, 02/29/2025) are not a date in either.
static bool valid_ymd(std::string const& text, int y, int m, int d) {
  if(y < 1400 or y > 9999) {
    LOG(ERROR) <<"parse_date: Argument date has not a valid year: " << text << ", year parsed: "<<y;
    return false;
  }
  if(m < 1 or m > 12) {
    LOG(ERROR) <<"parse_date: Argument date has not a valid month: " << text << ", month parsed: "<<m;
    return false;
  }
  if(d < 1 or d > boost::gregorian::gregorian_calendar::end_of_month_day(y, m)) {
    LOG(ERROR) <<"parse_date: Argument date has not a valid day: " << text << ", day parsed: "<<d;
    return false;
  }
  return true;
}

static date date_from_tokens(std::string const& text, std::string const& tok1,
                             std::string const& tok2, std::string const& tok3) {
  int y, m, d;
  if (tok1.size() == 4) {
    // year, month, day
    y = boost::lexical_cast<int>(tok1);
    m = month_2_int(tok2);
    d = boost::lexical_cast<int>(tok3);
  } else if (is_month_name(tok2)) {
    // day, month name, year
    y = boost::lexical_cast<int>(tok3);
    m = month_2_int(tok2);
    d = boost::lexical_cast<int>(tok1);
  } else {
    // month, day, year
    y = boost::lexical_cast<int>(tok3);
    m = month_2_int(tok1);
    d = boost::lexical_cast<int>(tok2);
  }
  if(not valid_ymd(text, y, m, d)) return date();
  return date(y, m, d);
}

date parse_date_internal(std::string&& text) {
  try {
    if (is_all_digits(text)) {
      if (text.size() != 8) {
        LOG(ERROR) <<"parse_date: an all-digit date must have 8 digits (YYYYMMDD): " << text;
        return date();
      }
      int y = digits_value(text, 0, 4);
      int m = digits_value(text, 4, 6);
      int d = digits_value(text, 6, 8);
      if(not valid_ymd(text, y, m, d)) return date();
      return date(y, m, d);
    }
    std::smatch what;
    if (not std::regex_search(text, what, internal::date_regex) or what.size() < 4) {
      LOG(ERROR) <<"parse_date: Argument is not a date: " << text;
      return date();
    }
    return date_from_tokens(text, what[1], what[2], what[3]);
  } catch(...) {
    LOG(ERROR) <<"parse_date: catch... Argument is not a date: " << text;
    return date();
  }
}

date parse_date(std::string const& text0) {
  std::string str = boost::to_upper_copy<std::string>(text0);
  boost::to_upper<std::string>(str);
  return parse_date_internal(std::forward<std::string>(str));
}

date parse_date(std::string&& str) {
  boost::to_upper<std::string>(str);
  return parse_date_internal(std::forward<std::string>(str));
}

// A time follows the date after a T (20170101T000000, 2017-01-01T12:34) or a space
// (2017-01-01 12:34:00), and is optional. Until 2026-11-28 the separator was [T-]?\s?,
// optional, so digits after the date were read as a time: 20250301-20250331 (a range)
// was 20:25:03 and D20020324-01 was 01:00. The capture groups are unchanged. Same
// expression as datetimeRe in jets/jetrules/rdf/datetime_parser.go.
std::regex const internal::date_time_regex(
    R"X((\d{1,4})-?\/?(JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|\d{1,2})-?\/?(\d{1,4})(?:(?:T\s?|\s)(\d{1,2})[:.]?(\d{1,2})?[:.]?(\d{1,2})?[.,]?(\d+)?\s?([+-])?(\d{1,2})?[:.]?(\d{1,2})?)?)X");

// A time of day as it is written, before a time zone offset moves it: hour 0 to 23,
// minute and second 0 to 59. There is no leap second (:60): neither engine's time type
// holds one. The Go engine applies the same rule (validateHMS in
// jets/jetrules/rdf/datetime_parser.go). Until 2026-11-28 time_duration normalised what
// it was given, so 25:00 was 01:00 the next day and 10:75 was 11:15, as time.Date did
// in the Go engine.
static bool valid_hms(std::string const& text, int h, int m, int s) {
  if(h > 23 or m > 59 or s > 59) {
    LOG(ERROR) <<"parse_datetime: Argument datetime has not a valid time of day: " << text;
    return false;
  }
  return true;
}

datetime parse_time_internal(std::string&& text) {
  try {
    std::smatch what;
    if (std::regex_search(text, what, internal::date_time_regex)) {
      int ntok = what.size();
      if (ntok < 4) {
        LOG(ERROR) <<"parse_date: Argument is not a datetime: " << text;
        return datetime();
      }

      // get the date portion
      std::string tok1 = what[1];
      std::string tok2 = what[2];
      std::string tok3 = what[3];

      date ddate = date_from_tokens(text, tok1, tok2, tok3);
      if (ddate.is_not_a_date()) return datetime();

      // get the duration portion
      time_duration offset;
      std::string hour_str;
      if (ntok > 4) hour_str = what[4];

      if (hour_str.empty()) {
        offset = time_duration(0, 0, 0, 0);
      } else {
        int hours = boost::lexical_cast<int>(hour_str), mins = 0, secs = 0,
            frac = 0;
        if (ntok > 5) {
          std::string min_str = what[5];
          if (not min_str.empty()) mins = boost::lexical_cast<int>(min_str);
        }
        if (ntok > 6) {
          std::string sec_str = what[6];
          if (not sec_str.empty()) {
            secs = boost::lexical_cast<int>(sec_str);
            if (ntok > 7) {
              std::string frac_str = what[7];
              if (not frac_str.empty()) {
                int digits = static_cast<int>(frac_str.size());
                int precision = time_duration::num_fractional_digits();
                if (digits >= precision) {
                  // drop excess digits
                  frac = boost::lexical_cast<int>(frac_str.substr(0, precision));
                } else {
                  frac = boost::lexical_cast<int>(frac_str);
                }
                if (digits < precision) {
                  // trailing zeros get dropped from the string,
                  // "1:01:01.1" would yield .000001 instead of .100000
                  // the power() compensates for the missing decimal
                  // places
                  frac *= std::pow(10, precision - digits);
                }
              }
            }
          }

          if (not valid_hms(text, hours, mins, secs)) return datetime();

          // timezone
          if (ntok > 9) {
            int hrs = 0, mns = 0;
            std::string sign_str = what[8];
            std::string hr_str = what[9];
            if (not hr_str.empty()) hrs = boost::lexical_cast<int>(hr_str);
            if (ntok > 10) {
              std::string mn_str = what[10];
              if (not mn_str.empty()) mns = boost::lexical_cast<int>(mn_str);
            }
            if (hrs > 23 or mns > 59) {
              LOG(ERROR) <<"parse_datetime: Argument datetime has not a valid time zone offset: " << text;
              return datetime();
            }
            if (sign_str[0] == '-') {
              hours += hrs;
              mins += mns;
            } else {
              hours -= hrs;
              mins -= mns;
            }
          }
        }

        offset = time_duration(hours, mins, secs, frac);

        // std::cout<<" -- time_duration(hours=<<"<<hours<<",
        // mins="<<mins<<", secs="<<secs<<", frac="<<frac<<")"<<std::endl;
        // std::ostringstream buf;
        // buf << what[4]<<":"<<what[5]<<":"<<what[6]<<"."<<what[7];
        // offset =
        // boost::date_time::parse_delimited_time_duration<time_duration>(buf.str());
      }
      auto result = datetime(ddate, offset);
      //		   std::cout<<"  -- result:
      //'"<<to_string(result)<<"'"<<std::endl;
      return result;
    } else {
      LOG(ERROR) <<"parse_datetime: Argument is not a datetime: " << text;
    }
  } catch(...) {
    LOG(ERROR) <<"parse_datetime: Argument is not a datetime: " << text;
  }
  return datetime();
}

datetime parse_datetime(std::string const& text0) {
  std::string str = boost::to_upper_copy<std::string>(text0);
  return parse_time_internal(std::forward<std::string>(str));
}

datetime parse_datetime(std::string&& str) {
  boost::to_upper<std::string>(str);
  return parse_time_internal(std::forward<std::string>(str));
}

}  // namespace jets::rdf
