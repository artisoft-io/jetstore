// The hub control user (jets/hub/control), as a spoke's poll creates it
// (EnsureServiceIdentity), cannot sign in with any password, and its login cannot be registered by
// anyone, while an ordinary user seeded beside it still signs in. Needs
// JETS_TEST_DSN.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/hub/control"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/artisoft-io/jetstore/jets/user"
	"go.uber.org/zap"
)

func TestTheHubControlUserCannotSignIn(t *testing.T) {
	pool := purgetest.DB(t, "jets_hub_control_login")
	ctx := context.Background()
	script, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(script)); err != nil {
		t.Fatalf("applying jets_init_db.sql: %v", err)
	}
	if err = control.EnsureServiceIdentity(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const password = "a-test-password"
	hash, err := user.Hash(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles)
		VALUES ('ke@example.test', 'KE', $1, 1, '{knowledge_engineer}')`, string(hash)); err != nil {
		t.Fatal(err)
	}
	previousSecret := user.ApiSecret
	user.ApiSecret = "hub-control-login-test"
	t.Cleanup(func() { user.ApiSecret = previousSecret })
	s := &Server{dbpool: pool, AuditLogger: zap.NewNop()}
	post := func(handler http.HandlerFunc, body map[string]string) (int, string) {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		_, hasToken := out["token"]
		if hasToken {
			return rec.Code, "token"
		}
		msg, _ := out["error"].(string)
		return rec.Code, msg
	}
	for _, pw := range []string{"invalid", "hub_control", "", " ", password, "$2a$10$"} {
		if code, msg := post(s.Login, map[string]string{"user_email": datatable.RunbookHubControlUser, "password": pw}); code == http.StatusOK || msg == "token" {
			t.Errorf("the hub control user signed in with %q: %d %s", pw, code, msg)
		}
	}
	// Its login is not an email, so it cannot be registered over, by anyone.
	if code, msg := post(s.CreateUser, map[string]string{"user_email": datatable.RunbookHubControlUser, "name": "x",
		"password": "Aa1!aaaaaaaaaaaaaaa"}); code == http.StatusOK || msg == "token" {
		t.Errorf("the hub control user's login was registered: %d %s", code, msg)
	}
	var stored string
	if err = pool.QueryRow(ctx, `SELECT password FROM jetsapi.users WHERE user_email = $1`,
		datatable.RunbookHubControlUser).Scan(&stored); err != nil || stored != "invalid" {
		t.Fatalf("the hub control user's password is now %q (%v)", stored, err)
	}
	// The user is active and holds what a step checks, which is why it must
	// not sign in.
	if err = datatable.DatabaseCapabilityChecker(pool)(ctx, datatable.RunbookHubControlUser, datatable.RunbookExecuteCapability); err != nil {
		t.Fatalf("the hub control user cannot run a runbook: %v", err)
	}
	if err = datatable.DatabaseCapabilityChecker(pool)(ctx, datatable.RunbookHubControlUser, "workspace_ide"); err == nil {
		t.Fatal("the hub control user holds workspace_ide")
	}
	if code, msg := post(s.Login, map[string]string{"user_email": "ke@example.test", "password": password}); code != http.StatusOK {
		t.Errorf("an ordinary user beside it: %d %s", code, msg)
	}
}
