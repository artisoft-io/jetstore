package dbutils

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wrongPassword is the test database's DSN with a password that does not log
// in.
func wrongPassword(t *testing.T) string {
	t.Helper()
	if os.Getenv(dbtest.DSNVar) == "" {
		t.Skip("JETS_TEST_DSN is not set; see testmain_test.go")
	}
	u, err := url.Parse(os.Getenv(dbtest.DSNVar))
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(u.User.Username(), "not-the-password")
	return u.String()
}

// pgxpool.New takes a password that does not log in, and OpenPool refuses it,
// with an error that does not quote it.
func TestOpenPoolLogsIn(t *testing.T) {
	ctx := context.Background()
	bad := wrongPassword(t)
	pool, err := pgxpool.New(ctx, bad)
	if err != nil {
		t.Fatalf("pgxpool.New refused the DSN, so this test no longer shows what it is for: %v", err)
	}
	pool.Close()

	if _, err = OpenPool(ctx, bad); err == nil || !strings.Contains(err.Error(), "password authentication failed") {
		t.Fatalf("OpenPool with a wrong password: %v", err)
	}
	if strings.Contains(err.Error(), "not-the-password") {
		t.Errorf("the error quotes the password: %v", err)
	}

	good, err := OpenPool(ctx, os.Getenv(dbtest.DSNVar))
	if err != nil {
		t.Fatal(err)
	}
	defer good.Close()
	var one int
	if err = good.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Errorf("the pool OpenPool returned does not answer: %v", err)
	}
}
