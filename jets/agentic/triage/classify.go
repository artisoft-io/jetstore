package triage

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/errorcode"
)

// The nine predicates over the execution record, the two over a feed's
// deliveries, the one over a job's row, the one over a run's main input, and
// the one over what JetStore reported for the run. Each is a method on
// Classifier returning exactly one Finding, and Classify calls all fourteen in
// Loci's order.
//
// # What each can and cannot distinguish is in the code rather than beside it
//
// Every NotEvaluable verdict below names the thing that could not be read, and
// every Present verdict's basis names what the record cannot say about it. That
// is deliberate duplication of the plan's section 9.4 *cannot see* column: the
// column is the argument and these strings are what an operator actually reads,
// and a cannot-see that lives only in a plan is one nobody sees at the moment
// it matters.

// Classifier is the triage step. It holds one detector and one number, and the
// asymmetry is the finding rather than an untidiness: eight of the nine loci
// are structural predicates with no threshold at all, and the ninth is
// observe.VolumeCollapse.
type Classifier struct {
	// Volume is locus rows_lost_silently. It is the volume detector run rather than
	// reimplemented, so its two unsourced thresholds are one number to
	// source rather than two, and a change to the detector moves the locus with
	// it.
	Volume observe.VolumeCollapse

	// MinPriorRuns is how many prior runs of a step the baseline must hold
	// before its absence from this run is called a locus. It is
	// StepRegression's threshold applied to a different predicate and for the
	// same reason: a step seen once is not a step this run was expected to
	// have. Unsourced, like the two above.
	MinPriorRuns int64

	// Generation is the trailing number of the classifier_ref, so two
	// generations of the same classifier are told apart the way two detector
	// generations are.
	Generation int
}

// Default is the starting point, not a recommendation. Its three numbers are
// unsourced in exactly the sense the observe package's file comment states:
// nothing in this repository has measured what a normal step census or a normal
// output ratio looks like for a JetStore run.
func Default() Classifier {
	return Classifier{
		Volume:       observe.DefaultVolumeCollapse(),
		MinPriorRuns: 3,
		Generation:   1,
	}
}

// Ref is the classifier_ref written on every finding.
func (c Classifier) Ref() string { return fmt.Sprintf("triage@%d", c.Generation) }

// Classify returns one Finding per locus, in Loci's order, always fourteen of
// them. See the package comment for why it does not return only the hits.
func (c Classifier) Classify(ev *Evidence) *Report {
	r := &Report{SessionId: ev.SessionId}
	r.Findings = []Finding{
		c.runNotStarted(ev),
		c.stepNeverStarted(ev),
		c.workerNotTerminated(ev),
		c.workerFailed(ev),
		c.sinkFailedUnderCompletedWorker(ev),
		c.rowsLostSilently(ev),
		c.perRecordFailuresReported(ev),
		c.perRecordFailuresUnreportable(ev),
		c.writtenNotArrived(ev),
		c.deliveryOverdue(ev),
		c.deliveryDepartsProfile(ev),
		c.jobFailed(ev),
		c.mainInputEmpty(ev),
		c.runErrorReported(ev),
	}
	ev.judgeEmptyInput(r.Findings)
	ev.judgeDeletedRun(r.Findings)
	r.Job = ev.judgeJobRow(r.Findings)
	for i := range r.Findings {
		r.Findings[i].SessionId = ev.SessionId
		r.Findings[i].ClassifierRef = c.Ref()
		if r.Findings[i].Verdict != NotEvaluable {
			r.Evaluable++
		}
	}
	return r
}

// notEvaluable is the constructor for the verdict this package exists to keep
// separate from Absent.
func notEvaluable(locus, why string, confounders ...string) Finding {
	return Finding{Locus: locus, Verdict: NotEvaluable, Basis: why, Confounders: confounders}
}

// recordUnavailable is the answer to all nine when the execution record itself
// is not deployed. It is nine NotEvaluable verdicts rather than nine absent
// ones, which is the precondition lesson at the level of a classifier: a report about the
// world that cannot fail on a missing relation is the only kind worth asking.
func (c Classifier) recordUnavailable(locus string) Finding {
	return notEvaluable(locus,
		"jetsapi.pipeline_execution_status or jetsapi.pipeline_execution_details is not deployed on this "+
			"database, so no predicate over the execution record can be evaluated at all; "+
			"`update_db -migrateDb` is what installs them")
}

// --- Locus 1 -----------------------------------------------------------------

