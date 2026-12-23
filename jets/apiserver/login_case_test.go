// A sign-in ignores the letter case of the login, and answers with the login as
// it is stored. Run against a real Postgres, as login_refusal_test.go is; needs
// JETS_TEST_DSN.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/artisoft-io/jetstore/jets/user"
	"go.uber.org/zap"
)

func TestLoginIgnoresLetterCase(t *testing.T) {
	if os.Getenv("JETS_TEST_DSN") == "" {
		t.Skip("JETS_TEST_DSN not set; needs a throwaway Postgres")
	}
	ctx := context.Background()
	pool := startupOrderDB(t, "jets_login_case")
	for _, s := range []string{
		"CREATE SCHEMA IF NOT EXISTS jetsapi",
		`CREATE TABLE jetsapi.users (
			user_email      text PRIMARY KEY,
			name            text NOT NULL,
			password        text NOT NULL,
			encrypted_roles text[] NOT NULL DEFAULT '{}',
			is_active       int NOT NULL DEFAULT 0,
			git_name        text NOT NULL DEFAULT '',
			git_email       text NOT NULL DEFAULT '',
			git_handle      text NOT NULL DEFAULT '')`,
	} {
		if _, err := pool.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Each account its own password, so a sign-in that reached another one fails.
	for _, email := range []string{"ann@example.test", "Site-Admin", "Twin@example.test", "twin@example.test"} {
		hash, err := user.Hash("password of " + email)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, "INSERT INTO jetsapi.users (user_email, name, password, is_active) VALUES ($1, 'U', $2, 1)",
			email, string(hash)); err != nil {
			t.Fatal(err)
		}
	}
	previousSecret, previousAdmin := user.ApiSecret, user.AdminEmail
	user.ApiSecret, user.AdminEmail = "login-case-test", "Site-Admin"
	t.Cleanup(func() { user.ApiSecret, user.AdminEmail = previousSecret, previousAdmin })
	s := &Server{dbpool: pool, AuditLogger: zap.NewNop()}
	post := func(handler http.HandlerFunc, body map[string]string) (int, map[string]any) {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	for _, c := range []struct {
		typed, stored string
		admin         bool
	}{
		{"ann@example.test", "ann@example.test", false},
		{"Ann@Example.TEST", "ann@example.test", false},
		{" ANN@EXAMPLE.TEST ", "ann@example.test", false},
		{"Site-Admin", "Site-Admin", true},
		{"site-admin", "Site-Admin", true},
		// Two accounts that differ only in case: each by its exact spelling.
		{"Twin@example.test", "Twin@example.test", false},
		{"twin@example.test", "twin@example.test", false},
	} {
		code, out := post(s.Login, map[string]string{"user_email": c.typed, "password": "password of " + c.stored})
		if code != http.StatusOK {
			t.Errorf("%q: %d %v, want a sign-in", c.typed, code, out["error"])
			continue
		}
		if out["user_email"] != c.stored || out["is_admin"] != c.admin {
			t.Errorf("%q: signed in as %v (admin %v), want %q (admin %v)", c.typed, out["user_email"], out["is_admin"], c.stored, c.admin)
		}
		token, _ := out["token"].(string)
		if id, err := user.ExtractTokenID(token); err != nil || id != c.stored {
			t.Errorf("%q: the token names %q (%v), want %q", c.typed, id, err, c.stored)
		}
	}

	for what, c := range map[string][2]string{
		"another case with a wrong password": {"ANN@example.test", "wrong"},
		"a case that names either twin":      {"TWIN@example.test", "password of twin@example.test"},
		"a LIKE pattern is not a login":      {"ann@example.tes_", "password of ann@example.test"},
	} {
		code, out := post(s.Login, map[string]string{"user_email": c[0], "password": c[1]})
		if code != http.StatusUnprocessableEntity || out["error"] != errSignInRefused.Error() {
			t.Errorf("%s: %d %v, want the refusal every sign-in gets", what, code, out["error"])
		}
	}

	// Registration: a login that exists in another case answers as an exact
	// duplicate does, and writes nothing.
	const newPassword = "A-new-Passw0rd!x"
	register := func(email string) (int, any) {
		code, out := post(s.CreateUser, map[string]string{"name": "New", "user_email": email, "password": newPassword})
		return code, out["error"]
	}
	exactCode, exactMsg := register("ann@example.test")
	if exactCode == http.StatusOK {
		t.Error("registering an existing login succeeded")
	}
	if code, msg := register("Ann@example.test"); code != exactCode || msg != exactMsg {
		t.Errorf("registering another case: %d %v, want an exact duplicate's %d %v", code, msg, exactCode, exactMsg)
	}
	if code, msg := register("new@example.test"); code != http.StatusOK {
		t.Errorf("registering a new login: %d %v", code, msg)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM jetsapi.users").Scan(&n); err != nil || n != 5 {
		t.Errorf("%d accounts (%v), want 5: the four and new@example.test", n, err)
	}
}
