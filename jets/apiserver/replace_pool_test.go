package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

// A rotation is taken as seen only once the secrets are reloaded: a failed
// reload is reported and tried again at the next check, and a reload that
// succeeded is not repeated.
func TestASecretRotationIsSeenOnlyOnceReloaded(t *testing.T) {
	pool := purgetest.DB(t, "apiserver_secret_rotation")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.secret_rotation (secret) VALUES ('dsn')`)
	server := &Server{dbpool: pool, AuditLogger: zap.NewNop()}
	reloads := 0
	fail := func() error { reloads++; return errors.New("the secret could not be read") }
	ok := func() error { reloads++; return nil }

	server.checkSecretRotation(fail)
	if server.LastSecretRotation != nil {
		t.Fatal("a failed reload marked the rotation seen")
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM jetsapi.reported_event
		WHERE event_code = $1`, reportedevent.SecretRotationFailed).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d secret_rotation_failed events (%v), want 1", n, err)
	}
	server.checkSecretRotation(ok)
	if reloads != 2 || server.LastSecretRotation == nil {
		t.Fatalf("after a failed reload the next check reloaded %d times in all, and marked it seen: %v",
			reloads, server.LastSecretRotation != nil)
	}
	server.checkSecretRotation(ok)
	if reloads != 2 {
		t.Errorf("a rotation already reloaded was reloaded again (%d reloads)", reloads)
	}
}

// replacePool opens the new pool and logs in before closing the old: a dsn
// that does not open, or does not log in, keeps the old pool. One that opens becomes the server's and the runbook
// executor's, and the old pool is closed.
func TestReplacePoolKeepsTheOldPoolUntilTheNewOneLogsIn(t *testing.T) {
	base := purgetest.DB(t, "apiserver_replace_pool")
	old, err := pgxpool.New(context.Background(), base.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(old.Close)
	t.Cleanup(datatable.CloseRestrictedLogins)
	exec := datatable.NewRunbookExecutor(old, nil, nil)
	prev := datatable.SetRunbookExecutor(exec)
	t.Cleanup(func() { datatable.SetRunbookExecutor(prev) })
	server := &Server{dbpool: old, AuditLogger: zap.NewNop()}

	if err := server.replacePool("postgres://%zz"); err == nil {
		t.Fatal("a dsn that does not parse opened a pool")
	}
	if server.dbpool != old || old.Ping(context.Background()) != nil {
		t.Fatal("a pool that did not open left the server without its old pool")
	}

	// A dsn that parses and whose password does not log in, as a database
	// secret's current value that is not the database's password: until
	// 2026-12-17 it opened, since pgxpool.New connects to nothing, and
	// replaced the old pool.
	u, err := url.Parse(base.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(base.Config().ConnConfig.User, "not-the-password")
	err = server.replacePool(u.String())
	if err == nil || !strings.Contains(err.Error(), "password authentication failed") {
		t.Fatalf("a password that does not log in: %v", err)
	}
	if strings.Contains(err.Error(), "not-the-password") {
		t.Errorf("the error quotes the password: %v", err)
	}
	if server.dbpool != old || old.Ping(context.Background()) != nil || exec.Pool() != old {
		t.Fatal("a pool that does not log in replaced the old pool")
	}

	if err := server.replacePool(base.Config().ConnString()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.dbpool.Close)
	if server.dbpool == old {
		t.Fatal("the server kept the old pool")
	}
	if old.Ping(context.Background()) == nil {
		t.Error("the old pool was not closed")
	}
	if err := server.dbpool.Ping(context.Background()); err != nil {
		t.Errorf("the new pool does not answer: %v", err)
	}
	if exec.Pool() != server.dbpool {
		t.Error("the runbook executor was not pointed at the new pool")
	}
}

// The pg_hba.conf recovery reopens the pool with the database secret's current
// value, read when it reopens, when the apiserver reads its credentials from a
// secret: after a rotation the connection string read at start-up carries the
// old password. Without a secret it reopens with the start-up connection
// string.
func TestReopenPoolReadsTheDatabaseSecret(t *testing.T) {
	base := purgetest.DB(t, "apiserver_reopen_pool")
	t.Cleanup(datatable.CloseRestrictedLogins)
	good := base.Config().ConnString()
	u, err := url.Parse(good)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(base.Config().ConnConfig.User, "the-password-before-the-rotation")
	stale := u.String()

	savedDsn, savedSecret, savedRead := *dsn, *awsDsnSecret, dsnFromSecret
	t.Cleanup(func() { *dsn, *awsDsnSecret, dsnFromSecret = savedDsn, savedSecret, savedRead })
	reads := 0
	dsnFromSecret = func(secret string, _ bool, _ int) (string, error) {
		reads++
		if secret != "dbSecret" {
			t.Errorf("read secret %q, want dbSecret", secret)
		}
		return good, nil
	}
	newServer := func() *Server {
		old, err := pgxpool.New(context.Background(), good)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(old.Close)
		return &Server{dbpool: old, AuditLogger: zap.NewNop()}
	}

	// A secret: the start-up dsn is stale, the secret's current value is not.
	*dsn, *awsDsnSecret = stale, "dbSecret"
	server := newServer()
	old := server.dbpool
	if err := server.reopenPool(); err != nil {
		t.Fatalf("reopening with the secret's current value: %v", err)
	}
	t.Cleanup(server.dbpool.Close)
	if reads != 1 || server.dbpool == old {
		t.Fatalf("the secret was read %d times and the pool replaced: %v; want once, and replaced", reads, server.dbpool != old)
	}

	// A secret that cannot be read: the old pool stays.
	dsnFromSecret = func(string, bool, int) (string, error) { return "", errors.New("no access to the secret") }
	server = newServer()
	old = server.dbpool
	if err := server.reopenPool(); err == nil || !strings.Contains(err.Error(), "no access") {
		t.Fatalf("a secret that cannot be read: %v", err)
	}
	if server.dbpool != old {
		t.Fatal("a secret that cannot be read replaced the pool")
	}

	// No secret (JETS_DSN and the like): the start-up dsn, and no secret read.
	dsnFromSecret = func(string, bool, int) (string, error) {
		t.Error("the secret was read when the apiserver has none")
		return "", errors.New("no secret")
	}
	*dsn, *awsDsnSecret = good, ""
	server = newServer()
	old = server.dbpool
	if err := server.reopenPool(); err != nil {
		t.Fatalf("reopening with the start-up dsn: %v", err)
	}
	t.Cleanup(server.dbpool.Close)
	if server.dbpool == old {
		t.Fatal("the pool was not replaced")
	}
}
