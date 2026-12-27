package feedsummary

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Two categories of the count that hold a claim against the one fact it is
// about: a measurement said to be within the limit it departs from, and a
// confidence given to a reading that has another. Each reads only a wording in
// which what the claim is about is certain, and leaves the rest.

const (
	limitNoun = `(?:bounds?|limits?|threshold|maximum|minimum|max|min|allowed|declared|expected|permitted)`
	confNum   = `([0-9]+(?:\.[0-9]+)?)\s*(%|percent\b)?`
)

var (
	// withinClaim is a value, a word that says it is on the right side of
	// another, and that other value, called a limit before or after it.
	withinClaim = regexp.MustCompile(valuePat +
		`(?:\s+behind\s+(?:the\s+)?(?:delivery's\s+)?arrival)?[,)]?\s+(?:which\s+)?(?:(?:is|was|are|were|falls|fell|stays|stayed|remains|remained|lies)\s+)?` +
		`(within|below|under|above|over)\s+(?:(?:the|its|a|an)\s+)?((?:` + limitNoun + `\s+){0,2})(?:of\s+)?` + valuePat +
		`(?:-(?:day|month)s?)?(\s+` + limitNoun + `\b)?`)
	// unsaid marks a clause that may deny or suppose what it words.
	unsaid = regexp.MustCompile(`\b(?:not|no|never|neither|nor|none|cannot|without|false|untrue|if|unless|instead|rather|whether|should|must|would)\b|n't\b`)

	causeName = `\b(` + strings.Join(causes, "|") + `)\b`
	causePat  = regexp.MustCompile(causeName)
	// confidenceValue is a confidence with its value after it, or before it.
	confidenceValue = regexp.MustCompile(`\bconfidence\b(?:\s+(?:level|score|value))?\s*(?:of|is|was|at|:|=)?\s*` + confNum +
		`|\b` + confNum + `\s*confidence\b`)
	// bareConfidence is a value alone just inside the parenthesis after a cause.
	bareConfidence = regexp.MustCompile(causeName + `["'*]*\s*\(\s*` + confNum + `\s*[,)]`)
	// beforeConfidence is what may stand between a cause and its confidence.
	beforeConfidence = regexp.MustCompile(causeName + `[\s,:*"'()\[\]–—-]*(?:(?:with|at|has|had|having|a|an|its|the|is|was|of|reading|given|carries|carrying)\s+)*$`)
	// afterConfidence is what gives a confidence to the cause after it.
	afterConfidence = regexp.MustCompile(`^[)\]"'*]*\s*(?:reading\s+)?(?:(?:is|was)\s+)?(?:for|to|in|supporting|(?:attributed|assigned|given)\s+to)\s+(?:the\s+)?(?:(?:cause|reading)\s+)?["'*]*` + causeName)
	// anotherValue is a list or a range of confidences going on.
	anotherValue = regexp.MustCompile(`^\s*(?:,|/|&|-|–|to\b|and\b|or\b)\s*(?:and\s+|or\s+)?(?:[0-9]*\.[0-9]+|[0-9]+\s*%)`)
)

// clausesOf calls do with each clause of a text, in lower case.
func clausesOf(text string, do func(string)) {
	for from := 0; from < len(text); {
		to, next := len(text), len(text)
		if m := clauseEnd.FindStringIndex(text[from:]); m != nil {
			to, next = from+m[0], from+m[1]
		}
		do(asciiLower(text[from:to]))
		from = next
	}
}

// numberIn reads the value a match of valuePat holds from group g.
func numberIn(s string, m []int, g int) (written, bool) {
	sub := func(i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return s[m[2*i]:m[2*i+1]]
	}
	w := written{unit: sub(g+1) + sub(g+2)}
	tok := strings.ReplaceAll(sub(g), ",", "")
	if n, ok := parseCount(tok); ok {
		w.x = float64(n)
		return w, true
	}
	x, err := strconv.ParseFloat(tok, 64)
	if i := strings.IndexByte(tok, '.'); i >= 0 {
		w.decimals = len(tok) - i - 1
	}
	w.x = x
	return w, err == nil
}

// departed is the limit a finding's measurement is on the wrong side of, and
// whether it is a lower one; nil when the finding has none.
func (f *Finding) departed() (limit *float64, lower bool) {
	if f.Observed == nil || f.Bound == nil {
		return nil, false
	}
	switch {
	case f.BoundIsMin && *f.Observed < *f.Bound:
		return f.Bound, true
	case f.BoundIsMin:
		if f.Upper != nil && *f.Observed > *f.Upper {
			return f.Upper, false
		}
		return nil, false
	}
	return f.Bound, false
}

