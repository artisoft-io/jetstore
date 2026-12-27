// Package feedsummary renders the summary of a feed incident: which feed, what
// departed from what declaration and when, the ranked readings, and the
// declaration's author and age as the case against every reading.
//
// # The render is the product
//
// The summary is rendered by jets/agentic/template from a document this
// package embeds (feed_incident_summary.json), so every word is configuration
// and the render cannot fail once the document compiles. A model arm drafts
// the same summary from the same input and is counted against it (Count); a
// rendered template has been measured correct where a model's draft misstated
// the fact set, so the template is what a person reads and the model's draft
// is an experiment that is shown to nobody.
//
// # Rendered at read time
//
// Nothing is stored. Summarise reads the incident's anomalies, the feed's
// source configuration and profile, and the feed's condition at the locus with
// the incidents and verdicts on it, and renders. A summary therefore says what the record says now: a profile
// edited after the incident is the profile the summary names, which is the
// same profile the hypotheses' case against was written from only if nobody
// has edited it since. The incident's own evidence keeps what was true then.
//
// # Aggregates only
//
// The input type has no field that can carry a row of a delivery (see Input),
// and the model arm's prompt is the render's document and nothing else, so a
// member-level value has no path into either.
//
// # A condition is one incident
//
// A feed that sends the same faulty delivery every week is one fault that
// persists: shadow triage raises one incident for the feed's consecutive
// deliveries with a finding at one locus, a condition, on its first delivery,
// and the later deliveries join it (triage's feed_condition.go). The summary
// says how many deliveries the incident holds, from when to when, whether the
// condition is still open or how it ended, and the incident before it at the
// locus with its verdict.
//
// **It reads the condition through jets/agentic/feedcondition, the resolver
// the writer places a finding with**, not a reading of its own: which incident
// each delivery of the condition belongs to is feedcondition's Resolve, so the
// summary and the writer cannot disagree about it. And it reads the previous
// incident and its verdict when the summary is read, not from the incident's
// basis, which records only what was known when the incident was raised: a
// backfill triaged newest first raises a later condition before the one before
// it, whose incident the summary then names once it exists. Reading the summary
// changes nothing.
//
// # When the incident's own delivery is deleted
//
// A delivery deleted with its session takes its findings with it, and the
// incident still stands for its condition's other deliveries. The findings are
// then read from the earliest of them, and the summary, the model arm's prompt
// and the counter's facts say which delivery that is (Input.FindingsOf). The
// readings stay the incident's own, ranked when it was raised.
//
// # The findings of several deliveries
//
// The findings paragraph describes the delivery the incident is written on.
// For an incident holding several, the paragraph after it gives the range each
// measurement took across them (MeasureRange) and how many carry it, from the
// values already stored on their anomalies: a condition repeating one fault
// and one drifting read alike without it. The deliveries and their findings are
// those feedcondition places in the incident, so a delivery that belongs to
// another incident is not counted. The counter checks each range and its count
// (CatRange).
package feedsummary
