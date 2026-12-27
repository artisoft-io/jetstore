package shadow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// RunSessions triages several sessions, each as Run does, and hands each one's
// result to done, once, when the session is finished. It stops at the first
// error.
//
// # Runs are placed in the order they started
//
// A run finding is placed by the verdicts stored when it is placed: a run not
// classified yet says nothing, so it is neither the first run of a condition
// nor the run that ends one. Runs triaged together for the first time, latest
// first, would therefore put a condition's incident on its last run, join a
// failure to a condition that a clean run between them has ended, leaving the
// failure with no incident, and raise one incident per run after a person's
// verdict. So the findings at the run loci are placed first, over the sessions
// that are live runs, by start time and then session id, the order of a run
// condition's positions (the runcondition package). **What is written on a run
// then depends on the runs, not on how many of them one call triages.** The
// order moves nothing already written: a condition that holds an incident
// keeps it, whichever of its runs it is on.
//
// # Deliveries are placed in the order given
//
// A feed condition is read from the feed's anomalies, all of them stored
// before triage starts, so no order loses a member of it. The findings at the
// delivery loci are placed after the run loci's, in the order of sessions, so
// that ordering the runs changes no feed incident. A session that is both a run
// and a delivery is classified once and is finished in this second step.
func (w *Writer) RunSessions(ctx context.Context, db DB, sessions []string, done func(*SessionResult)) error {
	runs, err := inStartOrder(ctx, db, sessions)
	if err != nil {
		return err
	}
	finished := make(map[string]bool, len(runs))
	deliveries := map[string]*openSession{}
	for _, id := range runs {
		s, err := w.open(ctx, db, id)
		if err != nil {
			return err
		}
		if err := w.placeRunFindings(ctx, db, s); err != nil {
			return err
		}
		if s.deliveryFindings() {
			deliveries[id] = s
			continue
		}
		finished[id] = true
		done(s.out)
	}
	for _, id := range sessions {
		if finished[id] {
			continue
		}
		s := deliveries[id]
		if s == nil {
			res, err := w.Run(ctx, db, id)
			if err != nil {
				return err
			}
			finished[id] = true
			done(res)
			continue
		}
		if err := w.placeDeliveryFindings(ctx, db, s); err != nil {
			return err
		}
		finished[id] = true
		done(s.out)
	}
	return nil
}

// inStartOrder returns the sessions that are live runs, by start time and then
// session id. A session on several headers is one run, at its first.
func inStartOrder(ctx context.Context, db DB, sessions []string) ([]string, error) {
	rows, err := db.Query(ctx, `SELECT session_id, min(start_time) FROM jetsapi.pipeline_execution_status
		WHERE session_id = ANY($1::text[]) GROUP BY session_id`, sessions)
	if err != nil {
		return nil, fmt.Errorf("while reading when %d sessions started: %w", len(sessions), err)
	}
	defer rows.Close()
	started := map[string]time.Time{}
	var out []string
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("while scanning when a session started: %w", err)
		}
		started[id] = at
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("while reading when %d sessions started: %w", len(sessions), err)
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := started[a].Compare(started[b]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return out, nil
}
