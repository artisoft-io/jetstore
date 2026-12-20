package control

// The spoke's outbox, jetsapi.spoke_outbox: every object the spoke's control
// writes to its hub's bucket, an ack or a released result, is queued here in
// the transaction that decides it, and put by the next flush. A put that fails
// stays queued and is tried again at the next cycle, so a hub that cannot be
// reached delays an answer and loses none.

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/jackc/pgx/v5"
)

// enqueue queues body for key in tx. A key already queued keeps its first
// body: an object is never overwritten, at the bucket or here.
func enqueue(ctx context.Context, tx pgx.Tx, key string, kind contract.Kind, body []byte) error {
	if err := transport.CheckPut(key, body); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO jetsapi.spoke_outbox (object_key, kind, body) VALUES ($1, $2, $3)
		ON CONFLICT ON CONSTRAINT spoke_outbox_object_key_unique DO NOTHING`, key, string(kind), string(body))
	return err
}

// flush puts the queued objects, oldest first. A put that succeeds, or finds
// the object already there (a put whose success was not recorded), clears the
// row's body. The first put that fails otherwise ends the flush: the bucket is
// likely unreachable, and the rest wait for the next cycle.
func (s *Spoke) flush(ctx context.Context) error {
	db := s.pool()
	rows, err := db.Query(ctx, `SELECT key, object_key, body FROM jetsapi.spoke_outbox
		WHERE put_at IS NULL ORDER BY key LIMIT $1`, flushBatch)
	if err != nil {
		return fmt.Errorf("while reading the outbox: %v", err)
	}
	type queued struct {
		key       int64
		objectKey string
		body      string
	}
	var todo []queued
	for rows.Next() {
		var q queued
		if err = rows.Scan(&q.key, &q.objectKey, &q.body); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, q)
	}
	rows.Close()
	for _, q := range todo {
		perr := s.store.Put(ctx, q.objectKey, []byte(q.body))
		if perr == nil || errors.Is(perr, transport.ErrExists) {
			if _, err = db.Exec(ctx, `UPDATE jetsapi.spoke_outbox SET put_at = now(), body = NULL,
				attempts = attempts + 1, last_attempt_at = now() WHERE key = $1`, q.key); err != nil {
				return err
			}
			continue
		}
		if _, err = db.Exec(ctx, `UPDATE jetsapi.spoke_outbox SET attempts = attempts + 1, last_attempt_at = now()
			WHERE key = $1`, q.key); err != nil {
			return err
		}
		log.Printf("hub control: the put of %s failed; it stays in the outbox: %v", q.objectKey, perr)
		return fmt.Errorf("the hub's bucket: %v", perr)
	}
	return nil
}
