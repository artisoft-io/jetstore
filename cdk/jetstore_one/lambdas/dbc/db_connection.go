package dbc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Small component to hold a db connection that is refreshed when credential changes

// ENV VARIABLES:
// JETS_DSN_SECRET

type DbConnection struct {
	dbpool     *pgxpool.Pool
	dbPoolSize int
	lastCheck  time.Time
}

func NewDbConnection(poolSize int) (*DbConnection, error) {
	dbc := &DbConnection{
		dbPoolSize: poolSize,
		lastCheck:  time.Now(),
	}
	err := dbc.openDbConnection()
	return dbc, err
}

func (dbc *DbConnection) GetConnection() (*pgxpool.Pool, error) {
	if dbc == nil || dbc.dbpool == nil {
		return nil, fmt.Errorf("error: DbConnection not initialized or database connection is already released")
	}
	if time.Since(dbc.lastCheck) > time.Minute*time.Duration(5) {
		// Check if dsn secret was rotated
		var sqltm sql.NullTime
		secretHasRotated := false
		err := dbc.dbpool.QueryRow(context.Background(), "SELECT MAX(last_update) FROM jetsapi.secret_rotation").Scan(&sqltm)
		if err != nil {
			switch {
			case strings.Contains(err.Error(), "password authentication failed"):
				secretHasRotated = true
			case !errors.Is(err, pgx.ErrNoRows):
				return nil, fmt.Errorf("while querying last_update from secret_rotation table: %v", err)
			}
		}
		if sqltm.Valid && dbc.lastCheck.Before(sqltm.Time) {
			secretHasRotated = true
		}
		dbc.lastCheck = time.Now()
		if secretHasRotated {
			// re-open db connection
			err = dbc.openDbConnection()
			if err != nil {
				return nil, fmt.Errorf("while re-opening db connection after secret rotation: %v", err)
			}
		}
	}
	return dbc.dbpool, nil
}

func (dbc *DbConnection) openDbConnection() error {
	// Get the dsn from the aws secret
	dsn, err := awsi.GetDsnFromSecret(os.Getenv("JETS_DSN_SECRET"), usingSshTunnel(), dbc.dbPoolSize)
	if err != nil {
		return fmt.Errorf("while getting dsn from aws secret: %v", err)
	}
	return dbc.replacePool(dsn)
}

// replacePool makes a pool on dsn the connection's. The first pool, at a cold
// start, is opened with pgxpool.New, which connects to nothing: the handler's
// first query connects, and its error is handled there. A pool that replaces
// one, after a rotation, is opened and logged in with first, and only then is
// the old pool closed: a failure to open or to log in keeps the old pool, whose
// open connections may still work, and is returned.
//
// Until 2026-12-17 (JM-816) the old pool was closed first and its replacement
// opened with pgxpool.New too: a database secret whose current value did not
// log in replaced a working pool with one that could not log in, and the
// re-opening reported success.
func (dbc *DbConnection) replacePool(dsn string) error {
	open := dbutils.OpenPool
	if dbc.dbpool == nil {
		open = pgxpool.New
	}
	pool, err := open(context.Background(), dsn)
	if err != nil {
		return fmt.Errorf("while opening db connection: %v", err)
	}
	if dbc.dbpool != nil {
		dbc.dbpool.Close()
	}
	dbc.dbpool = pool
	return nil
}

func (dbc *DbConnection) ReleaseConnection() {
	if dbc.dbpool != nil {
		dbc.dbpool.Close()
		dbc.dbpool = nil
	}
}

// usingSshTunnel is the rule the local test driver and the Python node's handler
// already apply: when USING_SSH_TUNNEL is present the database is reached on
// localhost, through the tunnel, rather than at the host the secret names. No
// deployed function sets it, so a Lambda is unaffected; it is what lets the node
// image run on a workstation behind the Lambda Runtime Interface Emulator
// (docs/src/content/docs/developer/compute-pipes/how-to/run-a-pipeline-locally.md), where the RDS host is not
// reachable. Previously this was , so such a node could not connect.
func usingSshTunnel() bool {
	_, ok := os.LookupEnv("USING_SSH_TUNNEL")
	return ok
}
