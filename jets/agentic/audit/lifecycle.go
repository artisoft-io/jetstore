package audit

import "sort"

// The ChangeProposal approval lifecycle — which transitions
// a decision screen may offer, and which the server will accept.
//
// **The primitive came first and deliberately left the policy out.**
// RecordApproval guards on the expected from_state, so two approvers cannot
// both decide, and it constrains both ends against the nine-value vocabulary
// through the table's CHECK. What it does not do is say which of the nine may
// follow which — from its point of view `draft -> deployed` is a legal write.
// That was right for the primitive: a record of decisions should not encode a workflow it
// was not asked about, and the guard it does carry is the one that makes the
// record trustworthy.
//
// **The decision screen is what needs the policy, because a screen has to offer something.** A
// decision UI presents a set of buttons, and the set has to come from somewhere.
// The two ways to get it wrong are both worth naming: offering all nine
// (nonsense, and it invites `rejected -> approved`), or hard-coding a set in the
// React app (`shell/capabilities.tsx` says it in as many words — a client-side
// check is presentation, and the server is the enforcement point). So the table
// lives here, the handler enforces it, and the screen *reads* it. One source,
// and the screen cannot offer what the server would refuse.
//
// # Where the graph comes from
//
// The design's *Lifecycle State Machines*, which draw the
// ChangeProposal machine explicitly and says of it: "Transitions are enforced
// deterministically. An agent may propose a transition; it cannot effect an
// illegal one." That sentence is this file. `superseded` being reachable from
// any non-terminal state is the design's own sentence too.
//
// **The diagram names four states the vocabulary does not have, and this is the
// one place that has to notice.** The design draws `drafted -> validated`, and
// continues past `deployed` to `verified -> closed`, with `deployed ->
// rolled_back -> drafted`. The model's ApprovalState vocabulary — the nine values in
// the CHECK, generated from `ApprovalState` in `model.py` — contains `draft`, and contains
// none of `verified`, `closed` or `rolled_back`. So:
//
//   - `drafted` is read as `draft`, a spelling difference and nothing more;
//   - the three states after `deployed` are **not modelled**, so `deployed` has
//     no successor here except `superseded`. That is a truncation of the design rather
//     than a decision taken against it, and it is why `deployed` is not in
//     Terminal below: the vocabulary simply runs out.
//
// Recorded as a finding rather than resolved here, because widening a
// controlled vocabulary is a model change and belongs with whoever owns the
// post-deployment phase, not with an approval screen.

// The nine ApprovalState values, mirroring ApprovalState in model.py and the CHECK
// constraint the DDL generates from it. Named constants because a transition
// table written in string literals is a typo away from a state that silently
// never matches.
const (
	StateDraft                    = "draft"
	StateValidated                = "validated"
	StateAgentReviewed            = "agent_reviewed"
	StateAwaitingHumanApproval    = "awaiting_human_approval"
	StateApproved                 = "approved"
	StateApprovedWithModification = "approved_with_modification"
	StateRejected                 = "rejected"
	StateSuperseded               = "superseded"
	StateDeployed                 = "deployed"
)

// ApprovalStates is the vocabulary, in the order the model lists it — which is also
// roughly lifecycle order, and is the order a screen should render a legend in.
var ApprovalStates = []string{
	StateDraft, StateValidated, StateAgentReviewed, StateAwaitingHumanApproval,
	StateApproved, StateApprovedWithModification, StateRejected,
	StateSuperseded, StateDeployed,
}

// terminal states have no outgoing transition at all. The design marks `rejected`
// terminal in the diagram itself; `superseded` is terminal because a superseded
// proposal is one another proposal replaced, and moving it afterwards would
// rewrite a decision rather than record one.
var terminal = map[string]bool{
	StateRejected:   true,
	StateSuperseded: true,
}

// Terminal reports whether a state admits no further decision.
func Terminal(state string) bool { return terminal[state] }

// forward is the design's ChangeProposal machine restricted to the modelled
// vocabulary. `superseded` is not listed on any row; Transitions adds it to
// every non-terminal state, which is the design's "reachable from any non-terminal
// state" rather than nine hand-copied entries that can drift apart.
var forward = map[string][]string{
	StateDraft:                    {StateValidated},
	StateValidated:                {StateAgentReviewed},
	StateAgentReviewed:            {StateAwaitingHumanApproval},
	StateAwaitingHumanApproval:    {StateApproved, StateApprovedWithModification, StateRejected},
	StateApproved:                 {StateDeployed},
	StateApprovedWithModification: {StateDeployed},
	// StateDeployed: the design continues to verified/closed/rolled_back, none of
	// which the vocabulary has. Superseded only, supplied below.
	StateDeployed: nil,
}

// runlessForward holds the edges a proposal no run produced has beyond the
// design's machine, and there is one: `draft -> rejected`.
//
// **The design's machine assumes an agent walks a draft to a person.** Its
// draft passes through validation and agent review before it reaches
// `awaiting_human_approval`, the one state a person rejects from. A proposal
// drafted from an incident has no agent run behind it, so nothing walks it,
// and without this edge a person who reads it and disagrees has to click it
// through two states that did not happen in order to say no. Rejecting it
// where it stands records what happened. The edge is not offered on a
// proposal a run produced: there the agent's review is still to come, and the
// design's order holds.
var runlessForward = map[string][]string{
	StateDraft: {StateRejected},
}

// KnownState reports whether a string is one of the nine. A proposal row cannot
// hold anything else — the CHECK sees to that — but a request body can, and a
// caller naming a state that does not exist should be told so rather than
// silently offered no transitions.
func KnownState(state string) bool {
	for _, s := range ApprovalStates {
		if s == state {
			return true
		}
	}
	return false
}

// Transitions returns the states a proposal in `from` may move to, sorted, or
// nil when it is terminal or unknown.
//
// The sort is not cosmetic: the result is rendered as a row of buttons and
// serialised into a response, and an unordered map range would reorder them
// between requests.
func Transitions(from string) []string {
	if !KnownState(from) || Terminal(from) {
		return nil
	}
	out := append([]string(nil), forward[from]...)
	out = append(out, StateSuperseded)
	sort.Strings(out)
	return out
}

// TransitionAllowed reports whether `from -> to` is one of the design's edges. This is
// the check the handler makes before calling RecordApproval; RecordApproval's
// own guard is a different question — whether the proposal is still in `from` —
// and both are needed.
func TransitionAllowed(from, to string) bool {
	for _, s := range Transitions(from) {
		if s == to {
			return true
		}
	}
	return false
}

// ProposalTransitions is Transitions for one proposal: the design's machine,
// plus runlessForward when the proposal is decided without a run
// (Proposal.DecidedWithoutRun). The screen and the handler both ask this, so
// neither can offer or accept an edge the other would not.
func ProposalTransitions(from string, decidedWithoutRun bool) []string {
	out := Transitions(from)
	if out == nil || !decidedWithoutRun {
		return out
	}
	out = append(out, runlessForward[from]...)
	sort.Strings(out)
	return out
}

// ProposalTransitionAllowed is TransitionAllowed for one proposal, under
// ProposalTransitions.
func ProposalTransitionAllowed(from, to string, decidedWithoutRun bool) bool {
	for _, s := range ProposalTransitions(from, decidedWithoutRun) {
		if s == to {
			return true
		}
	}
	return false
}