// runNotStarted is section 9.4 row 1: a terminal header with no worker row.
//
// Its stated *cannot see* is that a run which failed at sharding validation
// leaves no cpipes_execution_status row either, so the two most informative
// artefacts are absent at once. Implementing it found a second, which section
// 9.4 does not carry: **the worker record is purged on a clock the header is
// not**, so in a header-outlives-detail deployment an old run whose
// worker rows have been purged is indistinguishable from a run that never
// started. The verdict is NotEvaluable in that case rather than Present, and
// observe.Extent.OldestWorker is what decides it.
func (c Classifier) runNotStarted(ev *Evidence) Finding {
	const locus = LocusRunNotStarted
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if ev.Header == nil {
		return notEvaluable(locus,
			fmt.Sprintf("no pipeline_execution_status row for session %q. The header is this locus's only "+
				"evidence, and its absence is two things the record does not separate: a run that was "+
				"never submitted, and a run whose header is gone: archived when its session was deleted and "+
				"aged out of the archive, or deleted at six months by the purge before the session purge", ev.SessionId))
	}
	rows := ev.workerRows()
	if !ev.Header.Terminal() {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"the run header of session %q is in status %q, which is not terminal, so the run has not yet "+
				"failed to start; it has %d worker rows",
			ev.SessionId, ev.Header.Status, len(rows))}
	}
	if len(rows) > 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"the run header of session %q is terminal at %q and the run has %d worker rows, so it started",
			ev.SessionId, ev.Header.Status, len(rows))}
	}
	// Terminal header, no worker rows. Before calling it, rule out the purge.
	if oldest := ev.Extent.OldestWorker; !oldest.IsZero() && ev.Header.StartTime.Before(oldest) {
		return notEvaluable(locus, fmt.Sprintf(
			"the run header of session %q is terminal at %q with no worker row, but the run started at %s "+
				"and the oldest worker row anywhere on this database is %s. The worker record is purged "+
				"against RETENTION_DAYS on a clock independent of the header's, so a run older than "+
				"the worker record cannot be told from a run that never started. The deployment's regime "+
				"is %q",
			ev.SessionId, ev.Header.Status, ev.Header.StartTime.Format(timeFmt),
			oldest.Format(timeFmt), ev.Extent.Regime()),
			observe.ConfounderHistoryTruncated)
	}
	basis := fmt.Sprintf(
		"the run header of session %q is terminal at %q and there is no pipeline_execution_details row for "+
			"it at all, so no worker ever started. failure_details is the only evidence of why, "+
			"and it is one of four undeclared shapes: the state machine's six live catches all route to "+
			"one error-status task and the machine-readable Error field is discarded before the "+
			"database",
		ev.SessionId, ev.Header.Status)
	var conf []string
	if ev.Survey != nil && !ev.Survey.Read {
		basis += ". " + ev.Survey.Note + ", which is the second artefact this locus loses at once"
	} else if ev.Extent != nil && !ev.Extent.CpipesStatus {
		basis += ". jetsapi.cpipes_execution_status is not deployed, so the run's configuration could not " +
			"be consulted either"
	}
	if ev.Header.FailureDetails != "" {
		basis += fmt.Sprintf(". failure_details holds %d characters of text", len(ev.Header.FailureDetails))
	} else {
		basis += ". failure_details is empty, which the ErrorUpdate maps write literally when nothing " +
			"was caught"
	}
	return Finding{Locus: locus, Verdict: Present, Basis: basis, Confounders: conf,
		Subjects: []string{"header " + strconv.FormatInt(ev.Header.Key, 10)}}
}

// --- Locus 2 -----------------------------------------------------------------

