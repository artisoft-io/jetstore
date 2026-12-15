package main

import (
	"context"
	"fmt"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/jackc/pgx/v5/pgxpool"
)

// replacePool makes a pool on dsn the server's, after a secret rotation or to
// reconnect. It opens the new pool before closing the old, so a failure to
// open keeps the old pool rather than leaving the server with none. It points
// the runbook executor and the rules unit test executor at the new pool, which
// held the one they were started with and closed by this call
// (datatable.PoolReplaced), then reopens the restricted logins beside it, and
// closes the old pool last.
func (server *Server) replacePool(dsn string) error {
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	old := server.dbpool
	server.dbpool = pool
	datatable.PoolReplaced(pool)
	if old != nil {
		defer old.Close()
	}
	// The restricted logins' pools copy this pool's connection settings, so
	// they are reopened with it.
	if err = datatable.EnsureRestrictedLogins(context.Background(), pool); err != nil {
		return fmt.Errorf("while re-opening the restricted database logins: %v", err)
	}
	return nil
}
