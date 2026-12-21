package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/artisoft-io/jetstore/jets/platformclient"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/jackc/pgx/v5/pgxpool"
)

// lowerClientIndex is client_registry's unique index on lower(client)
// (jets_schema.json), since 2026-12-19.
const lowerClientIndex = "client_registry_lower_client_uidx"

// platformClientsHeldSQL lists each platform client that client_registry does
// not hold, with the clients that hold its name in another letter case.
const platformClientsHeldSQL = `SELECT p.client, array_agg(c.client ORDER BY c.client)
FROM unnest($1::text[]) AS p(client)
JOIN jetsapi.client_registry c ON lower(c.client) = lower(p.client)
WHERE NOT EXISTS (SELECT 1 FROM jetsapi.client_registry e WHERE e.client = p.client)
GROUP BY p.client ORDER BY p.client`

// reportPlatformClientsHeldInAnotherCase warns of each platform client
// (platformclient.Names: the clients jets_init_db.sql deletes and inserts into
// jetsapi.client_registry at every base init, which the platform's own source
// and pipeline configurations name) that jets_init_db.sql did not insert
// because a client of the installation holds its name in another letter case:
// once the unique index on lower(client) exists, the script's INSERT ... ON
// CONFLICT DO NOTHING skips the platform client and says nothing. It logs a
// warning naming both and records it in reported_event
// (platform_client_not_inserted), at every base init while it lasts. Neither
// ever fails the init, so the apiserver starts: a statement of the script that
// failed would roll the whole script back (execScript) and stop a new
// release's start.
//
// Such a client is created by deleting the platform client and then adding the
// other, or by deleting the platform client of a pair the migration reported
// as clashing (unique_index_not_created): until the index exists the insert
// succeeds beside it.
func reportPlatformClientsHeldInAnotherCase(ctx context.Context, dbpool *pgxpool.Pool) {
	rows, err := dbpool.Query(ctx, platformClientsHeldSQL, platformclient.Names())
	if err != nil {
		log.Printf("Warning: the platform clients were not checked for a client holding their name in another case: %v", err)
		return
	}
	type held struct {
		client string
		by     []string
	}
	var found []held
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.client, &h.by); err != nil {
			rows.Close()
			log.Printf("Warning: while checking the platform clients: %v", err)
			return
		}
		found = append(found, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Printf("Warning: while checking the platform clients: %v", err)
		return
	}
	for _, h := range found {
		message := fmt.Sprintf("platform client %s was not inserted into jetsapi.client_registry: client %s "+
			"holds its name in another letter case, and unique index %s refuses a second. Rename or delete "+
			"client %s; the next base init (a new release, a workspace compile or a reset) inserts %s",
			h.client, strings.Join(h.by, ", "), lowerClientIndex, strings.Join(h.by, ", "), h.client)
		log.Printf("WARNING: %s", message)
		reportedevent.ReportOrLog(ctx, dbpool, reportedevent.Event{
			Severity: reportedevent.SeverityWarning,
			Source:   reportedevent.SourceUpdateDb,
			Code:     reportedevent.PlatformClientNotInserted,
			Message:  message,
			Details:  map[string]any{"client": h.client, "held_by": h.by, "index": lowerClientIndex},
		})
	}
}
