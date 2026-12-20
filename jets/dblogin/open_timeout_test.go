package dblogin

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// hangingListener accepts connections and never answers, as a database that
// does not answer does.
func hangingListener(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	return l.Addr().String()
}

// Open's login is bounded by openTimeout: with the caller's context never
// ending, a server that accepts the connection and never answers fails Open
// when the bound passes, rather than when the operating system gives up.
func TestOpenIsBoundedWhenTheDatabaseDoesNotAnswer(t *testing.T) {
	database := dbtest.CreateDatabase(t, "open_timeout")
	cfg, err := pgxpool.ParseConfig(dbtest.DSN(t, database))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	// The base pool's own connection reaches the database; once it is open,
	// every new connection, the login's, reaches a server that never answers.
	hang := hangingListener(t)
	var stopAnswering atomic.Bool
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if stopAnswering.Load() {
			return dial(ctx, "tcp", hang)
		}
		return dial(ctx, network, addr)
	}
	base, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(base.Close)
	ctx := context.Background()
	login, err := LoginName(ctx, base, Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = base.Exec(ctx, `CREATE SCHEMA jetsapi;
		CREATE TABLE `+LoginTable+` (login_role text PRIMARY KEY, password text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err = base.Exec(ctx, `INSERT INTO `+LoginTable+` VALUES ($1, 'pw')`, login); err != nil {
		t.Fatal(err)
	}
	stopAnswering.Store(true)

	saved := openTimeout
	openTimeout = 500 * time.Millisecond
	t.Cleanup(func() { openTimeout = saved })
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		pool, err := Open(ctx, base, Reader, 1)
		if pool != nil {
			pool.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Open succeeded on a server that never answers")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("Open returned after %v, want about %v", d, openTimeout)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Open did not return within 10 s of a 500 ms bound")
	}
}

// The bound is the one dbutils.OpenPool applies.
func TestOpenTimeoutIsOpenPools(t *testing.T) {
	if openTimeout != dbutils.OpenPoolTimeout {
		t.Errorf("openTimeout is %v, want dbutils.OpenPoolTimeout, %v", openTimeout, dbutils.OpenPoolTimeout)
	}
}
