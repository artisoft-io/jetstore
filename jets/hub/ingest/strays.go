package ingest

import (
	"context"
	"fmt"
	"strings"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// MaxStraysPerSpoke bounds the keys one cycle reads on either side of a
// spoke's own prefix under its account (sweepStrays). A spoke that wrote more
// than this outside its own prefix has the first of them recorded, cycle after
// cycle, which is enough to find what it is doing wrong.
const MaxStraysPerSpoke = 100

// afterAll sorts after every key under a prefix that a writer would make: the
// largest Unicode code point. A key under the prefix that sorts after it
// anyway is skipped by name rather than by order.
const afterAll = "\U0010FFFF"

// sweepStrays records, as refused with ClassAccountMismatch, the keys under
// the spoke's account that are not under its own prefix, without reading
// them.
//
// The bucket policy lets an account write under spokes/<its account>/ and
// nowhere else (buildHubSide, cdk/jetstore_one/stack/build_hub.go), so it
// does not name the stack_id: the hub reads each spoke's own prefix only, and
// a key under the account naming another stack_id is never read as that
// stack's. This is how a spoke deployed with a JETS_HUB_STACK_ID other than
// the one the hub lists for its account is found: its batches land beside its
// prefix, the spoke goes silent, and the refusals name the keys.
//
// The account's keys sort as those before the spoke's prefix, the spoke's own,
// and those after it, so the sweep lists the first run from the start and the
// last after the spoke's prefix, and never the spoke's own objects. Each key is
// recorded once (refuseOnce).
func (in *Ingestor) sweepStrays(ctx context.Context, s transport.Spoke, rep *Report) error {
	account, err := transport.AccountPrefix(s.Account)
	if err != nil {
		return err
	}
	own, err := transport.SpokePrefix(s.Address())
	if err != nil {
		return err
	}
	before, _, err := in.cfg.Store.List(ctx, account, "", MaxStraysPerSpoke)
	if err != nil {
		return fmt.Errorf("while listing %s: %w", account, err)
	}
	var strays []string
	for _, key := range before {
		if key >= own {
			break
		}
		strays = append(strays, key)
	}
	after, _, err := in.cfg.Store.List(ctx, account, own+afterAll, MaxStraysPerSpoke)
	if err != nil {
		return fmt.Errorf("while listing %s: %w", account, err)
	}
	for _, key := range after {
		if !strings.HasPrefix(key, own) {
			strays = append(strays, key)
		}
	}
	for _, key := range strays {
		if err := in.refuseOnce(ctx, s.StackID, key, ClassAccountMismatch, rep); err != nil {
			return err
		}
	}
	return nil
}
