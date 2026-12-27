package errorcode

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
)

// Totals are the errors one compute-pipes worker met, by error code, the errors
// past max_error_count included: the document of
// pipeline_execution_details.error_code_counts. The worker counts them with the
// catalogue it read when it started, on the message and operator type the
// process_errors row has or would have had, so a code here is the code a reader
// of process_errors gives the row, provided both read the same catalogue:
// Catalogue says which one it was.
//
// It holds codes and counts only, never a message.
type Totals struct {
	// Catalogue is Catalogue.Fingerprint of the catalogue the codes were given
	// under. Empty when the worker met no error.
	Catalogue string `json:"catalogue,omitempty"`
	// Errors is the number of errors the worker met, the sum of Codes unless
	// Partial.
	Errors int64 `json:"errors"`
	// Partial says that Codes does not hold every error of every code: the worker
	// met more distinct codes than it keeps, or it runs a site operator, which may
	// stop reporting at a limit of its own.
	Partial bool             `json:"partial,omitempty"`
	Codes   map[string]int64 `json:"codes,omitempty"`
}

// matchRules is the version of the rules Match applies. Raise it when a change to
// Match, StripPrefix or InferOperator gives a message another code, so that a
// reader does not take the counts of a worker that ran the earlier rules.
const matchRules = "1"

// Fingerprint identifies what the catalogue gives codes with: the operator type,
// match prefix and code of every entry that matches messages, and the rules
// Match applies. Two catalogues with the same fingerprint give a message the same
// code; a threshold, a kind or a description does not change it.
func (c *Catalogue) Fingerprint() string {
	keys := make([]string, 0, len(c.fixed)+len(c.rows))
	for kind, entries := range map[string][]Entry{"fixed": c.fixed, "row": c.rows} {
		for i := range entries {
			e := &entries[i]
			keys = append(keys, kind+" "+strconv.Quote(e.OperatorType)+" "+
				strconv.Quote(e.MatchPrefix)+" "+strconv.Quote(e.Code))
		}
	}
	sort.Strings(keys)
	h := sha256.New()
	h.Write([]byte(matchRules))
	for _, k := range keys {
		h.Write([]byte("\n" + k))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// WorkerTotals is what a run's pipeline_execution_details row says of its errors.
type WorkerTotals struct {
	// Completed says that the worker's status is completed.
	Completed bool
	// ErrorsCount is errors_count, nil when null.
	ErrorsCount *int64
	// CodeCounts is error_code_counts, nil when null.
	CodeCounts []byte
}

// SumTotals adds the totals of a run's workers, by code. **ok is false unless
// every worker has a complete one**, since a process_errors row cannot be joined
// to its worker and any of them may have written it: a worker that did not
// complete, that wrote no totals (it ran before they were counted, or on a node
// that does not count them), whose totals are partial or do not add up, or whose
// codes were given under another catalogue than fingerprint's, leaves the run
// with no total. So does a run with no worker.
func SumTotals(fingerprint string, workers []WorkerTotals) (totals map[string]int64, ok bool) {
	if len(workers) == 0 {
		return nil, false
	}
	totals = map[string]int64{}
	for _, w := range workers {
		if !w.Completed || w.CodeCounts == nil {
			return nil, false
		}
		var t *Totals
		if err := json.Unmarshal(w.CodeCounts, &t); err != nil || t == nil {
			return nil, false
		}
		if t.Partial || t.Errors < 0 || (w.ErrorsCount == nil && t.Errors != 0) ||
			(w.ErrorsCount != nil && *w.ErrorsCount != t.Errors) ||
			(t.Errors > 0 && t.Catalogue != fingerprint) {
			return nil, false
		}
		var sum int64
		for code, n := range t.Codes {
			if n <= 0 {
				return nil, false
			}
			sum += n
			totals[code] += n
		}
		if sum != t.Errors {
			return nil, false
		}
	}
	return totals, true
}