// limitFindings returns the claims that a measurement is within the limit its
// finding departs from. Both values must be the finding's own.
func limitFindings(text string, in *Input) (found []string) {
	clausesOf(text, func(s string) {
		for _, m := range withinClaim.FindAllStringSubmatchIndex(s, -1) {
			if m[10] == m[11] && m[18] < 0 || unsaid.MatchString(s[:m[1]]) {
				continue
			}
			x, ok1 := numberIn(s, m, 1)
			limit, ok2 := numberIn(s, m, 6)
			if !ok1 || !ok2 || x.x == limit.x {
				continue
			}
			side := s[m[8]:m[9]]
			for i := range in.Findings {
				f := &in.Findings[i]
				l, lower := f.departed()
				if l == nil || !x.is(*f.Observed, f.ObservedUnit) || !limit.is(*l, f.BoundUnit) {
					continue
				}
				if side == "within" || lower == (side == "above" || side == "over") {
					found = append(found, strings.Join(strings.Fields(s[m[0]:m[1]]), " "))
					break
				}
			}
		}
	})
	return found
}

// confidenceFindings returns the confidences given to a reading that has
// another, each being the confidence of a different reading of the incident.
func confidenceFindings(text string, in *Input) (found []string) {
	has := func(cause string, w written) bool {
		return slices.ContainsFunc(in.Readings, func(r Reading) bool {
			return (cause == "" || r.Cause == cause) && w.is(r.Confidence, UnitShare)
		})
	}
	ranked := func(cause string) bool {
		return slices.ContainsFunc(in.Readings, func(r Reading) bool { return r.Cause == cause })
	}
	clausesOf(text, func(s string) {
		type at struct {
			start, end int
			w          written
		}
		var values []at
		read := func(m []int, start, g int) {
			num, unit := s[m[2*g]:m[2*g+1]], ""
			if m[2*g+2] >= 0 {
				unit = "%"
			}
			w := written{unit: unit}
			if i := strings.IndexByte(num, '.'); i >= 0 {
				w.decimals = len(num) - i - 1
			}
			x, err := strconv.ParseFloat(num, 64)
			// A whole number with no percent sign is a rank or a count.
			if err != nil || w.decimals == 0 && unit == "" {
				return
			}
			w.x = x
			end := m[2*g+1]
			if unit != "" {
				end = m[2*g+3]
			}
			values = append(values, at{start, max(end, m[1]), w})
		}
		for _, m := range confidenceValue.FindAllStringSubmatchIndex(s, -1) {
			g := 1
			if m[2] < 0 {
				g = 3
			}
			read(m, m[0], g)
		}
		for _, m := range bareConfidence.FindAllStringSubmatchIndex(s, -1) {
			m[1]-- // the closing mark is what follows the value
			read(m, m[4], 2)
		}
		slices.SortFunc(values, func(a, b at) int { return a.start - b.start })
		from := 0
		for i, v := range values {
			before, after := s[from:v.start], s[v.end:]
			from = v.end
			if i+1 < len(values) {
				after = s[v.end:max(v.end, values[i+1].start)]
			}
			if anotherValue.MatchString(s[v.end:]) || !has("", v.w) {
				continue
			}
			// The causes it could be the confidence of: those named since the
			// last confidence, when one leads to it, and the one it is given to
			// after it. A cause after it that nothing ties to it makes one
			// before it uncertain, unless the two are in a parenthesis.
			var of []string
			said := ""
			if m := beforeConfidence.FindStringSubmatchIndex(before); m != nil {
				said = before[m[2]:m[3]]
				for _, c := range causePat.FindAllString(before, -1) {
					of = append(of, c)
				}
				gap := before[m[3]:]
				inside := strings.LastIndexByte(gap, '(') > strings.LastIndexByte(gap, ')')
				if n := causePat.FindStringIndex(after); n != nil && (!inside || strings.Trim(after[:n[0]], `)]:*"' `) == "") {
					of = append(of, after[n[0]:n[1]])
				}
			} else if m := afterConfidence.FindStringSubmatch(after); m != nil {
				said = m[1]
				of = append(of, said)
			}
			if said == "" || !ranked(said) || slices.ContainsFunc(of, func(c string) bool { return has(c, v.w) }) {
				continue
			}
			found = append(found, said+": "+strings.Join(strings.Fields(s[v.start:v.end]), " "))
		}
	})
	return found
}
