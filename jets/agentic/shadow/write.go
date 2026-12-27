package shadow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/feedcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/rca"
	"github.com/artisoft-io/jetstore/jets/agentic/runcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/artisoft-io/jetstore/jets/errorcode"
)

// Writer runs triage and RCA over one session and writes what they concluded.
//
// It is the first thing in JetStore that writes jetsapi.incident — until this
// task the two INSERT sites in the tree were both test fixtures — and it
// is deliberately the only one.
type Writer struct {
	// Classifier is triage's eleven predicates: nine over a run's record and
	// two over a feed's deliveries.
	Classifier triage.Classifier
	// Ranker is rca's deterministic floor. **The model arm is not wired**:
	// rca.Consult is a measurement rather than a step, it needs a model
	// name from the environment, and a run that silently consulted one would
	// make every hypothesis's provenance depend on a variable nothing records
	// on the row.
	Ranker rca.Ranker

	// Actor is the agent identity written on every transition. Required: a
	// transition with no actor is the one thing the incident_event table exists
	// to prevent, and there is no honest default for *who this was*.
	Actor string

	// Severity is written on every incident, and **it is a posture rather than
	// a measurement**.
	//
	// jetsapi.incident.severity is NOT NULL over five values and no locus
	// determines any of them: the nine loci say where evidence sits and none
	// says how much it matters, and the record carries no
	// cost, no memory, no CPU and no duration finer than one wall clock per
	// worker — so there is no impact signal to derive one from either. Triage
	// therefore gives Finding no severity field, and the first writer has to
	// supply what the classifier refuses to invent.
	//
	// **The default is `info`, argued from the deployment posture and not from
	// the failure.** Nothing acts on these rows: they are read by a supervisor
	// and by nothing else, so every incident this writer produces is
	// informational *by construction* — which is a property of shadow mode
	// rather than an opinion about the run. The day something acts on one, the
	// same argument stops holding and a policy is owed; that is the value's
	// falsification condition and it is the reason `info` is not merely the
	// smallest number available.
	//
	// **Two consequences, stated rather than left to be found.** The column is
	// constant across every row this writer produces, so it sorts nothing and
	// filters nothing — which is why the decision to order the supervision
	// list by detection time rather than by severity is now moot as well as
	// right. And a constant is the *least bad* option rather than a good one:
	// the vocabulary has no `not_assessed` member and the column is NOT NULL, so
	// there is no way to say *this was not judged*. Whether the
	// column should be nullable or the vocabulary widened is open, on the argument
	// made one column over.
	Severity string

	// ModelVersion is written to incident_model_version. See the package
	// constant for why it is a hand-transcribed string.
	ModelVersion string

	// Baseline is how far back the step history reaches. Zero reads none, which
	// makes locus step_never_started NotEvaluable rather than Absent — a
	// legitimate answer and not a degraded one.
	Baseline time.Duration

	// DryRun classifies, ranks and reports, and writes nothing.
	DryRun bool

	// Now is the clock, injectable so a test can order transitions
	// unambiguously. Nil means time.Now().UTC().
	Now func() time.Time

	// dryRaised are the incidents a dry run has reported as written, so that
	// the later deliveries of a feed condition, which a dry run leaves with no
	// incident to join, report joining it rather than raising it again.
	dryRaised map[string]bool

	// dryVerdicts, by session, and dryRunIncidents are the run verdicts and the
	// run incidents a dry run has reported and a real run would have stored.
	// Placing a later run's finding reads them beside the database's
	// (overlayDry), so a dry run places it where a real run would.
	dryVerdicts     map[string][]runcondition.Row
	dryRunIncidents []dryRunIncident
}

// dryRunIncident is a run incident a dry run reported, at its condition's key.
type dryRunIncident struct {
	key      runcondition.Key
	incident runcondition.Incident
}

// DefaultWriter is the starting point. Actor has no default and must be set.
func DefaultWriter() Writer {
	return Writer{
		Classifier:   triage.Default(),
		Ranker:       rca.Default(),
		Severity:     SeverityInfo,
		ModelVersion: ModelVersion,
		Baseline:     30 * 24 * time.Hour,
	}
}

func (w *Writer) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

// IncidentWritten is one incident this run produced.
type IncidentWritten struct {
	IncidentId string
	// SessionId is the session the incident is written on: the session run,
	// or, for a feed condition's incident raised by a later delivery, the
	// condition's first delivery.
	SessionId string
	Locus     string
	// ErrorCode is the error code the incident is for, at
	// per_record_failures_reported, and "" elsewhere.
	ErrorCode string
	// Status is where the incident was left: `triaged` when the ranker produced
	// no hypothesis for the locus, `diagnosed` when it did. **Never anything
	// else** — see ShadowStatuses.
	Status     string
	Hypotheses int
	// ChainSeq is the audit chain seq the last transition produced, and it is
	// **0 for everything this writer creates**. RecordIncidentTransition appends
	// a chain event only when the incident names an AgentRun, and a
	// deterministic classifier is not one — so these transitions are durable and
	// attributable and are not tamper-evident. It is reported
	// rather than dropped so that the zero is visible in the output instead of
	// being a property somebody has to know.
	ChainSeq int
}

// SessionResult is what one call concluded and what it wrote.
type SessionResult struct {
	SessionId string
	// Report is all eleven verdicts, kept whole. A caller counting per class
	// iterates this and not Written: the loci that did *not* fire are the
	// denominator, and a result that carried only the hits would supply
	// numerators alone.
	Report  *triage.Report
	Ranking *rca.Ranking

	// Written are the incidents this call wrote. One may be on another
	// session: a feed condition's incident, raised on the condition's first
	// delivery when a later delivery is the first of it to be triaged.
	Written []IncidentWritten
	// AlreadyRaised are the fired loci this session already had an incident for.
	// **This is the add-never-retract rule in one field** — see Run.
	AlreadyRaised []string
	// Grouped are the fired loci written as no incident here, because the
	// finding belongs to a condition whose incident is on another session: a
	// feed condition's, "<locus> (into <incident id>)", or a run condition's,
	// "<locus> [<code>] (into <incident id>)" with the code at
	// per_record_failures_reported only. The join is recorded
	// (jetsapi.incident_join) and derived again on every read (the
	// feedcondition and runcondition packages): nothing reads the record.
	Grouped []string
	// JoinsRecorded is how many joins of this call were recorded for the first
	// time; one already recorded keeps its row and its time. Zero for a dry
	// run.
	JoinsRecorded int
	// JoinsNotRecorded says, one entry each, which joins could not be recorded
	// and why. They are joins all the same, in Grouped (see join).
	JoinsNotRecorded []string
	// RunFindings is how many jetsapi.run_finding rows this call stored or
	// upgraded: the verdict of every run locus, and of every error code, of a
	// session with a live run header. Zero for a dry run.
	RunFindings int
	// UnmappedLoci are the fired loci the gate's table maps to no cause class, so
	// the incident is written and carries no hypothesis. Two of the nine are
	// permanently in this state.
	UnmappedLoci []string
	// Anomalies is how many detector rows were available to the ranker.
	// Zero is the ordinary case: jetsapi.anomaly is deployed nowhere that has
	// not migrated since it was added, and no detector runs on a schedule.
	Anomalies int
	// Sentinel reports that the session is triage.SentinelSession and was
	// skipped: nothing was classified or written, and Report is empty.
	Sentinel bool
}

// Joins splits Grouped by the kind of condition joined: the findings that
// joined a feed condition's incident, and those that joined a run
// condition's. The entry's locus, its first word, decides.
func (r *SessionResult) Joins() (feed, run []string) {
	for _, g := range r.Grouped {
		if locus, _, _ := strings.Cut(g, " "); runcondition.IsRunLocus(locus) {
			run = append(run, g)
		} else {
			feed = append(feed, g)
		}
	}
	return feed, run
}

