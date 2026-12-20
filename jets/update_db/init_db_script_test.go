package main

// jets_init_db.sql applies to a plain PostgreSQL, and applies twice, keeping a
// role the installation added. update_db applies it at every new release and
// every workspace compile (-initBaseWorkspaceDb).
//
// It opened with CREATE EXTENSION aws_s3, which a plain PostgreSQL does not
// have, so it could not be applied there at all; and it truncated and reseeded
// jetsapi.roles and jetsapi.role_capability, so a role of the installation's own
// was deleted, with its capabilities, at the next compile.
//
// Skipped unless JETS_TEST_DSN names a PostgreSQL without aws_s3
// (postgres:16-alpine), in a database of its own built by
// jets/sessionpurge/purgetest. Run with -count=1.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

func capabilitiesOf(t *testing.T, pool *pgxpool.Pool, role string) string {
	t.Helper()
	var caps string
	err := pool.QueryRow(context.Background(),
		`SELECT COALESCE(string_agg(capability, ',' ORDER BY capability), '')
		 FROM jetsapi.role_capability WHERE role = $1`, role).Scan(&caps)
	if err != nil {
		t.Fatal(err)
	}
	return caps
}

func TestInitDbScriptAppliesTwiceAndKeepsAnInstallationRole(t *testing.T) {
	pool := purgetest.DB(t, "init_db_script_test")
	bg := context.Background()
	buf, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(buf)
	var available bool
	if err := pool.QueryRow(bg, `SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'aws_s3')`).
		Scan(&available); err != nil {
		t.Fatal(err)
	}
	if available {
		t.Skip("this PostgreSQL offers aws_s3; the test is for one that does not")
	}

	// No bind arguments: one simple-protocol script, as update_db sends it.
	if _, err := pool.Exec(bg, script); err != nil {
		t.Fatalf("first application on a PostgreSQL without aws_s3: %v", err)
	}
	opsUser := capabilitiesOf(t, pool, "ops_user")
	if opsUser != "jetstore_read,run_pipelines,user_profile" {
		t.Fatalf("ops_user after the first application: %s", opsUser)
	}

	// The installation adds a role of its own, grants a seeded role an extra
	// capability, and loses one of a seeded role's.
	for _, s := range []string{
		`INSERT INTO jetsapi.roles (role, details) VALUES ('site_auditor', 'the installation''s own role')`,
		`INSERT INTO jetsapi.role_capability (role, capability) VALUES ('site_auditor', 'jetstore_read')`,
		`INSERT INTO jetsapi.role_capability (role, capability) VALUES ('ops_user', 'workspace_ide')`,
		`DELETE FROM jetsapi.role_capability WHERE role = 'ops_user' AND capability = 'user_profile'`,
		`UPDATE jetsapi.roles SET details = 'edited' WHERE role = 'ops_user'`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}

	if _, err := pool.Exec(bg, script); err != nil {
		t.Fatalf("second application: %v", err)
	}
	var details string
	if err := pool.QueryRow(bg, `SELECT details FROM jetsapi.roles WHERE role = 'site_auditor'`).Scan(&details); err != nil {
		t.Errorf("the installation's role is gone: %v", err)
	} else if details != "the installation's own role" {
		t.Errorf("the installation's role was changed: %q", details)
	}
	if got := capabilitiesOf(t, pool, "site_auditor"); got != "jetstore_read" {
		t.Errorf("the installation's role's capabilities: %q, want jetstore_read", got)
	}
	// A seeded role is exactly what the script seeds, as before.
	if got := capabilitiesOf(t, pool, "ops_user"); got != opsUser {
		t.Errorf("ops_user after the second application: %s, want %s", got, opsUser)
	}
	if err := pool.QueryRow(bg, `SELECT details FROM jetsapi.roles WHERE role = 'ops_user'`).Scan(&details); err != nil ||
		!strings.HasPrefix(details, "Role to load files") {
		t.Errorf("ops_user's details were not reseeded: %q %v", details, err)
	}
	var seeded int
	if err := pool.QueryRow(bg, `SELECT count(*) FROM jetsapi.roles`).Scan(&seeded); err != nil || seeded != 7 {
		t.Errorf("roles: %d (%v), want the six seeded and the installation's", seeded, err)
	}
	var installed bool
	if err := pool.QueryRow(bg, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'aws_s3')`).Scan(&installed); err != nil || installed {
		t.Errorf("aws_s3 installed: %v %v", installed, err)
	}
}

// The hub control user and its role (jets/hub/control) are seeded once: the
// role with runbook_execute and jetstore_read only, the user active with a
// password no sign-in can match. A later application leaves the installation's
// changes to the user, and every other user, as they are.
func TestInitDbScriptSeedsTheHubControlUserOnce(t *testing.T) {
	pool := purgetest.DB(t, "init_db_hub_control_test")
	bg := context.Background()
	buf, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(bg, `INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles)
		VALUES ('someone@example.test', 'S', 'h', 1, '{ops_user}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(bg, string(buf)); err != nil {
		t.Fatalf("first application: %v", err)
	}
	if got := capabilitiesOf(t, pool, "hub_control"); got != "jetstore_read,runbook_execute" {
		t.Fatalf("hub_control holds %q", got)
	}
	var password, roles string
	var active int
	if err := pool.QueryRow(bg, `SELECT password, array_to_string(encrypted_roles, ','), is_active
		FROM jetsapi.users WHERE user_email = 'hub_control'`).Scan(&password, &roles, &active); err != nil {
		t.Fatal(err)
	}
	if password != "invalid" || roles != "hub_control" || active != 1 {
		t.Fatalf("the hub control user: %q %q %d", password, roles, active)
	}
	// The installation deactivates it and gives it a second role; another user
	// is untouched by the script.
	if _, err := pool.Exec(bg, `UPDATE jetsapi.users SET is_active = 0, encrypted_roles = '{hub_control,ops_user}'
		WHERE user_email = 'hub_control'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(bg, string(buf)); err != nil {
		t.Fatalf("second application: %v", err)
	}
	if err := pool.QueryRow(bg, `SELECT array_to_string(encrypted_roles, ','), is_active
		FROM jetsapi.users WHERE user_email = 'hub_control'`).Scan(&roles, &active); err != nil {
		t.Fatal(err)
	}
	if roles != "hub_control,ops_user" || active != 0 {
		t.Errorf("the second application changed the hub control user: %q %d", roles, active)
	}
	var other string
	if err := pool.QueryRow(bg, `SELECT password || '|' || array_to_string(encrypted_roles, ',') || '|' || is_active
		FROM jetsapi.users WHERE user_email = 'someone@example.test'`).Scan(&other); err != nil || other != "h|ops_user|1" {
		t.Errorf("an existing user changed: %q %v", other, err)
	}
	var n int
	if err := pool.QueryRow(bg, `SELECT count(*) FROM jetsapi.users`).Scan(&n); err != nil || n != 3 {
		t.Errorf("%d users, want system, hub_control and the existing one (%v)", n, err)
	}
}
