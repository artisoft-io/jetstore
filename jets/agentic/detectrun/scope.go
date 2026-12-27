package detectrun

import "slices"

// Scope is what limited a feed_detect run to part of a deployment's feeds, as
// the run's summary records it. The table-data purge (jets/sessionpurge) reads
// it: a run releases the claims of a session only when it read them. A run
// nothing limited records no scope, and so does a run recorded before scopes
// were, which reads as one that read every feed. What limits a run in time, its
// as-of time, is not here: the summary records it for every run, and the purge
// reads it there (observe.FeedProcessSummary.AsOf).
type Scope struct {
	// Clients are the clients the run was limited to (-client), nil when it
	// read every client's feeds.
	Clients []string `json:"clients,omitempty"`
	// ProfilesFromFile are the table names of the feeds a file gave a profile
	// (-profiles), nil when none did. The run judged every other feed from its
	// stored profile, and these from the file's, which may name another claim
	// table than the stored one, or none.
	ProfilesFromFile []string `json:"profilesFromFile,omitempty"`
}

// Covers reports whether a run of the scope read client's feed tableName under
// its stored profile. Names are compared exactly.
func (s *Scope) Covers(client, tableName string) bool {
	if s == nil {
		return true
	}
	if s.Clients != nil && !slices.Contains(s.Clients, client) {
		return false
	}
	return !slices.Contains(s.ProfilesFromFile, tableName)
}
