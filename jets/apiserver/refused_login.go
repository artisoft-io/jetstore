package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// refusedLoginInterval is the least time between two checks of the secret
// rotation that a refused login asks for. A variable for the tests.
var refusedLoginInterval = time.Minute

// refusedLogins is signalled when the database refuses the password of a new
// connection of the server's pool. It holds one signal: refusals met while a
// check runs, or waits its turn, ask for one more check, not one each.
type refusedLogins chan struct{}

func newRefusedLogins() refusedLogins { return make(refusedLogins, 1) }

// watch makes cfg's new connections signal r when their password is refused.
// The restricted logins' pools copy cfg with a user of their own, whose
// password no rotation changes, so only cfg's user counts. A nil r watches
// nothing.
func (r refusedLogins) watch(cfg *pgxpool.Config) {
	if r != nil {
		cfg.ConnConfig.Tracer = &loginTracer{refused: r, user: cfg.ConnConfig.User}
	}
}

// loginTracer is a pgx tracer for the end of a connection only. pgx asks for a
// query tracer and looks for the connection tracer on it.
type loginTracer struct {
	refused refusedLogins
	user    string
}

type loginUserKey struct{}

func (t *loginTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (t *loginTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (t *loginTracer) TraceConnectStart(ctx context.Context, data pgx.TraceConnectStartData) context.Context {
	return context.WithValue(ctx, loginUserKey{}, data.ConnConfig.User)
}

func (t *loginTracer) TraceConnectEnd(ctx context.Context, data pgx.TraceConnectEndData) {
	var pgErr *pgconn.PgError
	if !errors.As(data.Err, &pgErr) || pgErr.Code != "28P01" || ctx.Value(loginUserKey{}) != t.user {
		return
	}
	select {
	case t.refused <- struct{}{}:
	default:
	}
}

// run runs check at once when the database refuses a login, and
// then at most once every refusedLoginInterval, until ctx is done. A refusal
// before the rotation is recorded, or whose check fails, is met again by the
// next connection, which asks for another check.
func (r refusedLogins) run(ctx context.Context, check func()) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r:
			check()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(refusedLoginInterval):
		}
	}
}
