package main

import (
	"context"
	"fmt"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// replacePool makes a pool on dsn the server's, after a secret rotation or to
// reconnect. It opens the new pool and logs in with it before closing the old,
// so a failure to open or to log in keeps the old pool rather than leaving the
// server with none, or with one that cannot log in. It points the runbook
// executor and the rules unit test executor at the new pool, which held the
// one they were started with and closed by this call (datatable.PoolReplaced),
// then reopens the restricted logins beside it, and closes the old pool last.
//
// Until 2026-12-17 it opened the new pool with pgxpool.New alone,
// which connects to nothing, so a database secret whose current value did not
// log in was swapped in: the reopening of the restricted logins then failed on
// it, after the old pool, whose open connections still worked, was closed.
func (server *Server) replacePool(dsn string) error {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	server.refusedLogins.watch(cfg)
	pool, err := dbutils.OpenPoolConfig(context.Background(), cfg)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	// One replacement at a time: a sign-in, the hourly check and a refused login
	// may each ask for one. The old pool is closed after the lock is released,
	// since closing waits for the queries still running on it.
	server.replacingPool.Lock()
	old := server.dbpool
	server.dbpool = pool
	datatable.PoolReplaced(pool)
	if old != nil {
		defer old.Close()
	}
	defer server.replacingPool.Unlock()
	// The restricted logins' pools copy this pool's connection settings, so
	// they are reopened with it.
	if err = datatable.EnsureRestrictedLogins(context.Background(), pool); err != nil {
		return fmt.Errorf("while re-opening the restricted database logins: %v", err)
	}
	return nil
}

// dsnFromSecret reads the connection string from the database secret's current
// value. A variable so that the tests stand in for Secrets Manager.
var dsnFromSecret = awsi.GetDsnFromSecret

// reconnectDsn is the connection string to reconnect with: the database
// secret's current value when the apiserver reads its credentials from a
// secret (-awsDsnSecret or JETS_DSN_SECRET), which a rotation changes, and
// otherwise the connection string it started with (-dsn, JETS_DSN_URI_VALUE or
// JETS_DSN_JSON_VALUE), which nothing changes.
func reconnectDsn() (string, error) {
	if *awsDsnSecret == "" {
		return *dsn, nil
	}
	d, err := dsnFromSecret(*awsDsnSecret, *usingSshTunnel, *dbPoolSize)
	if err != nil {
		return "", fmt.Errorf("while getting dsn from aws secret: %v", err)
	}
	return d, nil
}

// reopenPool replaces the server's pool with one on reconnectDsn
// (replacePool), as the recovery from a pg_hba.conf error in
// GetLastSecretRotation does. Until 2026-12-19 that recovery reopened with the
// connection string read at start-up, which after a rotation of the database
// secret carries the old password, so it could not log in: before replacePool
// logged in first it swapped in a pool that failed every query, and since, it
// kept the old pool and failed.
func (server *Server) reopenPool() error {
	d, err := reconnectDsn()
	if err != nil {
		return err
	}
	return server.replacePool(d)
}