// stepNeverStarted is section 9.4 row 2: a step other runs of this source have
// is absent from this one.
//
// Row 2's *cannot see* is that this is indistinguishable from three other
// things — a conditional step skipped by its `when`, a step not in this version
// of the config, and a step whose label collides with another's. The run's
// header carries workspace_version, stamped when the run is inserted, but it
// is a marker of the whole workspace rather than of the configuration this
// step is in, and the baseline does not compare it, so the second is not told
// apart here.
//
// **The baseline is the run's own source's.** A process whose runs read two
// vendors' files runs on two sources, and a step only one vendor's files reach
// is not one the other's runs were expected to have; Gather reads the baseline
// for the header's Source, and the match below asks for it. **And a step the
// source stopped running leaves it**: a step is expected only if it also ran on
// at least one of the source's last MinPriorRuns runs in the window, so a step
// that stops for good is reported on at most MinPriorRuns runs after it
// stopped, and a person's verdict on the first says whether that was intended.
//
// **The confounder vocabulary has no member for that**. Its fourteen
// members were derived for detection, step_label_ambiguous covers the third of
// the three and nothing covers the second, so the basis carries in prose what
// would otherwise be a qualifier. A member is proposed rather than added: the
// vocabulary is a generated CHECK on two tables and widening it on this task's
// authority is the unreviewed extraction the gate exists to prevent.
func (c Classifier) stepNeverStarted(ev *Evidence) Finding {
	const locus = LocusStepNeverStarted
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if ev.Prior == nil {
		return notEvaluable(locus,
			"no step history was gathered, so there is no set of steps this run could be missing one of. "+
				"Pass a non-zero baseline window to Gather")
	}
	if ev.Header == nil {
		return notEvaluable(locus, fmt.Sprintf(
			"session %q has no run header, so it has no main_object_type and cannot be matched to a step "+
				"baseline: the source identity is (client, process_name, main_object_type, cpipes_step_id) "+
				"and three of the four are on the worker row while the fourth is only on the header",
			ev.SessionId), observe.ConfounderHistoryTruncated)
	}

	present := map[string]bool{}
	for _, r := range ev.workerRows() {
		present[r.StepId] = true
	}
	var missing []observe.StepBaseline
	var considered int
	var retired []string
	for i := range ev.Prior.Baselines {
		b := &ev.Prior.Baselines[i]
		if b.Client != ev.Header.Client || b.ProcessName != ev.Header.ProcessName ||
			b.MainObjectType != ev.Header.MainObjectType || b.Source != ev.Header.Source {
			continue
		}
		if b.Runs < c.MinPriorRuns {
			continue
		}
		if ev.Prior.RecentRead && b.Recent == 0 {
			// It ran on enough runs of the window, and on none of the source's
			// latest: the source no longer runs it.
			label := b.StepId
			if label == "" {
				label = "(unlabelled)"
			}
			retired = append(retired, fmt.Sprintf("%s (%d prior runs, last seen %s)", label, b.Runs,
				b.LastSeen.Format(timeFmt)))
			continue
		}
		considered++
		if !present[b.StepId] {
			missing = append(missing, *b)
		}
	}
	of := fmt.Sprintf("%s/%s/%s, %s,", ev.Header.Client, ev.Header.ProcessName, ev.Header.MainObjectType,
		ev.Header.Source.Describe())
	retiredNote := ""
	if len(retired) > 0 {
		retiredNote = fmt.Sprintf(". %d %s with at least %d prior runs did not run on any of the source's last %d "+
			"runs, so the source no longer runs %s and %s not expected: %s", len(retired),
			plural(len(retired), "step", "steps"), c.MinPriorRuns, c.MinPriorRuns,
			plural(len(retired), "it", "them"), plural(len(retired), "it is", "they are"), strings.Join(retired, "; "))
	}
	if considered == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"the baseline holds no step of %s with at least %d prior runs that the source still runs, so there "+
				"is no step this run was expected to have. %d baselines were read over the window ending %s%s",
			of, c.MinPriorRuns, len(ev.Prior.Baselines), ev.Prior.Window.Until.Format(timeFmt), retiredNote),
			ev.baselineConfounders()...)
	}
	if len(missing) == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"all %d steps of %s with at least %d prior runs have a worker row in session %q%s",
			considered, of, c.MinPriorRuns, ev.SessionId, retiredNote),
			Confounders: ev.baselineConfounders()}
	}

	conf := ev.baselineConfounders()
	var names, subjects []string
	anyEmpty := false
	for i := range missing {
		label := missing[i].StepId
		if label == "" {
			label = "(unlabelled)"
			anyEmpty = true
		}
		names = append(names, fmt.Sprintf("%s (%d prior runs, last seen %s)",
			label, missing[i].Runs, missing[i].LastSeen.Format(timeFmt)))
		subjects = append(subjects, "step "+label)
	}
	// A step named in a finding drags step_label_ambiguous in unconditionally,
	// which is jetsapi.incident's incident_step_confounder_ck and its reason:
	// cpipes_step_id is a stage location rather than a step identity.
	if !slices.Contains(conf, observe.ConfounderStepLabelAmbiguous) {
		conf = append(conf, observe.ConfounderStepLabelAmbiguous)
	}
	basis := fmt.Sprintf(
		"%d of the %d steps of %s with at least %d prior runs, and on at least one of the source's last %d, "+
			"have no worker row in session %q: %s. "+
			"The record cannot tell that from three other things: a conditional step whose `when` "+
			"did not fire, a step that is not in the configuration this run used, and a step whose label "+
			"collides with another's. The second is not checked here: the run's header records the workspace "+
			"version it ran under, stamped when the run was inserted, but a version marks the whole "+
			"workspace rather than this step's configuration, the baseline does not compare it, and the "+
			"confounder vocabulary has no member for it",
		len(missing), considered, of, c.MinPriorRuns, c.MinPriorRuns, ev.SessionId, strings.Join(names, "; "))
	basis += retiredNote
	if anyEmpty {
		basis += ". One of the missing steps carries an empty cpipes_step_id, which rows written before " +
			"release 4.1.26 do for every step that read the stage by file_key, so that row of the baseline " +
			"may be two steps"
	}
	stepRef := missing[0].StepId
	if len(missing) > 1 {
		// Naming one of several would be arbitrary; the subjects carry them all.
		stepRef = ""
	}
	f := Finding{Locus: locus, Verdict: Present, Basis: basis, Confounders: conf, Subjects: subjects}
	if stepRef != "" {
		f.StepRef = stepRef
	}
	return f
}

func (ev *Evidence) baselineConfounders() []string {
	var out []string
	if ev.Prior == nil {
		return out
	}
	if ev.Prior.Headerless > 0 || ev.Prior.Truncated() {
		out = append(out, observe.ConfounderHistoryTruncated)
	}
	if ev.Extent != nil && !ev.Extent.ChannelDetails {
		out = append(out, observe.ConfounderCrossStepJoinUnavailable)
	}
	return out
}

// --- Locus 3 -----------------------------------------------------------------

