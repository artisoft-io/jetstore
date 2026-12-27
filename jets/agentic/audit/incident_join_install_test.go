package audit

import (
	"context"
	"strings"
	"testing"
)

// The record of joins reaches a database installed before it, beside the
// incidents already there, and a later install over it keeps its rows and
// widens a locus CHECK installed with fewer members.
func TestInstallSchemaAddsTheJoinRecordToAnExistingDatabase(t *testing.T) {
	db := freshDatabase(t, "incident_join_premigration")
	ctx := context.Background()

	// The schema as it was: every statement but the join record's own.
	skipped := 0
	for _, stmt := range splitStatements(schemaSQL) {
		if strings.Contains(stmt, "incident_join (") || strings.Contains(stmt, "incident_join_locus_ck") ||
			strings.Contains(stmt, "incident_join_session_idx") {
			skipped++
			continue
		}
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatalf("installing the earlier schema: %v", err)
		}
	}
	if skipped != 3 {
		t.Fatalf("%d statements of the join record left out, want its table, CHECK and index", skipped)
	}
	mustInsertLocusIncident(t, db, "inc_old", LocusDeliveryOverdue)
	insert := func(session, locus string) error {
		_, err := db.Exec(ctx, `INSERT INTO jetsapi.incident_join (incident_ref, session_id, locus, joined_at)
			VALUES ('inc_old', $1, $2, now())`, session, locus)
		return err
	}
	if insert("s2", LocusDeliveryOverdue) == nil {
		t.Fatal("the earlier schema has the join record already; this test would prove nothing")
	}

	if err := InstallSchema(ctx, db); err != nil {
		t.Fatalf("installing over the earlier schema: %v", err)
	}
	if err := insert("s2", LocusDeliveryOverdue); err != nil {
		t.Fatalf("a join after the install: %v", err)
	}
	if insert("s3", "job_late") == nil {
		t.Error("the CHECK admits a locus outside the vocabulary")
	}

	if _, err := db.Exec(ctx, `ALTER TABLE jetsapi.incident_join DROP CONSTRAINT incident_join_locus_ck,
		ADD CONSTRAINT incident_join_locus_ck CHECK (locus IN ('delivery_overdue', 'worker_failed'))`); err != nil {
		t.Fatal(err)
	}
	if insert("s4", LocusJobFailed) == nil {
		t.Fatal("the narrowed CHECK admits job_failed; this test would prove nothing")
	}
	if err := InstallSchema(ctx, db); err != nil {
		t.Fatalf("installing over the narrower vocabulary: %v", err)
	}
	if err := insert("s4", LocusJobFailed); err != nil {
		t.Errorf("a join at job_failed after the install: %v", err)
	}
	var incidents, joins int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM jetsapi.incident),
		(SELECT count(*) FROM jetsapi.incident_join)`).Scan(&incidents, &joins); err != nil || incidents != 1 || joins != 2 {
		t.Errorf("%d incidents and %d joins (%v), want the 1 and 2 written", incidents, joins, err)
	}
}
