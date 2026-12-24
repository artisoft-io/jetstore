package dbc

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/dbtest"
)

// A pool that replaces one after a rotation must log in: one that does not is
// refused and the old pool kept, open. One that does replaces it and the old
// pool is closed. The first pool, at a cold start, is not logged in with: the
// handler's first query is.
func TestAReplacementPoolMustLogIn(t *testing.T) {
	dsn := os.Getenv(dbtest.DSNVar)
	if dsn == "" {
		t.Skip("JETS_TEST_DSN is not set; see testmain_test.go")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(u.User.Username(), "not-the-password")
	bad := u.String()
	ctx := context.Background()

	dbc := &DbConnection{}
	if err = dbc.replacePool(bad); err != nil {
		t.Fatalf("the first pool is not logged in with, so a wrong password opens it: %v", err)
	}
	dbc.ReleaseConnection()

	if err = dbc.replacePool(dsn); err != nil {
		t.Fatal(err)
	}
	old := dbc.dbpool
	err = dbc.replacePool(bad)
	if err == nil || !strings.Contains(err.Error(), "password authentication failed") {
		t.Fatalf("a replacement that does not log in: %v", err)
	}
	if dbc.dbpool != old || old.Ping(ctx) != nil {
		t.Fatal("a pool that does not log in replaced the old one, or closed it")
	}
	if err = dbc.replacePool(dsn); err != nil {
		t.Fatal(err)
	}
	defer dbc.ReleaseConnection()
	if dbc.dbpool == old || old.Ping(ctx) == nil {
		t.Error("a replacement that logs in did not replace the old pool and close it")
	}
}