// workerNotTerminated is section 9.4 row 3: a worker at 'in progress' under a
// terminal header. The predicate is observe.WorkerRow.Stalled, which is
// section 12.2 row 4's and is called rather than restated.
//
// Row 3's *cannot see* is that nothing says why, and that the step aggregate
// **hides** the row rather than merely omitting it: cpipes_execution_status_details
// filters status != 'in progress', so the step's totals silently
// describe the workers that finished. That is carried in the basis because it
// is the thing an operator reading a green step summary most needs told.
func (c Classifier) workerNotTerminated(ev *Evidence) Finding {
	const locus = LocusWorkerNotTerminated
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	rows := ev.workerRows()
	if len(rows) == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"session %q has no worker rows, so there is none to be stalled. That is locus %s's observation, "+
				"not this one's", ev.SessionId, LocusRunNotStarted))
	}
	if ev.Header == nil {
		return notEvaluable(locus, fmt.Sprintf(
			"session %q has %d worker rows and no run header, and the predicate is a worker that never "+
				"terminated *under a header that did*. Without the header a row at 'in progress' is a "+
				"running worker and a stalled one at once",
			ev.SessionId, len(rows)), observe.ConfounderHistoryTruncated)
	}
	var stalled []observe.WorkerRow
	for i := range rows {
		if rows[i].Stalled() {
			stalled = append(stalled, rows[i])
		}
	}
	if len(stalled) == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"all %d worker rows of session %q reached a terminal state under a header at %q",
			len(rows), ev.SessionId, ev.Header.Status)}
	}
	conf := []string{observe.ConfounderStallCauseUnknown}
	var subjects []string
	labelled := 0
	for i := range stalled {
		subjects = append(subjects, "worker "+strconv.FormatInt(stalled[i].Key, 10))
		if stalled[i].StepId != "" {
			labelled++
		}
	}
	basis := fmt.Sprintf(
		"%d of %d worker rows of session %q are still at 'in progress' under a header that reached %q. "+
			"The record says nothing about why: this locus collapses a killed task, an out-of-memory kill, "+
			"a lost node and a hung read into one observation. Their six counts are NULL rather than 0, "+
			"because only UpdatePipelineExecutionStatus sets them, so no arithmetic over this run's "+
			"volumes includes them. **Their step label is the one their insert wrote**: the insert writes "+
			"cpipes_step_id since release 4.1.26, so a worker that never terminated names its step, and a "+
			"row written before then has an empty label, which only that same update set — %d of "+
			"the %d carry one. The step aggregate then does not merely omit these rows: "+
			"cpipes_execution_status_details is a GROUP BY filtered `status <> 'in progress'`, so "+
			"the step's totals describe the workers that finished and read as a clean step",
		len(stalled), len(rows), ev.SessionId, ev.Header.Status, labelled, len(stalled))
	f := Finding{Locus: locus, Verdict: Present, Basis: basis, Subjects: subjects}
	if len(stalled) == 1 {
		shard := int64(stalled[0].ShardId)
		f.ShardRef = &shard
		if stalled[0].StepId != "" {
			f.StepRef = stalled[0].StepId
		}
	}
	// The label is ambiguous either way here, and for two different reasons: an
	// empty one is unknowable by the paragraph above, and a non-empty one is a
	// stage location rather than a step identity.
	conf = append(conf, observe.ConfounderStepLabelAmbiguous)
	f.Confounders = conf
	return f
}

// --- Locus 4 -----------------------------------------------------------------

// workerFailed is section 9.4 row 4: a worker reported 'failed'.
//
// This is the simplest predicate in the table and its *cannot see* is the
// largest. error_message is strings.Join(processingErrors, ",") with eight
// heterogeneous feeders and no escaping, so it cannot be split back into
// the errors that made it, and no column of the row carries a class.
// **The confounder vocabulary has no member for that either**, so the
// basis says it in prose and reports the comma count as the lower bound it is.
func (c Classifier) workerFailed(ev *Evidence) Finding {
	const locus = LocusWorkerFailed
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	rows := ev.workerRows()
	if len(rows) == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"session %q has no worker rows, so no worker can have failed", ev.SessionId))
	}
	var failed []observe.WorkerRow
	for i := range rows {
		if rows[i].Status == observe.StatusFailed {
			failed = append(failed, rows[i])
		}
	}
	if len(failed) == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"none of the %d worker rows of session %q is at %q", len(rows), ev.SessionId, observe.StatusFailed)}
	}
	var conf, subjects []string
	segments := 0
	withMessage := 0
	anyEmptyStep := false
	for i := range failed {
		subjects = append(subjects, "worker "+strconv.FormatInt(failed[i].Key, 10))
		if failed[i].ErrorMessage != "" {
			withMessage++
			segments += strings.Count(failed[i].ErrorMessage, ",") + 1
		}
		if failed[i].StepId == "" {
			anyEmptyStep = true
		}
	}
	basis := fmt.Sprintf(
		"%d of %d worker rows of session %q are at 'failed'; %d carry an error_message. That column is "+
			"strings.Join(processingErrors, \",\") with eight append sites feeding it and no escaping, "+
			"and the messages contain commas, so it cannot be split back into the errors that made "+
			"it: %d comma-separated segments is an upper bound on how many things went wrong and not a "+
			"count of them. No column of the row carries a class, and jets/compute_pipes constructs "+
			"984 distinct errors that all arrive here as text",
		len(failed), len(rows), ev.SessionId, withMessage, segments)
	f := Finding{Locus: locus, Verdict: Present, Basis: basis, Subjects: subjects}
	if len(failed) == 1 {
		shard := int64(failed[0].ShardId)
		f.ShardRef = &shard
		if failed[0].StepId != "" {
			f.StepRef = failed[0].StepId
			conf = append(conf, observe.ConfounderStepLabelAmbiguous)
		}
	}
	if anyEmptyStep && !slices.Contains(conf, observe.ConfounderStepLabelAmbiguous) {
		conf = append(conf, observe.ConfounderStepLabelAmbiguous)
	}
	f.Confounders = conf
	return f
}

// --- Locus 5 -----------------------------------------------------------------

