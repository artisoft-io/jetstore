package segmented

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// normaliser is a compiled Normalise.
type normaliser struct {
	date    []dateToken
	decimal bool
	implied int
	negate  bool
}

type dateToken struct {
	kind    byte // 'Y' four-digit year, 'y' two-digit year, 'M', 'D', or 0 for a literal
	literal byte
}

func newNormaliser(n *Normalise) (*normaliser, error) {
	out := &normaliser{decimal: n.Decimal || n.ImpliedDecimals > 0, implied: n.ImpliedDecimals, negate: n.Negate}
	if n.Date != "" {
		if out.decimal || out.negate {
			return nil, fmt.Errorf("a column is normalised as a date or as a number, not both")
		}
		tokens, err := compileDatePattern(n.Date)
		if err != nil {
			return nil, err
		}
		out.date = tokens
	}
	return out, nil
}

// compileDatePattern reads YYYY or CCYY, YY, MM and DD, and literal
// characters, each once.
func compileDatePattern(p string) ([]dateToken, error) {
	var tokens []dateToken
	seen := map[byte]bool{}
	for i := 0; i < len(p); {
		var t dateToken
		switch rest := p[i:]; {
		case strings.HasPrefix(rest, "YYYY"), strings.HasPrefix(rest, "CCYY"):
			t, i = dateToken{kind: 'Y'}, i+4
		case strings.HasPrefix(rest, "YY"):
			t, i = dateToken{kind: 'y'}, i+2
		case strings.HasPrefix(rest, "MM"):
			t, i = dateToken{kind: 'M'}, i+2
		case strings.HasPrefix(rest, "DD"):
			t, i = dateToken{kind: 'D'}, i+2
		default:
			if isAlnum(p[i]) {
				return nil, fmt.Errorf("date pattern %q: %q is neither YYYY, CCYY, YY, MM, DD nor a separator", p, p[i])
			}
			t, i = dateToken{literal: p[i]}, i+1
		}
		if t.kind != 0 {
			k := t.kind
			if k == 'y' {
				k = 'Y'
			}
			if seen[k] {
				return nil, fmt.Errorf("date pattern %q gives the %c part twice", p, k)
			}
			seen[k] = true
		}
		tokens = append(tokens, t)
	}
	if !seen['Y'] || !seen['M'] || !seen['D'] {
		return nil, fmt.Errorf("date pattern %q needs a year (YYYY, CCYY or YY), MM and DD", p)
	}
	return tokens, nil
}

// apply returns the normalised value, or "" and the kind of fault.
func (n *normaliser) apply(v string) (string, string) {
	v = strings.TrimSpace(v)
	if n.date != nil {
		d, ok := n.parseDate(v)
		if !ok {
			return "", "not_date"
		}
		return d, ""
	}
	if !n.decimal && !n.negate {
		return v, ""
	}
	if n.implied > 0 {
		if !integerPattern.MatchString(v) {
			return "", "not_integer"
		}
		neg := strings.HasPrefix(v, "-")
		digits := strings.TrimPrefix(v, "-")
		if len(digits) <= n.implied {
			digits = strings.Repeat("0", n.implied-len(digits)+1) + digits
		}
		v = digits[:len(digits)-n.implied] + "." + digits[len(digits)-n.implied:]
		if neg {
			v = "-" + v
		}
	}
	v = strings.TrimPrefix(v, "+")
	if !decimalPattern.MatchString(v) {
		return "", "not_decimal"
	}
	neg := strings.HasPrefix(v, "-")
	v = strings.TrimPrefix(v, "-")
	if n.decimal {
		intPart, frac, hasPoint := strings.Cut(v, ".")
		intPart = strings.TrimLeft(intPart, "0")
		if intPart == "" {
			intPart = "0"
		}
		v = intPart
		if hasPoint && frac != "" {
			v += "." + frac
		}
	}
	if n.negate {
		neg = !neg
	}
	if neg && strings.Trim(v, "0.") != "" {
		v = "-" + v
	}
	return v, ""
}

func (n *normaliser) parseDate(v string) (string, bool) {
	var year, month, day int
	i := 0
	digits := func(k int) (int, bool) {
		if i+k > len(v) || !digitsPattern.MatchString(v[i:i+k]) {
			return 0, false
		}
		x, _ := strconv.Atoi(v[i : i+k])
		i += k
		return x, true
	}
	for _, t := range n.date {
		var ok bool
		switch t.kind {
		case 'Y':
			year, ok = digits(4)
		case 'y':
			year, ok = digits(2)
			if ok {
				if year < 50 {
					year += 2000
				} else {
					year += 1900
				}
			}
		case 'M':
			month, ok = digits(2)
		case 'D':
			day, ok = digits(2)
		default:
			ok = i < len(v) && v[i] == t.literal
			i++
		}
		if !ok {
			return "", false
		}
	}
	if i != len(v) {
		return "", false
	}
	d := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if d.Year() != year || int(d.Month()) != month || d.Day() != day {
		return "", false
	}
	return d.Format("2006-01-02"), true
}