// Run classifies one session, ranks what it found, and writes one incident per
// present locus with that locus's hypotheses under it.
//
// # A re-classification that can see less
//
// Asked: what does a later run that answers `not_evaluable` where an earlier one
// answered `present` mean for an incident already written?
//
// **Answered: this writer adds and never retracts, and it does not re-derive a
// locus it has already raised.** Three things make that the right answer rather
// than the convenient one.
//
//   - **A verdict is dated.** An incident records what the record supported when
//     it was read. A later read that can see *less* — a purged worker record,
//     a table dropped, a retention clock that moved — is not evidence
//     against the earlier verdict; it is the absence of evidence, which is the
//     distinction the whole three-valued design exists to keep.
//   - **Retraction would make the retention clock a redactor.** RETENTION_DAYS
//     has no default and is set by a deployment rather than by this
//     repository. A writer that withdrew incidents when their evidence aged out
//     would let an environment variable delete a governance record, silently and
//     on a schedule nobody here controls.
//   - **The correction path already exists and is a person's.** An incident
//     raised on a verdict that was wrong is corrected by a human `reclassified`
//     transition, which is the supervision design's instrument and which records who
//     said so. Letting the classifier revise itself would produce exactly the
//     row that design calls not a label: one the measured system wrote.
//
// The asymmetric case is deliberately *not* symmetric. A locus that was
// `not_evaluable` or `absent` and is now `present` is **new information** — a
// migration ran, a table arrived, a detector was deployed — and a later call
// writes that incident. So the rule is: this writer's output over a session
// grows and never shrinks, and the only thing that removes a claim is a person.
//
// The bound on that: an incident raised from a *defective* verdict stays until
// somebody adjudicates it, and the partial-purge hole is a known way to
// produce one. That is stated rather than guarded, because the guard would be
// the retraction this paragraph argues against.
//
// # A feed finding is written on its condition's incident
//
// A finding at a delivery locus belongs to a condition: the run of consecutive
// deliveries of its feed that each carry a finding at the locus. A condition
// is one incident, on its first delivery, and the later deliveries join it
// (placeFeedFinding, and the feedcondition package for the rule). When a
// condition has no incident yet and the session run is not its first delivery,
// the first delivery's incident is raised by this call, so the incident does
// not depend on which of the condition's deliveries a run's window selects.
// After a person's verdict on a condition's incident, a finding detected later
// is new evidence and is written on its own delivery, naming the judged one.
//
// # A run finding is written on its run condition's incident
//
// Every run locus's verdict for the session, and every error code's at
// per_record_failures_reported, is stored first (jetsapi.run_finding, added
// and upgraded and never retracted), because a run condition ends only at a
// run whose verdict is absent and nothing else records one. A present finding
// at a run locus belongs to a run condition: the consecutive live runs of the
// session's process for its client with that finding, a code being a key of
// its own. It is placed as a feed finding is, by the runcondition package: one
// incident per condition, on its first run, carrying the condition's key and
// that run's start time so it is found after the run is deleted; later runs
// join it; a finding stored after a person's verdict opens a new incident. A
// per-record finding is one incident per reporting code, with the code's slug
// in its id (IncidentIdForCode).
//
// **A run is placed by the runs classified before it**: a run no triage has
// classified yet says nothing, so a condition's first run is the first whose
// verdict is stored. A caller with several runs to triage hands them all to
// RunSessions, which places them in the order they started.
func (w *Writer) Run(ctx context.Context, db DB, sessionId string) (*SessionResult, error) {
	s, err := w.open(ctx, db, sessionId)
	if err != nil {
		if s != nil {
			return s.out, err
		}
		return nil, err
	}
	if err := w.placeRunFindings(ctx, db, s); err != nil {
		return s.out, err
	}
	return s.out, w.placeDeliveryFindings(ctx, db, s)
}

// openSession is a session classified and ranked, its run verdicts stored,
// with no finding placed yet. Placing is two steps, the findings at the run
// loci and those at the delivery loci, which RunSessions takes in two orders.
type openSession struct {
	ev       *triage.Evidence
	ranking  *rca.Ranking
	findings []runcondition.Row
	existing raised
	byLocus  map[string][]rca.Hypothesis

	severity, modelVersion string

	out *SessionResult
}

// deliveryFindings reports whether a finding at a delivery locus is present.
func (s *openSession) deliveryFindings() bool {
	return slices.ContainsFunc(s.out.Report.Findings, func(f triage.Finding) bool {
		return f.Fired() && !runcondition.IsRunLocus(f.Locus)
	})
}

// open classifies and ranks a session and stores its verdicts at the run loci.
// On an error it returns the session only when its result is worth reporting.
func (w *Writer) open(ctx context.Context, db DB, sessionId string) (*openSession, error) {
	if sessionId == "" {
		return nil, errors.New("cannot classify without a session id: an incident cannot be keyed below the session")
	}
	if w.Actor == "" {
		return nil, errors.New("Writer.Actor is empty: every incident_event carries an actor, and an unattributable transition is the one thing that record exists to prevent")
	}
	// The legacy shared session holds the failures of many jobs under one id,
	// and triage reads one header per session, so classifying it would read
	// one failure of many and key every one of them on one incident. It is
	// skipped, and the caller counts it.
	if sessionId == triage.SentinelSession {
		return &openSession{out: &SessionResult{SessionId: sessionId, Report: &triage.Report{SessionId: sessionId},
			Ranking: &rca.Ranking{}, Sentinel: true}}, nil
	}
	severity := w.Severity
	if severity == "" {
		severity = SeverityInfo
	}
	modelVersion := w.ModelVersion
	if modelVersion == "" {
		modelVersion = ModelVersion
	}

	targets, err := ReadTargets(ctx, db)
	if err != nil {
		return nil, err
	}
	if !w.DryRun && (!targets.Ready() || !targets.RunFinding) {
		return nil, fmt.Errorf("shadow mode has nowhere to write: %v absent from this database. "+
			"They are created by `update_db -migrateDb`, which calls audit.InstallSchema "+
			"(through migratedb.MigrateSystemTables) — the same run that installs jetsapi.anomaly",
			targets.Missing())
	}

	ev, report, ranking, anomalies, err := w.classify(ctx, db, sessionId)
	if err != nil {
		return nil, err
	}

	out := &SessionResult{
		SessionId:    sessionId,
		Report:       report,
		Ranking:      ranking,
		Anomalies:    len(anomalies),
		UnmappedLoci: ranking.UnmappedLoci,
	}

	existing := raised{}
	if targets.Incident {
		if existing, err = raisedLoci(ctx, db, sessionId); err != nil {
			return nil, err
		}
	}

	s := &openSession{ev: ev, ranking: ranking, findings: runcondition.RowsOf(report, w.now()), existing: existing,
		byLocus: map[string][]rca.Hypothesis{}, severity: severity, modelVersion: modelVersion, out: out}
	for _, h := range ranking.Hypotheses {
		s.byLocus[h.Locus] = append(s.byLocus[h.Locus], h)
	}

	// Every run locus's verdict is stored before any finding is placed, so the
	// session is a position of its own conditions when they are read. Only a
	// session with a live run header is a position of any; the rows of one
	// without are stored by no one.
	live := ev.Header != nil && !ev.Header.Deleted()
	if live && !w.DryRun && targets.RunFinding {
		if out.RunFindings, err = storeRunFindings(ctx, db, s.findings); err != nil {
			return s, err
		}
	}
	if live && w.DryRun {
		if w.dryVerdicts == nil {
			w.dryVerdicts = map[string][]runcondition.Row{}
		}
		w.dryVerdicts[sessionId] = s.findings
	}
	return s, nil
}

// placeRunFindings places the session's present findings at the run loci
// (writeRunFinding).
func (w *Writer) placeRunFindings(ctx context.Context, db DB, s *openSession) error {
	for i := range s.out.Report.Findings {
		f := &s.out.Report.Findings[i]
		if !f.Fired() || !runcondition.IsRunLocus(f.Locus) {
			continue
		}
		if err := w.writeRunFinding(ctx, db, s.ev, f, s.findings, s.existing, s.byLocus[f.Locus], s.ranking,
			s.severity, s.modelVersion, s.out); err != nil {
			return err
		}
	}
	return nil
}

