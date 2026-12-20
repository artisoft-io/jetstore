package transport

// The advisory locks of the hub's loops. Each loop is in the apiserver, which a
// rollout runs twice for a while, so each cycle holds a PostgreSQL advisory lock
// in the two-key form (LockClass, the loop's key) and a task that cannot take it
// skips the cycle. A hub that is also a spoke runs its ingestion and its
// publisher at once, so every loop has a key of its own.
//
// LockClass is distinct from the repository's other two-key lock classes
// (runbookLockClass, "RBK", in jets/datatable; sessionLockClass, "SRG", in
// jets/sessionpurge), which TestLockClassIsTheHubsAlone holds. The one-key
// locks (dblogin's ensureLock, the agentic audit's installLockKey) are a key
// space of their own in PostgreSQL and cannot collide with these.

// LockClass is the first key of every hub loop's advisory lock: "HUB", then 0.
const LockClass int32 = 0x48554200

// The second keys, one per loop.
const (
	// LockIngest is the hub's ingestion (jets/hub/ingest).
	LockIngest int32 = 1
	// LockPublish is a spoke's publisher (jets/hub/publish).
	LockPublish int32 = 2
	// LockSpokePoll is a spoke's poll for its hub's requests (jets/hub/control).
	LockSpokePoll int32 = 3
	// LockHubIntake is the hub's intake of its spokes' acks and results
	// (jets/hub/control).
	LockHubIntake int32 = 4
)
