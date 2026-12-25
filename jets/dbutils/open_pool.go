package dbutils

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenPoolTimeout bounds the login OpenPool makes, so that a database that does
// not answer fails the caller rather than waiting on the operating system's TCP
// timeout.
const OpenPoolTimeout = 20 * time.Second

// OpenPool opens a pool on dsn and logs in, closing the pool when the login
// fails. Use it where a nil error is taken to mean that the database answered
// and the credentials work: before a pool replaces one that works, or as the
// check that a password logs in.
//
// pgxpool.New connects to nothing: from pgx v5 it returns a pool whose first
// query connects, so its nil error says only that the connection string
// parses. pgxpool.Connect, which logged in, was its v4 name, and code written
// against v4 read pgxpool.New's error as a login (2026-06-10, the v5 upgrade):
// the secret rotation Lambda's setSecret, and the apiserver's and the Lambdas'
// pool swaps after a rotation, all until 2026-12-17. Where nothing is taken
// from the error but a pool to query, pgxpool.New is enough, and the first
// query's error is handled where it occurs.
func OpenPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	return OpenPoolConfig(ctx, cfg)
}

// OpenPoolConfig is OpenPool on a configuration made with pgxpool.ParseConfig.
func OpenPoolConfig(ctx context.Context, cfg *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, OpenPoolTimeout)
	defer cancel()
	if err = pool.Ping(pctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("while connecting to the database: %w", err)
	}
	return pool, nil
}