// placeDeliveryFindings places the session's present findings at the delivery
// loci (placeFeedFinding), and writes the incidents placed on it.
func (w *Writer) placeDeliveryFindings(ctx context.Context, db DB, s *openSession) error {
	out, severity, modelVersion := s.out, s.severity, s.modelVersion
	for i := range out.Report.Findings {
		f := &out.Report.Findings[i]
		if !f.Fired() || runcondition.IsRunLocus(f.Locus) {
			continue
		}
		if id, ok := s.existing.has(f.Locus, ""); ok {
			out.AlreadyRaised = append(out.AlreadyRaised, fmt.Sprintf("%s (%s)", f.Locus, id))
			continue
		}
		var key *incidentKey
		if slices.Contains(triage.DeliveryLoci, f.Locus) {
			here, k, err := w.placeFeedFinding(ctx, db, f, severity, modelVersion, out)
			if err != nil {
				return err
			}
			if !here {
				continue
			}
			key = k
		}
		if err := f.Validate(); err != nil {
			return fmt.Errorf("the classifier produced a finding that does not validate, so it was not written: %w", err)
		}
		written := IncidentWritten{
			IncidentId: IncidentIdFor(out.SessionId, f.Locus),
			SessionId:  out.SessionId,
			Locus:      f.Locus,
			Status:     audit.IncidentDetected,
			Hypotheses: len(s.byLocus[f.Locus]),
		}
		if w.DryRun {
			// Report where it *would* have been left, so a dry run and a real
			// run describe the same outcome.
			w.reportDry(&written)
			out.Written = append(out.Written, written)
			continue
		}
		if err := w.writeIncident(ctx, db, f, s.byLocus[f.Locus], s.ranking, severity, modelVersion, key,
			&written); err != nil {
			return err
		}
		out.Written = append(out.Written, written)
	}
	return nil
}

// incidentKey is what an incident carries of the condition it stands for, so
// that the condition finds it by key and position after its session is
// deleted. A run-locus incident carries its code and the client, process,
// main input source and start time of the run it is written on (runKeyOf); a
// delivery-locus incident carries its feed and the delivery's arrival
// (feedKeyOf).
type incidentKey struct {
	Code    string
	Client  string
	Process string
	// Source is the run's main input source, written as three empty strings
	// when the run has none, and at job_failed.
	Source observe.Source
	// Feed is the feed of a delivery-locus incident, "" at a run locus.
	Feed string
	// Start is the incident's position: the run's start time, or the
	// delivery's arrival. Nil when the session has no position (no live run
	// header, or a session id that is not a time), and the incident then
	// carries no key.
	Start *time.Time
}

// feedKeyOf is the key a feed incident written on a session for a placement
// carries: the placement's feed and the session's arrival. Nil, so the
// incident carries none, when no single feed's condition holds the session (no
// feed, or findings of two feeds at the locus), and when the session id is not
// a time and the session has no position.
func feedKeyOf(p *feedcondition.Placement, session string) *incidentKey {
	if p.Feed == "" || p.Condition == nil || p.Condition.Unordered || p.Condition.Shared {
		return nil
	}
	at, ok := triage.SessionArrival(session)
	if !ok {
		return nil
	}
	return &incidentKey{Feed: p.Feed, Start: &at}
}

func runKeyOf(h *triage.RunHeader, locus, code string) *incidentKey {
	k := &incidentKey{Code: code}
	if h != nil && !h.Deleted() {
		start := h.StartTime
		rk := runcondition.KeyOf(h, locus, code)
		k.Client, k.Process, k.Source, k.Start = rk.Client, rk.Process, rk.Source, &start
	}
	return k
}

// writeRunFinding places and writes a present finding at a run locus: one
// incident per run condition the finding belongs to. At
// per_record_failures_reported that is one per reporting error code, each its
// own key; elsewhere the finding is one. Each is placed by its run condition
// (placeRunFinding), and written here when the placement says so, carrying its
// code and the run's key and position.
//
// The finding's basis names every code; each incident's rationale is that
// basis with its own placement appended, and the report's finding carries
// every placement, so for one code the two are the same text.
func (w *Writer) writeRunFinding(ctx context.Context, db DB, ev *triage.Evidence, f *triage.Finding,
	findings []runcondition.Row, existing raised, hyps []rca.Hypothesis, ranking *rca.Ranking,
	severity, modelVersion string, out *SessionResult) error {
	codes := []string{""}
	if f.Locus == triage.LocusPerRecordFailuresReported {
		if reporting := f.Reporting(); len(reporting) > 0 {
			codes = codes[:0]
			for _, c := range reporting {
				codes = append(codes, c.Code)
			}
		}
	}
	locusBasis := f.Basis
	var suffixes []string
	for _, code := range codes {
		label := locusLabel(f.Locus, code)
		if id, ok := existing.has(f.Locus, code); ok {
			out.AlreadyRaised = append(out.AlreadyRaised, fmt.Sprintf("%s (%s)", label, id))
			continue
		}
		here, suffix, err := w.placeRunFinding(ctx, db, ev, f, code, findings, severity, modelVersion, out)
		if err != nil {
			return err
		}
		if !here {
			continue
		}
		suffixes = append(suffixes, suffix)
		fc := *f
		fc.Basis = locusBasis + suffix
		if err := fc.Validate(); err != nil {
			return fmt.Errorf("the classifier produced a finding that does not validate, so it was not written: %w", err)
		}
		written := IncidentWritten{
			IncidentId: IncidentIdForCode(f.SessionId, f.Locus, code),
			SessionId:  f.SessionId,
			Locus:      f.Locus,
			ErrorCode:  code,
			Status:     audit.IncidentDetected,
			Hypotheses: len(hyps),
		}
		if w.DryRun {
			w.reportDryRun(&written, ev.Header)
			out.Written = append(out.Written, written)
			continue
		}
		if err := w.writeIncident(ctx, db, &fc, hyps, ranking, severity, modelVersion, runKeyOf(ev.Header, f.Locus, code),
			&written); err != nil {
			return err
		}
		out.Written = append(out.Written, written)
	}
	f.Basis = locusBasis + strings.Join(suffixes, "")
	return nil
}

// locusLabel names a locus and, where it has one, the code, for the result's
// lists.
func locusLabel(locus, code string) string {
	if code == "" {
		return locus
	}
	return fmt.Sprintf("%s [%s]", locus, code)
}

// placeRunFinding decides where a present finding at a run locus and code is
// written, by its run condition (runcondition.Resolve), and reports true when
// it is to be written on this session, with the basis sentence to append.
// Otherwise it records the join (join) or names the incident in AlreadyRaised,
// having first raised the condition's incident on its first run when the
// condition had none (that incident in Written), and reports false.
//
// The session's own verdict is overlaid on what is stored, and so is what a dry
// run has reported of the sessions before it (overlayDry), so a dry run, which
// stores nothing, places it as a real run would. A session with no live run
// header is no position of any condition, and its incident is written here
// with no key.
func (w *Writer) placeRunFinding(ctx context.Context, db DB, ev *triage.Evidence, f *triage.Finding, code string,
	findings []runcondition.Row, severity, modelVersion string, out *SessionResult) (bool, string, error) {
	label := locusLabel(f.Locus, code)
	h := ev.Header
	if h == nil || h.Deleted() {
		return true, fmt.Sprintf(". Session %s has no live run header, so it is no position of any run condition "+
			"and the incident is written here, as a condition of one", f.SessionId), nil
	}
	key := runcondition.KeyOf(h, f.Locus, code)
	hist, err := runcondition.Read(ctx, db, key)
	if err != nil {
		return false, "", err
	}
	if v, row := runcondition.VerdictAt(findings, f.Locus, code); row != nil {
		hist.Overlay(f.SessionId, v, row.ClassifiedAt)
	}
	w.overlayDry(hist)
	p := hist.Resolve(f.SessionId)
	switch p.Kind {
	case runcondition.AlreadyRaised:
		out.AlreadyRaised = append(out.AlreadyRaised, fmt.Sprintf("%s (%s)", label, p.Target.IncidentId))
		return false, "", nil
	case runcondition.Join:
		w.join(ctx, db, out, label, p.Target.IncidentId, f, runFindingDate(&p))
		return false, "", nil
	case runcondition.RaiseAnchor:
		id := IncidentIdForCode(p.Anchor, f.Locus, code)
		// The first run may already carry an incident of this id that the key
		// does not find: one written before the key carried the main input
		// source. Raising the anchor would then write nothing (the id is
		// taken) and join this run to an incident no reader of the condition
		// finds, at every later run too. The condition's incident is written
		// here instead, once, and later runs join it.
		if other, err := otherKeyIncident(ctx, db, id, hist); err != nil {
			return false, "", err
		} else if other {
			return true, fmt.Sprintf(". This incident is for %s. Its first run, session %s, carries incident %s, "+
				"written before the run condition's key carried the main input source, which this key does not "+
				"find, so the condition's incident is written on this run, and each later run of the condition "+
				"with this finding joins it", p.Condition.Describe(), p.Anchor, id), nil
		}
		raised, err := w.raiseRunAnchor(ctx, db, &p, severity, modelVersion)
		if err != nil {
			return false, "", err
		}
		if raised == nil {
			// The first run's finding does not hold when it is classified again,
			// which a stored present verdict over a live run should not produce;
			// written here rather than lost.
			return true, fmt.Sprintf(". It belongs to %s, whose first run, session %s, did not classify as "+
				"present at this key when read, so the incident is written here", p.Condition.Describe(), p.Anchor), nil
		}
		if raised.Status != "" {
			out.Written = append(out.Written, *raised)
		}
		w.join(ctx, db, out, label, id, f, runFindingDate(&p))
		return false, "", nil
	}
	return true, p.Basis(), nil
}

