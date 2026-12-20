package publish

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The publisher's bookkeeping, declared in jets/jets_schema.json. Spoke-side:
// nothing in either table is sent.
const (
	// StateTable has one row per stream: its watermark, its last batch, when it
	// last sent, and the class of its last error.
	StateTable = "jetsapi.spoke_publish_state"
	// LedgerTable has the runs, alarms and detections sent.
	LedgerTable = "jetsapi.spoke_publish_ledger"
)

// state is a stream's row of StateTable.
type state struct {
	watermark *time.Time
}

func readStates(ctx context.Context, db *pgxpool.Pool) (map[string]state, error) {
	rows, err := db.Query(ctx, `SELECT stream, watermark FROM `+StateTable)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]state{}
	for rows.Next() {
		var name string
		var s state
		if err := rows.Scan(&name, &s.watermark); err != nil {
			return nil, err
		}
		out[name] = s
	}
	return out, rows.Err()
}

// ledgerEntry is an item sent: a run by its key, an alarm by name, or a
// detection by its id.
type ledgerEntry struct {
	stream, item, fingerprint string
	itemAt                    time.Time
}

// ledgerItem is an item's row of LedgerTable.
type ledgerItem struct {
	fingerprint string
	sentAt      time.Time
}

func readLedger(ctx context.Context, db *pgxpool.Pool, stream string) (map[string]ledgerItem, error) {
	rows, err := db.Query(ctx, `SELECT item, fingerprint, sent_at FROM `+LedgerTable+` WHERE stream = $1`, stream)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ledgerItem{}
	for rows.Next() {
		var item string
		var li ledgerItem
		if err := rows.Scan(&item, &li.fingerprint, &li.sentAt); err != nil {
			return nil, err
		}
		out[item] = li
	}
	return out, rows.Err()
}

// recordFailure records class on every stream: a batch was not written, so no
// watermark moves.
func recordFailure(ctx context.Context, db *pgxpool.Pool, streams []*stream, class string, now time.Time) error {
	b := &pgx.Batch{}
	for _, st := range streams {
		b.Queue(`INSERT INTO `+StateTable+` (stream, last_error_class, last_error_at, updated_at)
			VALUES ($1, $2, $3, now())
			ON CONFLICT (stream) DO UPDATE SET last_error_class = EXCLUDED.last_error_class,
			  last_error_at = EXCLUDED.last_error_at, updated_at = now()`, st.name, class, now)
	}
	return db.SendBatch(ctx, b).Close()
}

// recordSuccess records a cycle whose batches were all written, in one
// transaction: each stream's watermark moves to its window's end unless it
// could not be read, its last batch and sent time when it sent something, its
// error class (null when none), and its ledger entries. A stream read whole
// drops its ledger entries from before pruneBefore, which no cycle reads again:
// the runs from before the next cycle's look-back, the detections past the
// horizon.
func recordSuccess(ctx context.Context, db *pgxpool.Pool, streams []*stream, now time.Time) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	for _, st := range streams {
		var watermark *time.Time
		if st.errClass == "" {
			watermark = st.windowEnd
		}
		var lastBatch *string
		var sentAt *time.Time
		if st.lastBatch != "" {
			lastBatch, sentAt = &st.lastBatch, &now
		}
		var errClass *string
		var errAt *time.Time
		if st.errClass != "" {
			errClass, errAt = &st.errClass, &now
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+StateTable+`
			  (stream, watermark, last_batch, last_sent_at, last_error_class, last_error_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())
			ON CONFLICT (stream) DO UPDATE SET
			  watermark = COALESCE(EXCLUDED.watermark, `+StateTable+`.watermark),
			  last_batch = COALESCE(EXCLUDED.last_batch, `+StateTable+`.last_batch),
			  last_sent_at = COALESCE(EXCLUDED.last_sent_at, `+StateTable+`.last_sent_at),
			  last_error_class = EXCLUDED.last_error_class,
			  last_error_at = COALESCE(EXCLUDED.last_error_at, `+StateTable+`.last_error_at),
			  updated_at = now()`,
			st.name, watermark, lastBatch, sentAt, errClass, errAt); err != nil {
			return err
		}
		for _, e := range st.ledger {
			if _, err := tx.Exec(ctx, `INSERT INTO `+LedgerTable+` (stream, item, fingerprint, item_at, sent_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT ON CONSTRAINT spoke_publish_ledger_item_unique DO UPDATE SET
				  fingerprint = EXCLUDED.fingerprint, item_at = EXCLUDED.item_at, sent_at = EXCLUDED.sent_at`,
				e.stream, e.item, e.fingerprint, e.itemAt, now); err != nil {
				return err
			}
		}
		if st.errClass == "" && st.pruneBefore != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM `+LedgerTable+` WHERE stream = $1 AND item_at < $2`,
				st.name, *st.pruneBefore); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}