// sinkFailedUnderCompletedWorker is section 9.4 row 5: a DAG edge carrying an
// error under a worker that completed.
//
// **It is NotEvaluable on an ordinary deployment**, and that is the strongest
// case for this package being three-valued. jetsapi.pipeline_execution_channel_details
// is created by `update_db -migrateDb` and was absent from all four production
// environments measured on 2026-08-25, so a boolean predicate would
// report *no sink failed* on every one of them.
//
// Row 5's own *cannot see* is that an empty child set has three producers the
// record does not separate: a step with no writer results, a child insert whose
// error the caller does not propagate, and a migration that has not run. This
// implementation separates the third from the other two — that is what Extent
// is for — and cannot separate the first two.
func (c Classifier) sinkFailedUnderCompletedWorker(ev *Evidence) Finding {
	const locus = LocusSinkFailedUnderCompletedWorker
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if !ev.Extent.ChannelDetails {
		return notEvaluable(locus,
			"jetsapi.pipeline_execution_channel_details is not deployed on this database, so no DAG edge "+
				"can be read. It arrives with `update_db -migrateDb` and was absent from all four "+
				"production environments measured on 2026-08-25, so this is the ordinary state "+
				"rather than the exception",
			observe.ConfounderCrossStepJoinUnavailable)
	}
	if len(ev.Edges) == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"jetsapi.pipeline_execution_channel_details is deployed and holds no row for session %q. Three "+
				"things produce that and the record separates none of them: a run whose workers reported no "+
				"writer results at all, a child insert whose error InsertChannelExecutionDetails logged "+
				"while its caller carried on, and a run that predates the migration. Only the third is "+
				"ruled out here", ev.SessionId),
			observe.ConfounderCrossStepJoinUnavailable)
	}
	var hits []Edge
	for i := range ev.Edges {
		e := ev.Edges[i]
		if e.ErrorMessage == "" {
			continue
		}
		if e.ParentStatus != observe.StatusCompleted {
			continue
		}
		hits = append(hits, e)
	}
	if len(hits) == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"none of the %d channel-detail rows of session %q carries an error_message under a parent "+
				"worker at 'completed'", len(ev.Edges), ev.SessionId)}
	}
	var subjects []string
	folded := 0
	for i := range hits {
		subjects = append(subjects, "edge "+strconv.FormatInt(hits[i].Key, 10))
		if hits[i].SinksCount > 1 {
			folded++
		}
	}
	basis := fmt.Sprintf(
		"%d of %d channel-detail rows of session %q carry an error_message while their parent worker "+
			"reached 'completed', so the worker reported success and one of its sinks did not. An edge is "+
			"an aggregate over sinks: %d of the %d name no sink at all, because output_entity is blanked "+
			"when a row folds more than one (output_sinks_count > 1), so a message from one failing sink "+
			"of many names none of them",
		len(hits), len(ev.Edges), ev.SessionId, folded, len(hits))
	f := Finding{Locus: locus, Verdict: Present, Basis: basis, Subjects: subjects}
	if len(hits) == 1 && hits[0].ParentStepId != "" {
		f.StepRef = hits[0].ParentStepId
		f.Confounders = []string{observe.ConfounderStepLabelAmbiguous}
	}
	if len(hits) == 1 && hits[0].ParentShard != nil {
		shard := *hits[0].ParentShard
		f.ShardRef = &shard
	}
	return f
}

// --- Locus 6 -----------------------------------------------------------------

// rowsLostSilently is section 9.4 row 6: counts collapse with every status
// terminal and clean.
//
// **This is the one locus of the nine that is a detector rather than a
// predicate**, and the one that carries a threshold. It runs
// observe.VolumeCollapse rather than restating its rule, so its unsourced
// numbers stay one thing to source, each step is judged against its own history
// as the detector judges it (Evidence.Volume), and the confounders on the finding
// are the ones the detector would have written on the anomaly — including the
// four it reads from the run's configuration, which no structural predicate
// here needs.
func (c Classifier) rowsLostSilently(ev *Evidence) Finding {
	const locus = LocusRowsLostSilently
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if ev.Workers == nil || len(ev.Workers.Rows) == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"session %q has no worker rows, so there is no input and output count to compare", ev.SessionId))
	}
	completed := 0
	withCounts := 0
	for _, r := range ev.Workers.Rows {
		if r.Status != observe.StatusCompleted {
			continue
		}
		completed++
		if r.InputRecords != nil && r.OutputRecords != nil {
			withCounts++
		}
	}
	if completed == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"none of the %d worker rows of session %q reached 'completed'. The detector fires only on a "+
				"completed worker: a failed one has already reported itself through its status, and one "+
				"still in progress has NULL counts", len(ev.Workers.Rows), ev.SessionId))
	}
	if withCounts == 0 {
		return notEvaluable(locus, fmt.Sprintf(
			"%d worker rows of session %q reached 'completed' and none carries both an "+
				"input_records_count and an output_records_count, so no ratio exists to compare",
			completed, ev.SessionId))
	}

	anomalies := c.Volume.Detect(&observe.Evidence{
		Extent:  ev.Extent.Extent,
		Workers: ev.Workers,
		Configs: map[string]*observe.ConfigConfounders{ev.SessionId: ev.Config},
		Volume:  ev.Volume,
	})
	if len(anomalies) == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"%d of %d worker rows of session %q completed with both counts set, and none that read at "+
				"least %d rows emitted less than %.0f%% of its step's median ratio over the step's last %d "+
				"runs, or, for a step with fewer than %d prior runs, less than %.0f%% of what it read (%s)",
			withCounts, len(ev.Workers.Rows), ev.SessionId, c.Volume.MinInput, 100*(1-c.Volume.MaxDrop),
			c.Volume.HistoryRuns, c.Volume.MinPriorRuns, 100*c.Volume.MinRatio, c.Volume.Ref())}
	}
	var subjects, conf []string
	for i := range anomalies {
		subjects = append(subjects, "worker "+anomalies[i].SubjectRef)
		for _, x := range anomalies[i].Confounders {
			if !slices.Contains(conf, x) {
				conf = append(conf, x)
			}
		}
	}
	basis := fmt.Sprintf(
		"%s found %d of the %d completed worker rows of session %q emitting materially fewer rows than "+
			"their step usually does for what it reads. This is the one locus of the nine that carries a "+
			"threshold, and its numbers are unsourced: nothing in this repository has measured how much a "+
			"step's output ratio varies from run to run. The first anomaly's own basis: %s",
		c.Volume.Ref(), len(anomalies), completed, ev.SessionId, anomalies[0].ExpectedBasis)
	f := Finding{Locus: locus, Verdict: Present, Basis: basis, Confounders: conf, Subjects: subjects}
	if len(anomalies) == 1 {
		for _, r := range ev.Workers.Rows {
			if strconv.FormatInt(r.Key, 10) != anomalies[0].SubjectRef {
				continue
			}
			shard := int64(r.ShardId)
			f.ShardRef = &shard
			if r.StepId != "" {
				f.StepRef = r.StepId
				if !slices.Contains(f.Confounders, observe.ConfounderStepLabelAmbiguous) {
					f.Confounders = append(f.Confounders, observe.ConfounderStepLabelAmbiguous)
				}
			}
		}
	}
	return f
}

