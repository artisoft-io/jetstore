package main

import (
	"context"
	"fmt"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/dbutils"
)

// replacePool makes a pool on dsn the server's, after a secret rotation or to
// reconnect. It opens the new pool and logs in with it before closing the old,
// so a failure to open or to log in keeps the old pool rather than leaving the
// server with none, or with one that cannot log in. It points the runbook
// executor and the rules unit test executor at the new pool, which held the
// one they were started with and closed by this call (datatable.PoolReplaced),
// then reopens the restricted logins beside it, and closes the old pool last.
//
// Until 2026-12-17 (JM-816) it opened the new pool with pgxpool.New alone,
// which connects to nothing, so a database secret whose current value did not
// log in was swapped in: the reopening of the restricted logins then failed on
// it, after the old pool, whose open connections still worked, was closed.
func (server *Server) replacePool(dsn string) error {
	pool, err := dbutils.OpenPool(context.Background(), dsn)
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
