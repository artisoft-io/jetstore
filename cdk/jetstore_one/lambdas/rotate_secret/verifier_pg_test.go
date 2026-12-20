package main

// The password statement carries a SCRAM verifier, not the password, so the
// database log, whatever it records, never holds the password.

import (
	"context"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// The statement names the user and carries a verifier; no password, however
// quoted, is in it.
func TestThePasswordStatementCarriesNoPassword(t *testing.T) {
	for _, password := range []string{"pending-pw", `it's`, `back\slash'`, `a'; DROP TABLE x; --`} {
		stmt, err := passwordStatement(dbCredentials{Username: "postgres", Password: password})
		if err != nil {
			t.Fatalf("%q: %v", password, err)
		}
		if strings.Contains(stmt, password) {
			t.Errorf("the statement carries the password %q: %s", password, stmt)
		}
		if !strings.HasPrefix(stmt, `ALTER USER "postgres" PASSWORD 'SCRAM-SHA-256$4096:`) {
			t.Errorf("statement %s", stmt)
		}
	}
	if _, err := passwordStatement(dbCredentials{Username: "postgres", Password: "pässword"}); err == nil {
		t.Error("a password that is not ASCII was given a statement")
	}
}

// setSecret and the revert store the verifier, so the plain password logs in
// and another does not, and they do so whatever password_encryption the
// rotating user's sessions have: under md5 a password sent as text would be
// stored as an md5 hash, which a server checking SCRAM (as the test server
// does) never accepts.
func TestThePasswordIsSetAsAVerifier(t *testing.T) {
	s := newScratch(t, "current-pw-4")
	ctx := context.Background()
	purgetest.Exec(t, s.pool, `ALTER ROLE `+quoteIdent(s.role)+` SET password_encryption = 'md5'`)
	stored := func() string {
		t.Helper()
		var p string
		if err := s.pool.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, s.role).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	changed, err := setDbPassword(ctx, s.creds("current-pw-4"), s.creds("pending-pw-4"))
	if err != nil || !changed {
		t.Fatalf("setDbPassword: changed %v, %v", changed, err)
	}
	if p := stored(); !strings.HasPrefix(p, "SCRAM-SHA-256$4096:") {
		t.Errorf("after setSecret the role's password is stored as %.14s..., want a SCRAM-SHA-256 verifier", p)
	}
	if !s.logsIn(t, "pending-pw-4") || s.logsIn(t, "current-pw-4") || s.logsIn(t, "pending-pw-x") {
		t.Fatal("after setSecret the pending password should log in, and no other")
	}
	outcome, err := revertDbPassword(ctx, s.creds("current-pw-4"), s.creds("pending-pw-4"))
	if err != nil || outcome != revertRestored {
		t.Fatalf("revert: %s, %v", outcome, err)
	}
	if p := stored(); !strings.HasPrefix(p, "SCRAM-SHA-256$4096:") {
		t.Errorf("after the revert the role's password is stored as %.14s..., want a SCRAM-SHA-256 verifier", p)
	}
	if !s.logsIn(t, "current-pw-4") || s.logsIn(t, "pending-pw-4") {
		t.Fatal("after the revert the current password should log in, and no other")
	}
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