// --- Locus 7 -----------------------------------------------------------------

// perRecordFailuresReported is section 9.4 row 7: process_errors rows exist for
// the run, and one of their error codes reports.
//
// **The rows are read for their codes and counted, and no message is kept or
// quoted.** Each row is given its code (ReadErrorCodes, jets/errorcode), and a
// code reports when its stored rows in the run reach its threshold and it is
// not a debug raise. The locus is present when any code reports, and absent
// when the run has rows and every code is quiet; either way the basis names
// every code with its count, so a code below its threshold is still seen.
//
// Row 7's *cannot see* is still dense. The table carries cpipes_step_id,
// error_channel and operator_type only where the error channel's spec declares
// them, so a row can lack all three, and it has no
// pipeline_execution_details_key, so a row cannot be joined to one worker. The
// count is censored at a cap that differs by operator, 20 for jetrules and
// map_record unless configured and 50 for the inference operators, and past the
// cap an operator stops storing rows, so a code's count is a lower bound; and
// grouping_key is written by the jetrules operator only, and by nothing before
// 2026-10-13.
func (c Classifier) perRecordFailuresReported(ev *Evidence) Finding {
	const locus = LocusPerRecordFailuresReported
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if !ev.Extent.ProcessErrors || ev.Errors == nil {
		return notEvaluable(locus,
			"jetsapi.process_errors is not deployed on this database, so the absence of a per-record "+
				"failure cannot be told from the absence of the table")
	}
	if ev.Errors.Rows == 0 && ev.Header == nil && len(ev.workerRows()) == 0 {
		// No run record at all: no header and no worker row. There was no run
		// to report a failure or to fail to report one, and a registration
		// session, which the delivery loci are judged on, is exactly this case.
		// Absent here would count every such session into this locus's
		// denominator as a run that reported nothing.
		return notEvaluable(locus, fmt.Sprintf(
			"session %q has no run header and no worker row, so there is no run whose per-record failures "+
				"could have been reported; jetsapi.process_errors holds no row for it either", ev.SessionId))
	}
	if ev.Errors.Rows == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"jetsapi.process_errors holds no row for session %q. That is a weaker statement than it looks: "+
				"the table is optional, and locus %s is the case where a failing operator had no error "+
				"channel to report through at all",
			ev.SessionId, LocusPerRecordFailuresUnreportable)}
	}
	e := ev.Errors
	var codes string
	reporting := 0
	switch {
	case len(e.Codes) == 0:
		// Rows read without their codes, which Gather does not produce: the
		// rows are reported, as before codes, rather than hidden.
		codes = "The rows were not read for their error codes, so they are reported as they stand"
		reporting = -1
	default:
		parts := make([]string, len(e.Codes))
		for i, cc := range e.Codes {
			parts[i] = cc.Describe()
			if cc.Reports() {
				reporting++
			}
		}
		codes = fmt.Sprintf("Its rows have %d error %s: %s", len(e.Codes), plural(len(e.Codes), "code", "codes"),
			strings.Join(parts, "; "))
		switch {
		case reporting == 0:
			codes += ". None reports, so the locus is absent for this run, and every code is counted here"
		case reporting < len(e.Codes):
			codes += fmt.Sprintf(". %d of them %s; the others are counted here and raise nothing", reporting,
				plural(reporting, "reports", "report"))
		}
		if !e.Catalogue {
			codes += ". The workspace's catalogue (jetsapi.error_code_catalogue) is absent from this database, " +
				"so every workspace message reads uncatalogued"
		}
	}
	basis := fmt.Sprintf(
		"jetsapi.process_errors holds %d rows for session %q over %d shards, between %s and %s. %s. "+
			"**Read the counts as a lower bound**: reporting is capped per operator instance, at %d for "+
			"jetrules and map_record unless their max_error_count says otherwise and 50 for the inference "+
			"operators, and past the cap the operator stops storing rows and keeps counting silently, so "+
			"the censoring point varies with the cluster size. A code is the head its catalogue entry or "+
			"JetStore names, and no message is quoted here, because a message's tail can carry a record's "+
			"values. The table names a row's cpipes_step_id, error_channel and operator_type only where the "+
			"error channel's spec declares them, %d of these rows naming their operator type, and has no "+
			"pipeline_execution_details_key, so a row cannot be joined to one worker. %d rows name an "+
			"input_column and %d carry a saved rete session; grouping_key is written by the jetrules "+
			"operator only, and by nothing before 2026-10-13",
		e.Rows, ev.SessionId, e.Shards,
		e.First.Format(timeFmt), e.Last.Format(timeFmt), codes,
		errorcode.DefaultMaxErrorCount, e.WithOperatorType,
		e.WithInputColumn, e.WithReteSession)
	verdict := Present
	if reporting == 0 {
		verdict = Absent
	}
	f := Finding{Locus: locus, Verdict: verdict, Basis: basis, Codes: e.Codes}
	if verdict == Present {
		f.Subjects = []string{fmt.Sprintf("%d process_errors rows", e.Rows)}
	}
	return f
}

