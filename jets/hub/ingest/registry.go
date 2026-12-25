package ingest

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// spokeTable is jetsapi.hub_spoke, the registry.
var spokeTable = contract.Schema + "." + contract.SpokeTable

// seedRegistry brings jetsapi.hub_spoke in line with JETS_HUB_SPOKES_JSON, in
// one transaction: each listed spoke is a direct spoke (parent null) with its
// account and group, and listed (removed_at null); a direct spoke the list no
// longer names is marked removed, with its row, its records and the rows of the
// stacks below it kept. The hub's history stays.
func (in *Ingestor) seedRegistry(ctx context.Context) error {
	tx, err := in.pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	ids := make([]string, 0, len(in.cfg.Spokes))
	for _, s := range in.cfg.Spokes {
		ids = append(ids, s.StackID)
		if _, err := tx.Exec(ctx, `INSERT INTO `+spokeTable+` (stack_id, account, group_name, parent, removed_at)
			VALUES ($1, $2, NULLIF($3, ''), NULL, NULL)
			ON CONFLICT (stack_id) DO UPDATE SET account = EXCLUDED.account, group_name = EXCLUDED.group_name,
				parent = NULL, removed_at = NULL`, s.StackID, s.Account, s.Group); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE `+spokeTable+` SET removed_at = now()
		WHERE parent IS NULL AND removed_at IS NULL AND NOT (stack_id = ANY($1))`, ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// registryRow is what the ingestion needs of a hub_spoke row.
type registryRow struct {
	// parent is empty for a direct spoke.
	parent  string
	removed bool
}

// registry is hub_spoke by stack_id.
type registry map[string]registryRow

func loadRegistry(ctx context.Context, pool *pgxpool.Pool) (registry, error) {
	rows, err := pool.Query(ctx, `SELECT stack_id, coalesce(parent, ''), removed_at IS NOT NULL FROM `+spokeTable)
	if err != nil {
		return nil, err
	}
	reg := registry{}
	var id string
	var r registryRow
	_, err = pgx.ForEachRow(rows, []any{&id, &r.parent, &r.removed}, func() error {
		reg[id] = r
		return nil
	})
	return reg, err
}

// lastBatch is the key of the spoke's last batch, read or refused, under
// prefix: the key to list after. Empty when the hub has read none, or when the
// row's last batch is another prefix's, as it is for a stack that was below
// another spoke before it was listed as a direct spoke.
func lastBatch(ctx context.Context, pool *pgxpool.Pool, spoke, prefix string) (string, error) {
	var last string
	err := pool.QueryRow(ctx, `SELECT coalesce(last_batch, '') FROM `+spokeTable+` WHERE stack_id = $1`, spoke).Scan(&last)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(last, prefix) {
		return "", nil
	}
	return last, nil
}

// countFleet counts, over the fleet, the stacks that are silent and the alarms
// whose latest state is ALARM. The fleet is every direct spoke still listed
// and every stack below one, through hub_spoke.parent; a removed spoke and
// the stacks below it are out of it. A stack is silent when the hub has stored
// no batch carrying its records within silentAfter, or none at all within
// silentAfter of its registration (registered_at, which the seed writes when it
// first lists a spoke): a spoke listed and never heard from becomes silent,
// which is how a spoke whose publisher cannot reach the bucket is found, and a
// hub deployed before its spokes does not alarm at once. The fleet screen
// (jetsclient_ide/src/fleet, isSilent) applies the same rule, registered_at
// included: a spoke never seen is shown silent once silentAfter has passed
// since its registration, and not before.
func countFleet(ctx context.Context, pool *pgxpool.Pool, silentAfter time.Duration) (silent, firing int, err error) {
	err = pool.QueryRow(ctx, `WITH RECURSIVE fleet(stack_id) AS (
			SELECT stack_id FROM `+spokeTable+` WHERE parent IS NULL AND removed_at IS NULL
			UNION
			SELECT s.stack_id FROM `+spokeTable+` s JOIN fleet f ON s.parent = f.stack_id
		)
		SELECT
			(SELECT count(*) FROM `+spokeTable+` s JOIN fleet f USING (stack_id)
				WHERE s.last_seen_at < now() - $1::bigint * interval '1 second'
					OR (s.last_seen_at IS NULL AND s.registered_at < now() - $1::bigint * interval '1 second')),
			(SELECT count(*) FROM `+contract.Schema+`.`+contract.TableName(contract.KindAlarmState)+` a
				JOIN fleet f ON a.origin = f.stack_id WHERE a.state = 'ALARM')`,
		int64(silentAfter/time.Second)).Scan(&silent, &firing)
	if err != nil {
		return 0, 0, fmt.Errorf("while counting the fleet: %w", err)
	}
	return silent, firing, nil
}