// overlayDry adds to a key's history what a dry run has reported at the key and
// not stored: the verdicts of the runs it classified and the incidents it would
// have written. A real run has stored both, and it does nothing.
func (w *Writer) overlayDry(hist *runcondition.History) {
	for _, r := range hist.Runs {
		if v, row := runcondition.VerdictAt(w.dryVerdicts[r.SessionId], hist.Key.Locus, hist.Key.Code); row != nil {
			hist.Overlay(r.SessionId, v, row.ClassifiedAt)
		}
	}
	added := false
	for _, d := range w.dryRunIncidents {
		if d.key == hist.Key {
			inc := d.incident
			hist.Incidents, added = append(hist.Incidents, &inc), true
		}
	}
	if added {
		slices.SortStableFunc(hist.Incidents, func(a, b *runcondition.Incident) int {
			if c := a.Position.Compare(b.Position); c != 0 {
				return c
			}
			return strings.Compare(a.SessionId, b.SessionId)
		})
	}
}

// otherKeyIncident reports whether an incident of the given id exists and is
// not among the incidents the history read at its key: an incident of another
// key, or of none.
func otherKeyIncident(ctx context.Context, db DB, id string, hist *runcondition.History) (bool, error) {
	for _, inc := range hist.Incidents {
		if inc.IncidentId == id {
			return false, nil
		}
	}
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jetsapi.incident WHERE incident_id = $1)`, id).
		Scan(&exists); err != nil {
		return false, fmt.Errorf("while asking whether incident %s exists: %w", id, err)
	}
	return exists, nil
}

// raiseRunAnchor writes a run condition's incident on its first run, which no
// incident stands for yet, when a later run of the condition is triaged: the
// first run is classified, and only its finding at the condition's key is
// written, under its deterministic id and ON CONFLICT DO NOTHING. It returns
// nil when that finding does not hold. It is raiseAnchor for a run condition,
// and for the same reason: the condition's incident does not depend on which of
// its runs a triage window selects.
func (w *Writer) raiseRunAnchor(ctx context.Context, db DB, p *runcondition.Placement, severity,
	modelVersion string) (*IncidentWritten, error) {
	ev, report, ranking, _, err := w.classify(ctx, db, p.Anchor)
	if err != nil {
		return nil, err
	}
	var af *triage.Finding
	for i := range report.Findings {
		if report.Findings[i].Locus == p.Key.Locus && report.Findings[i].Fired() {
			af = &report.Findings[i]
		}
	}
	if af == nil {
		return nil, nil
	}
	if p.Key.Code != "" && !slices.ContainsFunc(af.Reporting(), func(c triage.CodeCount) bool {
		return c.Code == p.Key.Code
	}) {
		return nil, nil
	}
	fc := *af
	fc.Basis += p.Basis() + fmt.Sprintf(". It was raised when session %s, a later run of the condition, "+
		"was triaged", p.SessionId)
	if err := fc.Validate(); err != nil {
		return nil, fmt.Errorf("the classifier produced a finding that does not validate, so it was not written: %w", err)
	}
	var hyps []rca.Hypothesis
	for _, h := range ranking.Hypotheses {
		if h.Locus == p.Key.Locus {
			hyps = append(hyps, h)
		}
	}
	written := &IncidentWritten{
		IncidentId: IncidentIdForCode(p.Anchor, p.Key.Locus, p.Key.Code),
		SessionId:  p.Anchor,
		Locus:      p.Key.Locus,
		ErrorCode:  p.Key.Code,
		Status:     audit.IncidentDetected,
		Hypotheses: len(hyps),
	}
	if w.DryRun {
		w.reportDryRun(written, ev.Header)
		return written, nil
	}
	if err := w.writeIncident(ctx, db, &fc, hyps, ranking, severity, modelVersion, runKeyOf(ev.Header, p.Key.Locus, p.Key.Code),
		written); err != nil {
		return nil, err
	}
	return written, nil
}

// join puts a finding placed on an incident of another session in the result's
// Grouped, under its label, and records it unless this is a dry run. Every join
// goes through it, so none is counted without being recorded or reported as not.
//
// **A join that cannot be recorded does not stop the run.** Nothing decides
// anything by the record, so the finding is placed the same without it, while
// stopping would leave the sessions after this one untriaged and their
// incidents unraised, for a row no reader needs. It is not silent either: the
// failure is in JoinsNotRecorded, which the command logs and counts in its
// run's summary, and triaging the session again records the join, at that later
// time. A database that has failed altogether stops the run at its next
// statement, as before.
func (w *Writer) join(ctx context.Context, db DB, out *SessionResult, label, incidentId string, f *triage.Finding,
	dated time.Time) {
	entry := fmt.Sprintf("%s (into %s)", label, incidentId)
	out.Grouped = append(out.Grouped, entry)
	if w.DryRun {
		return
	}
	recorded, err := recordJoin(ctx, db, incidentId, f.SessionId, f.Locus, w.now(), dated)
	if err != nil {
		out.JoinsNotRecorded = append(out.JoinsNotRecorded, fmt.Sprintf("%s: %v", entry, err))
		return
	}
	if recorded {
		out.JoinsRecorded++
	}
}

// recordJoinSQL records one join, once: a join already recorded keeps its row,
// and so its first time. It selects from the incident, locking its row against
// deletion, so a retention sweep running beside it either finds the join and
// deletes it with the incident, or has deleted the incident and leaves nothing
// to join. A join is a row of its own and one statement: a session's triage has
// no transaction around it, each of its writes being complete by itself, and
// the incident joined is committed before the join is.
const recordJoinSQL = `INSERT INTO jetsapi.incident_join
    (incident_ref, session_id, locus, joined_at, finding_dated_at)
  SELECT i.incident_id, $2, $3, $4, $5
    FROM jetsapi.incident i WHERE i.incident_id = $1 FOR KEY SHARE
  ON CONFLICT (incident_ref, session_id, locus) DO NOTHING`

// recordJoin records that a session's finding at a locus was placed on an
// incident, at the time at, and reports whether it was new. dated is the date
// the finding carries, zero when it is not known.
func recordJoin(ctx context.Context, db DB, incidentId, sessionId, locus string, at, dated time.Time) (bool, error) {
	var datedAt *time.Time
	if !dated.IsZero() {
		datedAt = &dated
	}
	tag, err := db.Exec(ctx, recordJoinSQL, incidentId, sessionId, locus, at, datedAt)
	if err != nil {
		return false, fmt.Errorf("while recording the join of session %s at %s to incident %s: %w", sessionId, locus,
			incidentId, err)
	}
	return tag.RowsAffected() > 0, nil
}

// feedFindingDate is the date a placed feed finding carries, the one a person's
// verdict is compared with: its earliest anomaly's detected_at. Zero when no
// condition holds the session.
func feedFindingDate(p *feedcondition.Placement) time.Time {
	if at := p.Condition.IndexOf(p.SessionId); at >= 0 {
		return p.Condition.Members[at].FirstDetected
	}
	return time.Time{}
}

// runFindingDate is feedFindingDate for a run finding: when the run's present
// verdict was stored.
func runFindingDate(p *runcondition.Placement) time.Time {
	if at := p.Condition.IndexOf(p.SessionId); at >= 0 {
		return p.Condition.Members[at].ClassifiedAt
	}
	return time.Time{}
}

// storeRunFindingsSQL stores a run's verdicts, one row per run locus and per
// error code, adding and upgrading and never retracting: a row is inserted on a
// run's first classification and replaced only by a verdict that says more
// (runcondition.Rank: not_evaluable, absent, quiet, present), so a
// classification that can see less leaves the row as it was.
//
// **One statement for the run's rows**, because each statement here is a
// transaction of its own and so a wait for the disk: the eleven rows of an
// ordinary run, stored one at a time, were a third to over half of what
// triaging it cost.
var storeRunFindingsSQL = `INSERT INTO jetsapi.run_finding AS rf
    (session_id, locus, error_code, verdict, stored_rows, total_errors, classifier_ref, classified_at)
  SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::bigint[], $6::bigint[], $7::text[],
    $8::timestamptz[])
  ON CONFLICT (session_id, locus, error_code) DO UPDATE
     SET verdict = EXCLUDED.verdict, stored_rows = EXCLUDED.stored_rows,
         total_errors = EXCLUDED.total_errors,
         classifier_ref = EXCLUDED.classifier_ref, classified_at = EXCLUDED.classified_at
   WHERE ` + verdictRankSQL("rf.verdict") + ` < ` + verdictRankSQL("EXCLUDED.verdict")

func verdictRankSQL(col string) string {
	return fmt.Sprintf("(CASE %s WHEN '%s' THEN 0 WHEN '%s' THEN 1 WHEN '%s' THEN 2 WHEN '%s' THEN 3 ELSE -1 END)",
		col, runcondition.VerdictNotEvaluable, runcondition.VerdictAbsent, runcondition.VerdictQuiet,
		runcondition.VerdictPresent)
}

// storeRunFindings stores a run's rows, all of them or none, and returns how
// many were inserted or upgraded. No two rows may have the same key, which the
// rows of one report do not (runcondition.RowsOf).
func storeRunFindings(ctx context.Context, db DB, rows []runcondition.Row) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	var sessions, loci, codes, verdicts, classifiers []string
	var stored, totals []*int64
	var at []time.Time
	for _, r := range rows {
		sessions, loci, codes = append(sessions, r.SessionId), append(loci, r.Locus), append(codes, r.ErrorCode)
		verdicts, classifiers = append(verdicts, r.Verdict), append(classifiers, r.ClassifierRef)
		stored, totals, at = append(stored, r.StoredRows), append(totals, r.TotalErrors), append(at, r.ClassifiedAt)
	}
	tag, err := db.Exec(ctx, storeRunFindingsSQL, sessions, loci, codes, verdicts, stored, totals, classifiers, at)
	if err != nil {
		return 0, fmt.Errorf("while storing the verdicts of session %s: %w", rows[0].SessionId, err)
	}
	return int(tag.RowsAffected()), nil
}

// classify gathers one session's evidence, classifies it and ranks what it
// found.
func (w *Writer) classify(ctx context.Context, db DB, sessionId string) (*triage.Evidence, *triage.Report,
	*rca.Ranking, []observe.Anomaly, error) {
	ev, err := w.Classifier.Gather(ctx, db, sessionId, w.Baseline)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	report := w.Classifier.Classify(ev)

	var anomalies []observe.Anomaly
	if ev.Extent != nil && ev.Extent.Anomalies {
		if anomalies, err = observe.ReadAnomalies(ctx, db, sessionId); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	ranking := w.Ranker.Rank(&rca.Input{Report: report, Evidence: ev, Anomalies: anomalies})
	if err := ranking.Validate(); err != nil {
		// The floor cannot produce an invalid ranking, so this is a guard on a
		// contract rather than a branch anybody expects to take — and it is here
		// rather than nowhere because the alternative is discovering it as a
		// CHECK violation halfway through writing an incident's children.
		return nil, nil, nil, nil, fmt.Errorf("the ranker produced a ranking that does not validate, so nothing was written: %w", err)
	}
	return ev, report, ranking, anomalies, nil
}

// reportDry sets the status a dry run reports an incident would be left at,
// and remembers it, so a feed condition's later deliveries join it; a run
// condition's later runs do by reportDryRun.
func (w *Writer) reportDry(written *IncidentWritten) {
	written.Status = audit.IncidentTriaged
	if written.Hypotheses > 0 {
		written.Status = audit.IncidentDiagnosed
	}
	if w.dryRaised == nil {
		w.dryRaised = map[string]bool{}
	}
	w.dryRaised[written.IncidentId] = true
}

// reportDryRun is reportDry for an incident at a run locus, on the run the
// header is of, which a later run of its condition finds as a stored one's
// (overlayDry). One on a session with no live run header carries no key and is
// found by none.
func (w *Writer) reportDryRun(written *IncidentWritten, h *triage.RunHeader) {
	w.reportDry(written)
	if h == nil || h.Deleted() {
		return
	}
	w.dryRunIncidents = append(w.dryRunIncidents, dryRunIncident{
		key: runcondition.KeyOf(h, written.Locus, written.ErrorCode),
		incident: runcondition.Incident{IncidentId: written.IncidentId, SessionId: written.SessionId,
			Status: written.Status, Position: h.StartTime},
	})
}

// placeFeedFinding decides where a present finding at a delivery locus is
// written, by its feed condition (feedcondition.Resolve), and reports true when
// it is to be written on this session, with the condition and the previous
// incident appended to its basis. Otherwise it records the join (join),
// having first raised the condition's incident on its first delivery when the
// condition had none (R in Written), and reports false.
//
// **A join is recorded and never read back** (recordJoin): which incident a
// delivery belongs to is derived from the database on every read, so a second
// pass derives the same join and writes nothing. **Nothing is retracted
// either**: an incident already on a later delivery of the condition, as a day's
// burst was raised on its last delivery before conditions, is the one the others
// join.
//
// **The incident it writes carries its feed and position** (feedKeyOf), the
// second return when it reports true, so the condition finds it after the
// delivery it is written on is deleted.
func (w *Writer) placeFeedFinding(ctx context.Context, db DB, f *triage.Finding, severity, modelVersion string,
	out *SessionResult) (bool, *incidentKey, error) {
	p, _, err := feedcondition.ResolveSession(ctx, db, f.SessionId, f.Locus)
	if err != nil {
		return false, nil, err
	}
	switch p.Kind {
	case feedcondition.AlreadyRaised:
		out.AlreadyRaised = append(out.AlreadyRaised, fmt.Sprintf("%s (%s)", f.Locus, p.Target.IncidentId))
		return false, nil, nil
	case feedcondition.Join:
		w.join(ctx, db, out, f.Locus, p.Target.IncidentId, f, feedFindingDate(&p))
		return false, nil, nil
	case feedcondition.RaiseAnchor:
		id := IncidentIdFor(p.Anchor, f.Locus)
		if w.DryRun && w.dryRaised[id] {
			w.join(ctx, db, out, f.Locus, id, f, feedFindingDate(&p))
			return false, nil, nil
		}
		raised, err := w.raiseAnchor(ctx, db, &p, severity, modelVersion)
		if err != nil {
			return false, nil, err
		}
		if raised == nil {
			// The first delivery's finding does not hold when it is classified,
			// which a condition read from its anomalies cannot produce; written
			// here rather than lost.
			f.Basis += fmt.Sprintf(". It belongs to %s, whose first delivery, session %s, did not classify as "+
				"present at this locus when read, so the incident is written here", p.Condition.Describe(), p.Anchor)
			return true, feedKeyOf(&p, f.SessionId), nil
		}
		if raised.Status != "" {
			out.Written = append(out.Written, *raised)
		}
		w.join(ctx, db, out, f.Locus, id, f, feedFindingDate(&p))
		return false, nil, nil
	}
	if w.DryRun && w.dryRaised[IncidentIdFor(f.SessionId, f.Locus)] {
		out.AlreadyRaised = append(out.AlreadyRaised, fmt.Sprintf("%s (%s, reported by this dry run)", f.Locus,
			IncidentIdFor(f.SessionId, f.Locus)))
		return false, nil, nil
	}
	f.Basis += p.Basis()
	return true, feedKeyOf(&p, f.SessionId), nil
}

// raiseAnchor writes a feed condition's incident on its first delivery, which
// no run has raised yet, when a later delivery of the condition is triaged:
// the first delivery is classified, and only its finding at the condition's
// locus is written, under its deterministic id and ON CONFLICT DO NOTHING. It
// returns nil when that finding does not hold.
//
// **This is what makes a condition's incident independent of a run's
// window**: a run that selects only a condition's latest delivery still raises
// the condition's incident where it belongs, and a run that later selects the
// first delivery finds it already raised.
func (w *Writer) raiseAnchor(ctx context.Context, db DB, p *feedcondition.Placement, severity,
	modelVersion string) (*IncidentWritten, error) {
	_, report, ranking, _, err := w.classify(ctx, db, p.Anchor)
	if err != nil {
		return nil, err
	}
	var af *triage.Finding
	for i := range report.Findings {
		if report.Findings[i].Locus == p.Locus && report.Findings[i].Fired() {
			af = &report.Findings[i]
		}
	}
	if af == nil {
		return nil, nil
	}
	af.Basis += p.Basis() + fmt.Sprintf(". It was raised when session %s, a later delivery of the condition, "+
		"was triaged", p.SessionId)
	if err := af.Validate(); err != nil {
		return nil, fmt.Errorf("the classifier produced a finding that does not validate, so it was not written: %w", err)
	}
	var hyps []rca.Hypothesis
	for _, h := range ranking.Hypotheses {
		if h.Locus == p.Locus {
			hyps = append(hyps, h)
		}
	}
	written := &IncidentWritten{
		IncidentId: IncidentIdFor(p.Anchor, p.Locus),
		SessionId:  p.Anchor,
		Locus:      p.Locus,
		Status:     audit.IncidentDetected,
		Hypotheses: len(hyps),
	}
	if w.DryRun {
		w.reportDry(written)
		return written, nil
	}
	if err := w.writeIncident(ctx, db, af, hyps, ranking, severity, modelVersion, feedKeyOf(p, p.Anchor),
		written); err != nil {
		return nil, err
	}
	return written, nil
}

// writeOne inserts the incident at `detected`, moves it to `triaged` with the
// finding's own basis as the rationale, and — where the ranker produced
// hypotheses for the locus — writes them and moves it to `diagnosed` with the
// ranking's basis.
//
// # Where the ranking's basis goes
//
// jetsapi.hypothesis has eight columns and **neither a basis nor a locus is one
// of them**, which an assessment graded as *met for what the ranker emits and not
// surviving the write*. Two of the three losses are repaired here and the third
// is not:
//
//   - **The locus survives by construction of the write.** One incident per
//     (session, locus) and each hypothesis written under the incident of its own
//     locus means jetsapi.incident.incident_locus *is* the hypothesis's locus,
//     recovered by the join HypothesesFor already makes.
//   - **The ranking's basis survives in the transition record.** rca's
//     Ranking.Basis says which loci fired, which produced no hypothesis and why,
//     which could not be evaluated, which classes can never be emitted and how
//     many anomalies were read — and incident_event.transition_rationale is
//     documented as *why, in the actor's words*, which is exactly what that
//     string is. The ranking's basis is what must be kept, and
//     after this it is in the database.
//   - **The locus and the basis are also columns**, decided by the
//     user on 2026-09-04 while this task was running and applied before the first
//     row was written rather than as a migration afterwards. `hypothesis_locus`
//     carries the triage verdict against the same CHECK `incident_locus` uses;
//     `basis` carries the two evidence counts and the gate table's evidenceability tier, as
//     numbers, because a count can be checked against the arrays beside it and a
//     sentence cannot.
//   - **What still does not survive is the per-hypothesis basis *prose* and the
//     session-wide rank**: ranks are renumbered dense within the incident because
//     the model nests hypotheses inside one, so *ranked 4 of 13 across the session*
//     is gone. The counts are what the sentence was computed from, so the
//     arithmetic survives and the wording does not.
func (w *Writer) writeOne(ctx context.Context, db DB, f *triage.Finding, hyps []rca.Hypothesis,
	ranking *rca.Ranking, severity, modelVersion string, written *IncidentWritten) error {
	return w.writeIncident(ctx, db, f, hyps, ranking, severity, modelVersion, nil, written)
}

// writeIncident is writeOne for an incident that carries its condition's key
// and position (incidentKey); nil writes none, as every incident was written
// before conditions carried keys.
func (w *Writer) writeIncident(ctx context.Context, db DB, f *triage.Finding, hyps []rca.Hypothesis,
	ranking *rca.Ranking, severity, modelVersion string, key *incidentKey, written *IncidentWritten) error {

	detectedAt := w.now()
	confounders := f.Confounders
	if confounders == nil {
		confounders = []string{}
	}
	// A run-locus incident carries its code and its run condition's key and
	// position, its main input source among them; a delivery-locus incident
	// its feed and position. The columns of the other kind are NULL, and all
	// of them are when key is nil.
	var code, client, process, feed, srcClient, srcOrg, srcObjectType *string
	var start *time.Time
	if key != nil {
		if key.Code != "" {
			code = &key.Code
		}
		switch {
		case key.Start == nil:
		case key.Feed != "":
			feed, start = &key.Feed, key.Start
		default:
			client, process, start = &key.Client, &key.Process, key.Start
			srcClient, srcOrg, srcObjectType = &key.Source.Client, &key.Source.Org, &key.Source.ObjectType
		}
	}
	tag, err := db.Exec(ctx,
		`INSERT INTO jetsapi.incident (
		   incident_id, incident_session_id, incident_run_ref, incident_detected_at,
		   incident_locus, classification, severity, status,
		   incident_step_ref, incident_shard_ref, incident_confounders, incident_model_version,
		   incident_error_code, incident_client, incident_process_name, incident_anchor_start_time,
		   incident_feed, incident_source_client, incident_source_org, incident_source_object_type)
		 VALUES ($1, $2, NULL, $3, $4, NULL, $5, $6, NULLIF($7, ''), $8, $9, $10, $11, $12, $13, $14, $15,
		         $16, $17, $18)
		 ON CONFLICT (incident_id) DO NOTHING`,
		written.IncidentId, f.SessionId, detectedAt,
		f.Locus, severity, audit.IncidentDetected,
		f.StepRef, f.ShardRef, confounders, modelVersion,
		code, client, process, start, feed, srcClient, srcOrg, srcObjectType)
	if err != nil {
		return fmt.Errorf("while raising incident %s: %w", written.IncidentId, err)
	}
	if tag.RowsAffected() == 0 {
		// A concurrent writer got there first. The id is deterministic per
		// (session, locus) precisely so this is a no-op rather than a duplicate,
		// and this writer's rule — add, never retract — makes leaving the other
		// writer's row alone the correct outcome rather than a compromise.
		written.Status = ""
		return nil
	}

	// **classification is deliberately left NULL, and this is the one decision
	// in the write path that could have gone the other way.** The ranker's
	// top-ranked hypothesis names a class in the imported ten, and promoting it
	// to the incident's own classification would fill the screen's *Cause*
	// column for every incident. It is refused: the gate's finding is that the record
	// evidences a locus and never a cause, the column is optional so a
	// deterministic step need not invent one, and a floor whose confidence is a
	// ratio of counted evidence items is not a settled verdict. Thirteen
	// ranked claims, each with its own case against it, would become one asserted
	// claim with none — which deletes exactly the calibration
	// contradicting_evidence exists for. What sets classification is a human
	// `reclassified` transition, which is the supervision design's instrument and carries
	// who said so.

	if err := w.moveTo(ctx, db, written, audit.IncidentDetected, audit.IncidentTriaged,
		detectedAt, f.Basis); err != nil {
		return err
	}
	if len(hyps) == 0 {
		return nil
	}
	for i := range hyps {
		h := hyps[i]
		h.IncidentRef = written.IncidentId
		h.HypothesisId = HypothesisIdFor(written.IncidentId, h.CauseCategory)
		// Dense within the incident: the model nests hypotheses inside one, so a
		// rank is a position among *this incident's* claims.
		h.Rank = i + 1
		if err := h.Validate(); err != nil {
			return fmt.Errorf("the ranker produced a hypothesis that does not validate, so incident %s has none: %w",
				written.IncidentId, err)
		}
		if err := insertHypothesis(ctx, db, &h); err != nil {
			return err
		}
	}
	return w.moveTo(ctx, db, written, audit.IncidentTriaged, audit.IncidentDiagnosed,
		detectedAt.Add(time.Millisecond), ranking.Basis)
}

// moveTo is the ceiling, as a function every status change goes through.
//
// **The guard is here rather than in the caller** for the reason
// RecordIncidentTransition puts its own guard inside the write: a rule enforced
// by every caller remembering it is a rule that holds until the next caller.
func (w *Writer) moveTo(ctx context.Context, db DB, written *IncidentWritten,
	from, to string, at time.Time, rationale string) error {

	if !IsShadowStatus(to) {
		return &ErrWouldAct{IncidentRef: written.IncidentId, ToStatus: to}
	}
	t := &audit.IncidentTransition{
		IncidentEventId: fmt.Sprintf("ie_%s_%s", written.IncidentId, to),
		IncidentRef:     written.IncidentId,
		FromStatus:      from,
		ToStatus:        to,
		Actor:           w.Actor,
		ActorKind:       audit.ActorAgent,
		TransitionedAt:  at,
		Rationale:       rationale,
	}
	seq, err := audit.RecordIncidentTransition(ctx, db, t)
	if err != nil {
		return fmt.Errorf("while moving incident %s from %s to %s: %w", written.IncidentId, from, to, err)
	}
	written.Status = to
	written.ChainSeq = seq
	return nil
}

const insertHypothesisSQL = `INSERT INTO jetsapi.hypothesis (
    hypothesis_id, hypothesis_incident_ref, cause, cause_category,
    confidence, rank, supporting_evidence, contradicting_evidence,
    hypothesis_locus, basis)
  VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, $8, $9, $10)
  ON CONFLICT (hypothesis_id) DO NOTHING`

func insertHypothesis(ctx context.Context, db DB, h *rca.Hypothesis) error {
	// **nil and empty are different on both columns and the difference has to
	// survive the marshal.** Validate has already refused a nil contradicting
	// slice; this makes the empty one serialise as `[]` rather than as `null`,
	// which is what the column's NOT NULL means and what a screen renders as
	// *the ranker found nothing against this* rather than as a blank.
	supporting, err := marshalEvidence(h.SupportingEvidence)
	if err != nil {
		return fmt.Errorf("hypothesis %s: supporting_evidence: %w", h.HypothesisId, err)
	}
	contradicting, err := marshalEvidence(h.ContradictingEvidence)
	if err != nil {
		return fmt.Errorf("hypothesis %s: contradicting_evidence: %w", h.HypothesisId, err)
	}
	// The basis, as counts. **The two numbers are taken from the slices
	// that are being written in the same statement**, not from anything the
	// ranker reported about them, so the column cannot disagree with the arrays
	// it describes — which is the whole of what makes a count checkable where a
	// sentence is not. The tier is read from the gate's table by cause class at
	// the hypothesis's own locus, which is the grade it was ranked by, and a
	// hypothesis naming no class gets `none`, the tier that ranks last.
	basis, err := json.Marshal(audit.HypothesisBasis{
		SupportingCount:    len(h.SupportingEvidence),
		ContradictingCount: len(h.ContradictingEvidence),
		Evidenceability:    string(rca.EvidenceabilityAt(h.CauseCategory, h.Locus)),
	})
	if err != nil {
		return fmt.Errorf("hypothesis %s: basis: %w", h.HypothesisId, err)
	}
	if _, err := db.Exec(ctx, insertHypothesisSQL,
		h.HypothesisId, h.IncidentRef, h.Cause, h.CauseCategory,
		h.Confidence, h.Rank, supporting, contradicting,
		h.Locus, basis); err != nil {
		return fmt.Errorf("while writing hypothesis %s: %w", h.HypothesisId, err)
	}
	return nil
}

// marshalEvidence renders one side of a hypothesis's case as the jsonb the
// column holds.
//
// **It converts to audit.Evidence rather than marshalling rca.Evidence, and
// that is a defect avoided rather than a tidiness.** The two types are the same
// three fields in two packages — the ranker's and the reader's — and only the
// reader's carries the wire contract: `statement`, `source`, `source_ref`.
// rca.Evidence has no struct tags at all, so marshalling it directly writes
// `Statement`, `Source` and `SourceRef`. encoding/json matches the first two back
// case-insensitively and **silently drops the third**, because `SourceRef` and
// `source_ref` differ by a character that case folding does not reach. The
// column would hold evidence whose reference into the record was gone, the
// screen would render a statement with no source ref, and every layer would
// report success. TestEvidenceSurvivesTheRoundTripByItsWireNames is the negative
// control, and it fails when this conversion is removed.
//
// A nil slice becomes `[]`, never `null`: the column is NOT NULL and audit's
// decode turns an empty array back into an empty slice, so the round trip
// preserves *asked, and there are none*.
func marshalEvidence(items []rca.Evidence) ([]byte, error) {
	out := make([]audit.Evidence, 0, len(items))
	for _, e := range items {
		out = append(out, audit.Evidence{
			Statement: e.Statement, Source: e.Source, SourceRef: e.SourceRef,
		})
	}
	return json.Marshal(out)
}

// raised is the incidents a session already has, by locus and error code.
type raised map[string]string

func raisedKey(locus, code string) string { return locus + "\x00" + code }

// has returns the incident the session already has at a locus and code. A
// per-record incident written before codes (no code) stands for every code of
// its session, so a replay writes nothing beside it.
func (r raised) has(locus, code string) (string, bool) {
	if id, ok := r[raisedKey(locus, code)]; ok {
		return id, true
	}
	if locus == triage.LocusPerRecordFailuresReported && code != "" {
		id, ok := r[raisedKey(locus, "")]
		return id, ok
	}
	return "", false
}

// raisedLoci returns the (locus, code) pairs this session already has an
// incident for. It is what makes a second run over a session add rather than
// duplicate.
func raisedLoci(ctx context.Context, db DB, sessionId string) (raised, error) {
	rows, err := db.Query(ctx,
		`SELECT incident_locus, coalesce(incident_error_code, ''), incident_id FROM jetsapi.incident
		  WHERE incident_session_id = $1`,
		sessionId)
	if err != nil {
		return nil, fmt.Errorf("while reading the incidents already raised for session %s: %w", sessionId, err)
	}
	defer rows.Close()
	out := raised{}
	for rows.Next() {
		var locus, code, id string
		if err := rows.Scan(&locus, &code, &id); err != nil {
			return nil, fmt.Errorf("while scanning a raised locus: %w", err)
		}
		out[raisedKey(locus, code)] = id
	}
	return out, rows.Err()
}

// RecentSessions returns the run headers that started within the window, newest
// first, as session ids. Newest first is for the limit, which keeps the newest;
// it is not the order runs are triaged in (RunSessions).
//
// **It selects on the header rather than on the worker rows**, which is a choice
// with a consequence: locus `run_not_started` is a terminal header with no worker
// row at all, so a selector keyed on worker rows could never reach the one run
// shape the first locus exists for. The cost is that a header whose worker rows
// have been purged is selected too, which is the partial-purge ambiguity — and the
// classifier answers `not_evaluable` there rather than `present`, so the cost is
// a wasted read rather than a wrong incident.
//
// **It leaves out triage.SentinelSession**, the shared session a workspace's
// custom Lambdas wrote their failures under before a job's failure had a
// session of its own: one session id on many headers, which triage cannot read
// one failure at a time. SentinelHeaders counts what it left out.
//
// It reads the live table rather than pipeline_execution_history on purpose: a
// run whose session was deleted has lost the record every run locus reads, so
// selecting it would cost a read and return nine not-evaluable findings.
func RecentSessions(ctx context.Context, db DB, since time.Time, client, process string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = defaultLimit
	}
	rows, err := db.Query(ctx,
		`SELECT session_id `+recentRunsFrom+`
		  ORDER BY start_time DESC, key DESC
		  LIMIT $5`, since, client, process, triage.SentinelSession, limit)
	if err != nil {
		return nil, fmt.Errorf("while listing recent sessions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, fmt.Errorf("while scanning a session id: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// defaultLimit is the limit of a selection given none.
const defaultLimit = 200

// recentRunsFrom and recentFeedAnomaliesFrom are what RecentSessions and
// RecentFeedSessions select from, shared with the counts of what their limit
// left out.
const recentRunsFrom = `FROM jetsapi.pipeline_execution_status
		  WHERE start_time >= $1
		    AND ($2 = '' OR client = $2)
		    AND ($3 = '' OR process_name = $3)
		    AND session_id <> $4`

const recentFeedAnomaliesFrom = `FROM jetsapi.anomaly a
		  WHERE a.anomaly_subject_type = 'feed'
		    AND a.detected_at >= $1
		    AND ($2 = '' OR EXISTS (SELECT 1 FROM jetsapi.source_config sc
		                             WHERE sc.table_name = a.anomaly_subject_ref AND sc.client = $2))`

// leftOut returns how many more rows than selected stmt counts. A selection
// shorter than its limit left nothing out, and is not counted.
func leftOut(ctx context.Context, db DB, selected, limit int, stmt string, args ...any) (int, error) {
	if limit <= 0 {
		limit = defaultLimit
	}
	if selected < limit {
		return 0, nil
	}
	var n int
	if err := db.QueryRow(ctx, stmt, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("while counting the sessions past the limit of %d: %w", limit, err)
	}
	return max(n-selected, 0), nil
}

// SentinelHeaders counts the run headers on triage.SentinelSession that
// RecentSessions, with the same window and filters, leaves out.
func SentinelHeaders(ctx context.Context, db DB, since time.Time, client, process string) (int, error) {
	var n int
	if err := db.QueryRow(ctx,
		`SELECT count(*) FROM jetsapi.pipeline_execution_status
		  WHERE start_time >= $1
		    AND ($2 = '' OR client = $2)
		    AND ($3 = '' OR process_name = $3)
		    AND session_id = $4`, since, client, process, triage.SentinelSession).Scan(&n); err != nil {
		return 0, fmt.Errorf("while counting the headers on the shared session %s: %w", triage.SentinelSession, err)
	}
	return n, nil
}

// RecentFeedSessions returns the sessions carrying a feed anomaly detected
// within the window, newest first.
//
// **A feed finding hangs on a registration session, and RecentSessions cannot
// see one.** That selector reads run headers, and a registration session may
// have no run: a delivery that departs from its profile is judged on its
// registration and its claims, and an overdue feed's finding hangs on the
// session of its last delivery, the one after which nothing came. So the
// sessions the delivery loci are evaluated on are selected from the anomaly
// table, by the subject the feed detectors write.
//
// **The client filter is the feed's, from its source configuration**, never
// the client a delivery was registered under, because some deliveries are
// registered under a client that owns no feed. A feed anomaly whose table no
// source_config row names matches no client filter, and is selected when no
// filter is set.
func RecentFeedSessions(ctx context.Context, db DB, since time.Time, client string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = defaultLimit
	}
	rows, err := db.Query(ctx,
		`SELECT a.anomaly_session_id `+recentFeedAnomaliesFrom+`
		  GROUP BY a.anomaly_session_id
		  ORDER BY max(a.detected_at) DESC, a.anomaly_session_id DESC
		  LIMIT $3`, since, client, limit)
	if err != nil {
		return nil, fmt.Errorf("while listing the sessions carrying feed anomalies: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, fmt.Errorf("while scanning a session id: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Selection is the sessions a shadow triage run classifies, and where each
// came from.
type Selection struct {
	Runs     []string // runs that started in the window
	Feeds    []string // sessions carrying a feed anomaly detected in the window
	Sessions []string // both, each once (MergeSessions)
	// FeedsSkipped says why no feed session was selected, or is "".
	FeedsSkipped string
	// Sentinel counts the run headers in the window on
	// triage.SentinelSession, which no run selection includes
	// (SentinelHeaders).
	Sentinel int
	// RunsLeftOut and FeedsLeftOut count the runs and the feed sessions in the
	// window past the limit, the oldest. **Nothing triages them later unless a
	// longer window or a higher limit does**: a daily run's window reaches back
	// hours past the one before, not a day.
	RunsLeftOut, FeedsLeftOut int
}

// ErrFeedsOnlyWithProcess: a delivery belongs to no process, so a feeds-only
// selection restricted to one selects nothing, and is refused rather than
// returning an empty list that reads as a quiet window.
var ErrFeedsOnlyWithProcess = errors.New("feeds only selects the sessions of feed anomalies, which belong " +
	"to no process, so it cannot be combined with a process")

// ErrFeedsOnlyWithoutAnomalies: there is no anomaly table to select from.
var ErrFeedsOnlyWithoutAnomalies = errors.New("feeds only selects from jetsapi.anomaly, which is absent " +
	"from this database; `update_db -migrateDb` is what installs it")

// SelectSessions selects the sessions a shadow triage run classifies: the runs
// that started since from (RecentSessions) and the sessions carrying a feed
// anomaly detected since then (RecentFeedSessions), at most limit of each.
// anomalies says whether jetsapi.anomaly exists.
//
// **feedsOnly selects the feed sessions alone**, for a backfill of the feed
// checks: their findings are dated at the first daily run that would have
// seen them, so raising them takes a window reaching back months, and the
// same window would otherwise classify every run in it, raising run incidents
// for runs no daily triage ever read. With feedsOnly no run is selected.
//
// Without it, a process restricts the runs and leaves the feed sessions out,
// because a delivery belongs to no process, and the absence of the anomaly
// table leaves them out too; FeedsSkipped says which.
func SelectSessions(ctx context.Context, db DB, from time.Time, client, process string, limit int,
	feedsOnly, anomalies bool) (Selection, error) {
	var sel Selection
	var err error
	if feedsOnly {
		switch {
		case process != "":
			return sel, ErrFeedsOnlyWithProcess
		case !anomalies:
			return sel, ErrFeedsOnlyWithoutAnomalies
		}
	} else {
		if sel.Runs, err = RecentSessions(ctx, db, from, client, process, limit); err != nil {
			return sel, err
		}
		if sel.RunsLeftOut, err = leftOut(ctx, db, len(sel.Runs), limit,
			`SELECT count(*) `+recentRunsFrom, from, client, process, triage.SentinelSession); err != nil {
			return sel, err
		}
		if sel.Sentinel, err = SentinelHeaders(ctx, db, from, client, process); err != nil {
			return sel, err
		}
	}
	switch {
	case process != "":
		sel.FeedsSkipped = "-process is set, so sessions selected for their feed anomalies are not classified"
	case !anomalies:
		sel.FeedsSkipped = "jetsapi.anomaly is absent, so no session is selected for its feed anomalies"
	default:
		if sel.Feeds, err = RecentFeedSessions(ctx, db, from, client, limit); err != nil {
			return sel, err
		}
		if sel.FeedsLeftOut, err = leftOut(ctx, db, len(sel.Feeds), limit,
			`SELECT count(DISTINCT a.anomaly_session_id) `+recentFeedAnomaliesFrom, from, client); err != nil {
			return sel, err
		}
	}
	sel.Sessions = MergeSessions(sel.Runs, sel.Feeds)
	return sel, nil
}

// MergeSessions returns the run sessions followed by the feed sessions not
// already among them, each once. A session that is both a run and a delivery
// is classified once, for all eleven loci.
func MergeSessions(runs, feeds []string) []string {
	out := make([]string, 0, len(runs)+len(feeds))
	seen := map[string]bool{}
	for _, s := range append(slices.Clone(runs), feeds...) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// IncidentIdFor is the deterministic key of one (session, locus).
//
// **Deterministic rather than minted**, so that idempotence is a primary-key
// property instead of a read-then-write race: two shadow runs over one session,
// concurrent or not, produce one incident per locus. It is legible rather than a
// hash because it is the identifier an operator quotes back at you out of a
// governance record.
func IncidentIdFor(sessionId, locus string) string {
	return fmt.Sprintf("inc_%s_%s", sessionId, locus)
}

// IncidentIdForCode is the deterministic key of one (session, locus, error
// code): IncidentIdFor at a locus with no code, and at
// per_record_failures_reported IncidentIdFor followed by the code's slug
// (errorcode.Slug), so two codes on one run are two incidents and the id stays
// legible. The workspace compile refuses two codes with one slug, and
// JetStore's fixed codes have constant slugs.
func IncidentIdForCode(sessionId, locus, code string) string {
	if code == "" {
		return IncidentIdFor(sessionId, locus)
	}
	slug := errorcode.Slug(code)
	if slug == "" {
		slug = "code"
	}
	return IncidentIdFor(sessionId, locus) + "_" + slug
}

// HypothesisIdFor is the deterministic key of one (incident, cause class). The
// ranker emits at most one hypothesis per pair by construction (rca.ClassesFor),
// so this is unique without a counter — and it is stable across generations,
// where a rank is not.
func HypothesisIdFor(incidentId, causeCategory string) string {
	return fmt.Sprintf("hyp_%s_%s", incidentId, causeCategory)
}