// --- Locus 8 -----------------------------------------------------------------

// perRecordFailuresUnreportable is section 9.4 row 8: an operator that could
// report per-record errors is configured without an error channel, so its
// failures have nowhere to go.
//
// **The gate's analysis says eight of the nine loci are computable in SQL of the shape
// the detectors use, and this row is the reason that is narrower than it reads.** Row
// 8's predicate is not over the execution record at all: it is over the run's
// stored *configuration*, a JSON document in a jetsapi column, and it is
// answered by walking that document in Go rather than by a GROUP BY. The count
// that survives is **seven** predicates in the detectors' shape, this one in Go over a
// jetsapi column, and one — locus written_not_arrived — outside the database
// entirely.
//
// Row 8's *cannot see* column reads "Everything", and the reason the verdict
// here is ever anything but NotEvaluable is that the configuration is a second
// substrate the record does not have. What it inherits instead is the
// configuration's own three limits: at most one step's config, no row at all
// for a run that failed at sharding validation, and no environment.
func (c Classifier) perRecordFailuresUnreportable(ev *Evidence) Finding {
	const locus = LocusPerRecordFailuresUnreportable
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if !ev.Extent.CpipesStatus || ev.Survey == nil {
		return notEvaluable(locus,
			"jetsapi.cpipes_execution_status is not deployed on this database. This locus is not a "+
				"predicate over the execution record at all: an operator's failures have nowhere to go "+
				"when its configuration declares no error channel, and the configuration is the only "+
				"place that is written down")
	}
	if !ev.Survey.Read {
		return notEvaluable(locus, ev.Survey.Note+
			". This locus is a predicate over the configuration rather than over the execution record, so "+
			"an unread configuration leaves it unanswerable rather than absent")
	}
	ops := &ev.Survey.Operators
	if ops.Total() == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"the stored configuration of session %q holds no instance of the five operator types whose "+
				"row-level failures can reach process_errors (map_record, jetrules, ollama, embed, vllm), "+
				"so none of its %d other operators could have reported one in any configuration. %s",
			ev.SessionId, ops.Others, ev.Survey.Note)}
	}
	if ops.Unreportable() == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"all %d instances of the five reporting operator types in the stored configuration of session "+
				"%q declare an error channel. %s", ops.Total(), ev.SessionId, ev.Survey.Note)}
	}
	var parts, subjects []string
	for _, t := range errorChannelOperators {
		if n := ops.WithoutChannel[t]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, t))
			subjects = append(subjects, fmt.Sprintf("%s x%d", t, n))
		}
	}
	basis := fmt.Sprintf(
		"%d of the %d instances of the five reporting operator types in the stored configuration of "+
			"session %q declare no error channel: %s. Their row-level failures are logged and forgotten — "+
			"no process_errors row, no count, nothing in the execution record — so **this locus is "+
			"indistinguishable from a clean run by the record alone**, which is why it is answered from "+
			"the configuration. Over the 47 live configurations the corpus is at its most extreme here: "+
			"243 of 243 map_record instances declare none. %s",
		ops.Unreportable(), ops.Total(), ev.SessionId, strings.Join(parts, ", "), ev.Survey.Note)
	return Finding{Locus: locus, Verdict: Present, Basis: basis, Subjects: subjects}
}

// --- Locus 9 -----------------------------------------------------------------

// writtenNotArrived is section 9.4 row 9: an edge names a destination the data
// is not at.
//
// **It is NotEvaluable here always, and that is the honest verdict rather than
// a gap in the implementation.** Section 9.4 says it in one clause — "it is a
// check against S3 or Postgres rather than a query" — and the consequence is
// that no predicate over jetsapi can answer it. So section 9.5's "eight of the
// nine are computable in SQL" is right that this one is not, and this package
// says so in every report rather than omitting the row: a locus that is never
// asked is not a locus that never fires, and the per-class denominators are
// what would lose the difference.
func (c Classifier) writtenNotArrived(ev *Evidence) Finding {
	const locus = LocusWrittenNotArrived
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	conf := []string{observe.ConfounderStagePrefixReused}
	if !ev.Extent.ChannelDetails {
		return notEvaluable(locus,
			"this locus needs an output_location to check, and it lives on "+
				"jetsapi.pipeline_execution_channel_details, which is not deployed on this database. "+
				"Even where it is, the check is against S3 or Postgres rather than a query over "+
				"jetsapi, so no predicate in this package can answer it",
			append(conf, observe.ConfounderCrossStepJoinUnavailable, observe.ConfounderNoPhysicalLocation)...)
	}
	located, blank := 0, 0
	for i := range ev.Edges {
		if ev.Edges[i].OutputLocation == "" {
			blank++
			continue
		}
		located++
	}
	if blank > 0 {
		conf = append(conf, observe.ConfounderNoPhysicalLocation)
	}
	return notEvaluable(locus, fmt.Sprintf(
		"session %q has %d channel-detail rows naming a physical output_location and %d naming none. "+
			"Whether the data is there is a check against S3 or a database rather than a query over "+
			"jetsapi, and this package does not make it. Two things would qualify the check if it were "+
			"made: an empty output_location under a known output_type means the sink has no physical "+
			"location — a memory channel never leaves the process — and must not be read as a lost write; "+
			"and a later run of the same session overwrites the stage prefix, so *absent* and *superseded* "+
			"are the same observation",
		ev.SessionId, located, blank), conf...)
}

// --- Loci 10 and 11: a feed's deliveries ----------------------------------------

