package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

// rotatingLogin makes a login of its own, named under name and this process, on
// base's database, and returns the name and its connection string under a password.
func rotatingLogin(t *testing.T, base *pgxpool.Pool, name, password string) (string, func(string) string) {
	t.Helper()
	name = fmt.Sprintf("%s_%d", name, os.Getpid())
	purgetest.Exec(t, base, `CREATE ROLE `+name+` SUPERUSER LOGIN PASSWORD '`+password+`'`)
	t.Cleanup(func() {
		purgetest.Exec(t, base, `DROP OWNED BY `+name+` CASCADE`)
		purgetest.Exec(t, base, `DROP ROLE `+name)
	})
	return name, func(password string) string {
		u, err := url.Parse(base.Config().ConnString())
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword(name, password)
		return u.String()
	}
}

// After a rotation of the database secret, the first new connection is refused
// and the secrets are reloaded then, not at the hourly check: the next query on
// the server's pool that needs a connection works.
func TestARefusedLoginReloadsTheRotatedSecrets(t *testing.T) {
	ctx := context.Background()
	base := purgetest.DB(t, "apiserver_refused_login")
	login, dsnWith := rotatingLogin(t, base, "refused_login_test", "before")

	savedDsn, savedSecret, savedRead := *dsn, *awsDsnSecret, dsnFromSecret
	savedApi, savedAwsApi, savedValue := *apiSecret, *awsApiSecret, currentSecretValue
	savedUserApi, savedKey, savedInterval := user.ApiSecret, user.JetsEncriptionKey, refusedLoginInterval
	var reads atomic.Int32
	*dsn, *awsDsnSecret, *awsApiSecret = dsnWith("before"), "dbSecret", "apiSecretName"
	t.Setenv("JETS_ENCRYPTION_KEY_SECRET", "keySecretName")
	currentSecretValue = func(string) (string, error) { return "a-value", nil }
	dsnFromSecret = func(string, bool, int) (string, error) { reads.Add(1); return dsnWith("after"), nil }
	refusedLoginInterval = 50 * time.Millisecond

	server := &Server{AuditLogger: zap.NewNop(), refusedLogins: newRefusedLogins()}
	cfg, err := pgxpool.ParseConfig(*dsn)
	if err != nil {
		t.Fatal(err)
	}
	server.refusedLogins.watch(cfg)
	if server.dbpool, err = dbutils.OpenPoolConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	reloaded := make(chan *pgxpool.Pool, 10)
	watching, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		server.refusedLogins.run(watching, func() {
			server.checkSecretRotation(server.SecretsRotated)
			if server.LastSecretRotation != nil {
				reloaded <- server.dbpool
			}
		})
	}()
	t.Cleanup(func() {
		stop()
		<-stopped
		server.dbpool.Close()
		datatable.CloseRestrictedLogins()
		*dsn, *awsDsnSecret, dsnFromSecret = savedDsn, savedSecret, savedRead
		*apiSecret, *awsApiSecret, currentSecretValue = savedApi, savedAwsApi, savedValue
		user.ApiSecret, user.JetsEncriptionKey, refusedLoginInterval = savedUserApi, savedKey, savedInterval
	})

	purgetest.Exec(t, base, `ALTER ROLE `+login+` PASSWORD 'after'`)
	purgetest.Exec(t, base, `INSERT INTO jetsapi.secret_rotation (secret) VALUES ('dsn')`)

	// The open connection goes on working, and is held so that the next query
	// needs a new one.
	held, err := server.dbpool.Acquire(ctx)
	if err != nil {
		t.Fatalf("the connection open before the rotation: %v", err)
	}
	if _, err = held.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("the connection open before the rotation: %v", err)
	}
	if _, err = server.dbpool.Exec(ctx, "SELECT 1"); err == nil || !strings.Contains(err.Error(), "28P01") {
		t.Fatalf("a new connection with the old password: %v, want 28P01", err)
	}
	held.Release()
	select {
	case pool := <-reloaded:
		if _, err = pool.Exec(ctx, "SELECT 1"); err != nil {
			t.Fatalf("a query after the reload: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the refused login did not reload the secrets")
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("the database secret was read %d times, want once", n)
	}
}

// Only the pool's own user counts, and refusals met while one waits are one.
func TestOnlyTheServersLoginSignalsARefusal(t *testing.T) {
	ctx := context.Background()
	base := purgetest.DB(t, "apiserver_refused_login_user")
	r := newRefusedLogins()
	cfg := base.Config()
	r.watch(cfg)
	refuse := func(as string) {
		t.Helper()
		c := cfg.Copy()
		c.ConnConfig.User, c.ConnConfig.Password = as, "not-the-password"
		pool, err := pgxpool.NewWithConfig(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		if err = pool.Ping(ctx); err == nil || !strings.Contains(err.Error(), "28P01") {
			t.Fatalf("a wrong password for %s: %v, want 28P01", as, err)
		}
	}
	other, _ := rotatingLogin(t, base, "refused_login_other", "a-password")
	refuse(other)
	if len(r) != 0 {
		t.Error("the refusal of another login was signalled")
	}
	refuse(cfg.ConnConfig.User)
	refuse(cfg.ConnConfig.User)
	if len(r) != 1 {
		t.Errorf("%d signals wait, want 1", len(r))
	}
}

// Checks are refusedLoginInterval apart, and a refusal in between is kept.
func TestRefusedLoginsAreCheckedAtMostOncePerInterval(t *testing.T) {
	saved := refusedLoginInterval
	refusedLoginInterval = 300 * time.Millisecond
	r := newRefusedLogins()
	ctx, stop := context.WithCancel(context.Background())
	checks, stopped := make(chan time.Time, 10), make(chan struct{})
	go func() {
		defer close(stopped)
		r.run(ctx, func() { checks <- time.Now() })
	}()
	t.Cleanup(func() { stop(); <-stopped; refusedLoginInterval = saved })
	r <- struct{}{}
	first := <-checks
	r <- struct{}{}
	select {
	case second := <-checks:
		if gap := second.Sub(first); gap < 300*time.Millisecond {
			t.Errorf("the second check ran after %v", gap)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the refusal met between two checks was lost")
	}
}
