package compute_pipes

import (
	"database/sql"
	"log"
	"slices"
	"strings"
)

// Per-record refusal. A rule types an entity jets:Rejected, and may give it a
// reason with jets:rejection_reason (jets/workspace_assets/data_model/jets_model.jr).
// Extraction then writes the entity to no output channel, inside another entity's
// json or toon column included, and reports it as one error of the session: a
// process_errors row up to max_error_count, one more in errors_count and one in
// rejected_records_count, however many output channels would have taken it.
//
// An entity extraction leaves out anyway, one of a look-back period or an injected
// one, is not reported. The session has not failed: on_error does not apply.

// rejectedMessage is the head of a rejection's message. The reason follows it,
// after ": ". jets/errorcode has its code (CodeEntityRejected); keep the two in step.
const rejectedMessage = "entity rejected by a rule"

// findRejections collects the entities of the session its rules rejected, before
// the session is extracted. It is one lookup, by type, that ends at once when the
// session has none, and extraction is then as it was.
func (ctx *JrPoolWorker) findRejections(rdfSession JetRdfSession) {
	ctx.rejected = nil
	jr := rdfSession.JetResources()
	if jr == nil || jr.Jets__rejected == nil {
		return
	}
	itor := rdfSession.FindSPO(nil, jr.Rdf__type, jr.Jets__rejected)
	if itor == nil {
		return
	}
	defer itor.Release()
	for !itor.IsEnd() {
		if ctx.rejected == nil {
			ctx.rejected = make(map[any]bool)
		}
		ctx.rejected[entityId(itor.GetSubject())] = false
		itor.Next()
	}
}

// entityId identifies an entity within its session: its node's identity key, or
// its resource name when the node has none.
func entityId(subject RdfNode) any {
	if k := nodeKey(subject); k != nil {
		return k
	}
	return subject.String()
}

// isRejected says whether a rule rejected subject, which is about to be written to
// an output channel, and reports the rejection the first time.
func (ctx *JrPoolWorker) isRejected(rdfSession JetRdfSession, subject RdfNode) bool {
	if len(ctx.rejected) == 0 {
		return false
	}
	id := entityId(subject)
	reported, rejected := ctx.rejected[id]
	if rejected && !reported {
		ctx.rejected[id] = true
		ctx.reportRejection(rdfSession, subject)
	}
	return rejected
}

// rejectedFilter is isRejected for the entities inside another's json or toon
// column, nil when the session has none.
func (ctx *JrPoolWorker) rejectedFilter(rdfSession JetRdfSession) func(RdfNode) bool {
	if len(ctx.rejected) == 0 {
		return nil
	}
	return func(entity RdfNode) bool { return ctx.isRejected(rdfSession, entity) }
}

// reportRejection reports one rejected entity: to the log, and to the error channel
// up to max_error_count, with the entity's key in row_jets_key.
func (ctx *JrPoolWorker) reportRejection(rdfSession JetRdfSession, subject RdfNode) {
	ctx.countError()
	ctx.builderContext.countRejectedRecord()
	switch {
	case ctx.errorCount <= ctx.config.MaxErrorCount:
		key := subjectJetsKey(rdfSession, subject)
		msg := rejectedMessage
		if reason := rejectionReason(rdfSession, subject); reason != "" {
			msg += ": " + reason
		}
		log.Printf("jetrules: %s, jets:key %s", msg, key)
		if ctx.errorOutputCh != nil {
			peRow := ctx.newProcessError()
			peRow.RowJetsKey = sql.NullString{String: key, Valid: true}
			peRow.ErrorMessage = msg
			peRow.write2Chan(ctx.errorOutputCh, ctx.done)
		}
	case ctx.errorCount == ctx.config.MaxErrorCount+1:
		log.Printf("jetrules: reached max_error_count (%d), stop reporting errors", ctx.config.MaxErrorCount)
	}
}

// rejectionReason is subject's jets:rejection_reason, "" when no rule gave one.
// Several reasons, from several rules, are sorted and joined with "; ".
func rejectionReason(rdfSession JetRdfSession, subject RdfNode) string {
	itor := rdfSession.FindSP(subject, rdfSession.JetResources().Jets__rejection_reason)
	if itor == nil {
		return ""
	}
	defer itor.Release()
	var reasons []string
	for !itor.IsEnd() {
		if reason := strings.TrimSpace(inferToString(GetRdfNodeValue(itor.GetObject()))); reason != "" {
			reasons = append(reasons, reason)
		}
		itor.Next()
	}
	slices.Sort(reasons)
	return strings.Join(reasons, "; ")
}