// deliveryOverdue is the first of the two delivery loci: a feed anomaly with
// signal arrival on the session, meaning nothing arrived within the feed's
// declared cadence after it. feed_overdue hangs that finding on the session of
// the feed's last delivery, the one after which nothing came, because a feed
// that stops has no session of its own.
func (c Classifier) deliveryOverdue(ev *Evidence) Finding {
	return c.deliveryLocus(ev, LocusDeliveryOverdue, func(d *DeclaredFeed) bool {
		missing, err := feedprofile.Missing(feedprofile.FeedOverdue, d.Feed.Profile, d.Feed.Cumulative)
		return err == nil && len(missing) == 0
	}, "declares a cadence, so feed_overdue judges it, and no arrival anomaly hangs on this delivery: "+
		"either a later delivery came, or the feed was not yet overdue when it was last judged")
}

// deliveryDepartsProfile is the second: a feed anomaly with any other signal —
// a delivery that arrived and departs from what the feed's profile declares.
// The signal and the detector say which departure.
func (c Classifier) deliveryDepartsProfile(ev *Evidence) Finding {
	return c.deliveryLocus(ev, LocusDeliveryDepartsProfile, func(d *DeclaredFeed) bool {
		for _, det := range feedprofile.Detectors {
			if det == feedprofile.FeedOverdue {
				continue
			}
			ok, err := feedprofile.Applies(det, d.Feed.Cumulative)
			if err != nil || !ok {
				continue
			}
			if missing, err := feedprofile.Missing(det, d.Feed.Profile, d.Feed.Cumulative); err == nil && len(missing) == 0 {
				return true
			}
		}
		return false
	}, "declares what at least one delivery check compares against, and no departure anomaly hangs on this "+
		"delivery")
}

// deliveryLocus is the predicate both delivery loci share.
//
//   - **Present** when a feed anomaly on the session lands at the locus. The
//     basis names each feed by its source configuration, its client included,
//     and says when the delivery was registered under another client.
//   - **Absent** when the session is a delivery of a profiled feed whose
//     declaration the locus's detectors judge, and no anomaly lands there. The
//     basis says the verdict is as current as the last detection run over the
//     feed, which this package cannot see.
//   - **NotEvaluable** otherwise: the anomaly table is not deployed, or the
//     session is not a registration of any feed whose profile the locus's
//     detectors judge — which is what every pipeline run's own session is.
func (c Classifier) deliveryLocus(ev *Evidence, locus string, judged func(*DeclaredFeed) bool,
	absentBecause string) Finding {
	fe := ev.Feed
	if fe == nil || !fe.Read {
		why := "no feed evidence was gathered for session " + ev.SessionId
		if fe != nil && fe.Note != "" {
			why = fe.Note
		}
		return notEvaluable(locus, why)
	}
	if placed := fe.At(locus); len(placed) > 0 {
		return deliveryPresent(ev, locus, placed)
	}
	var judgedFeeds []string
	for _, d := range fe.DeliveryOf() {
		if judged(d) {
			judgedFeeds = append(judgedFeeds, d.Name())
		}
	}
	if len(judgedFeeds) == 0 {
		why := fmt.Sprintf("session %q carries no feed anomaly at this locus and is not a registration of any "+
			"feed whose profile this locus's detectors judge, so there is nothing to have fired", ev.SessionId)
		if fe.Registrations == nil {
			why += "; jetsapi.input_registry is not deployed, so which feed the session delivers could not be read"
		}
		return notEvaluable(locus, why)
	}
	return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
		"session %q is a delivery of %s, whose profile %s. A detector's verdict is read from "+
			"jetsapi.anomaly, so this one is as current as the last detection run over the feed",
		ev.SessionId, strings.Join(judgedFeeds, "; "), absentBecause)}
}

// deliveryPresent is a delivery locus that holds.
func deliveryPresent(ev *Evidence, locus string, placed []observe.Anomaly) Finding {
	fe := ev.Feed
	var b strings.Builder
	fmt.Fprintf(&b, "%d feed anomaly/anomalies on session %q land at locus %s", len(placed), ev.SessionId, locus)
	if locus == LocusDeliveryOverdue {
		b.WriteString(". A feed that stops has no session of its own, so the finding hangs on the session of " +
			"the feed's last delivery, the one after which nothing came")
	}
	for _, d := range fe.feedsOf(placed) {
		fmt.Fprintf(&b, ". It concerns %s", d.Name())
		if s := fe.RegisteredElsewhere(d); s != "" {
			b.WriteString("; " + s)
		}
		if d.Configured && !d.Profiled {
			b.WriteString("; its source configuration holds no profile that validates now, so the declaration the " +
				"detector compared against cannot be re-read")
		}
	}
	var conf, subjects []string
	for _, a := range placed {
		fmt.Fprintf(&b, ". %s, signal %s, observed %s: %s", a.DetectorRef, a.SignalType, a.ObservedValue,
			a.ExpectedBasis)
		subjects = append(subjects, "anomaly "+a.AnomalyId)
		for _, x := range a.Confounders {
			if !slices.Contains(conf, x) {
				conf = append(conf, x)
			}
		}
	}
	// Which incident the finding is written on, its own or its condition's,
	// is not decided here: a condition spans deliveries, and placing a finding
	// in one reads incidents and verdicts, which is the shadow writer's
	// (feed_condition.go, and the feedcondition package).
	return Finding{Locus: locus, Verdict: Present, Basis: b.String(), Confounders: conf, Subjects: subjects}
}

// timeFmt is RFC3339 without the sub-second noise, which is what every basis
// string in observe uses and what an operator reads.
const timeFmt = "2006-01-02T15:04:05Z07:00"
