package main

// What the rotation does in the database, given the values of the secrets.
// Nothing here calls Secrets Manager, so the tests run it against a scratch
// database.
//
// A value of the database secret is a JSON object with the database user's
// username and password, and the host and port (awsi.GetDsnFromJson).
//
// Every connection here is checked by connect, which logs in. From the pgx v5
// upgrade (2026-06-10, pgxpool.Connect became pgxpool.New) to 2026-12-17 the
// rotation opened its connections with pgxpool.New alone, which connects to
// nothing: it returns a pool whose first query connects. So the
// setSecret check "does the pending password already log in?" was always
// true, setSecret returned before changing the password, and every rotation of
// the database secret failed at testSecret, whose query did connect. The
// revert that followed then connected with the AWSPREVIOUS value, which did
// not log in either.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// connectTimeout bounds a login, so that a database that does not answer
// fails the step well inside the Lambda's three minutes.
const connectTimeout = 20 * time.Second

// dsnOf is the connection string of a database secret's value. A variable so
// that the tests point it at their scratch database.
var dsnOf = func(credentials string) (string, error) {
	return awsi.GetDsnFromJson(credentials, false, 1)
}

// dbCredentials are the user name and password of a database secret's value.
type dbCredentials struct {
	Username string
	Password string
}

// parseDbCredentials reads the user name and password of a database secret's
// value. Its errors say what is missing and quote nothing of the value: a JSON
// syntax error names the character it stopped at.
func parseDbCredentials(value string) (dbCredentials, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(value), &m); err != nil {
		return dbCredentials{}, errors.New("the database secret's value is not a JSON object")
	}
	username, _ := m["username"].(string)
	password, _ := m["password"].(string)
	if username == "" || password == "" {
		return dbCredentials{}, errors.New("the database secret's value has no username or no password")
	}
	return dbCredentials{Username: username, Password: password}, nil
}

// withPassword is the database secret's value with another password.
func withPassword(value, password string) (string, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(value), &m); err != nil {
		return "", errors.New("the database secret's value is not a JSON object")
	}
	m["password"] = password
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("while marshalling the database secret's value: %v", err)
	}
	return string(b), nil
}

// connect opens a pool with the database secret's value and logs in, closing
// the pool when the login fails.
func connect(ctx context.Context, credentials string) (*pgxpool.Pool, error) {
	if _, err := parseDbCredentials(credentials); err != nil {
		return nil, err
	}
	dsn, err := dsnOf(credentials)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err = pool.Ping(pctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// logsIn reports whether the database secret's value logs in, and why not.
func logsIn(ctx context.Context, credentials string) (bool, error) {
	pool, err := connect(ctx, credentials)
	if err != nil {
		return false, err
	}
	pool.Close()
	return true, nil
}

// setDbPassword makes the pending value's password the database user's,
// connecting with the current value. When the pending value already logs in
// there is nothing to do (a retried setSecret), and changed is false.
func setDbPassword(ctx context.Context, current, pending string) (changed bool, err error) {
	creds, err := parseDbCredentials(pending)
	if err != nil {
		return false, fmt.Errorf("pending value: %v", err)
	}
	if ok, _ := logsIn(ctx, pending); ok {
		return false, nil
	}
	pool, err := connect(ctx, current)
	if err != nil {
		return false, fmt.Errorf("while connecting to the database with the current value: %v", err)
	}
	defer pool.Close()
	if err = alterPassword(ctx, pool, creds); err != nil {
		return false, fmt.Errorf("error: failed to update the user password in database: %v", err)
	}
	return true, nil
}

// How a revert of the database password ended.
const (
	// revertRestored: the password was the pending one and is the current one
	// again.
	revertRestored = "restored"
	// revertNothingToDo: the pending value does not log in, so the password
	// was never changed and is still the current one.
	revertNothingToDo = "nothing_to_revert"
	// revertFailed: the pending value logs in and the current password could
	// not be put back.
	revertFailed = "failed"
)

// revertDbPassword puts the current value's password back after a failed
// testSecret. During a rotation the password to restore is AWSCURRENT's, and
// once setSecret has changed it the credential that logs in is AWSPENDING's,
// so the revert connects with the pending value. When the pending value does
// not log in, setSecret never changed the password and there is nothing to
// revert: that is not an error.
func revertDbPassword(ctx context.Context, current, pending string) (string, error) {
	creds, err := parseDbCredentials(current)
	if err != nil {
		return revertFailed, fmt.Errorf("current value: %v", err)
	}
	pool, err := connect(ctx, pending)
	if err != nil {
		return revertNothingToDo, nil
	}
	defer pool.Close()
	if err = alterPassword(ctx, pool, creds); err != nil {
		return revertFailed, err
	}
	return revertRestored, nil
}

// testDbConnection logs in with the pending value and runs a query.
func testDbConnection(ctx context.Context, pending string) error {
	pool, err := connect(ctx, pending)
	if err != nil {
		return fmt.Errorf("error: failed to test the database connection: %v", err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, "SELECT NOW()"); err != nil {
		return fmt.Errorf("error: failed to test the database connection: %v", err)
	}
	return nil
}

// alterPassword sets the password of creds.Username to creds.Password. ALTER
// USER takes no bind parameters, so the user name is quoted as an identifier
// and the password as a string literal (pgconn's EscapeString, which doubles
// a quote and requires standard_conforming_strings, under which a backslash
// is an ordinary character): any password is a literal, and none can end the
// statement.
func alterPassword(ctx context.Context, pool *pgxpool.Pool, creds dbCredentials) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	literal, err := conn.Conn().PgConn().EscapeString(creds.Password)
	if err != nil {
		return err
	}
	stmt := "ALTER USER " + pgx.Identifier{creds.Username}.Sanitize() + " PASSWORD '" + literal + "'"
	if _, err = conn.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("while setting the password of database user %s: %v", creds.Username, err)
	}
	return nil
}

// recordSecretRotation records in jetsapi.secret_rotation that secret
// rotated, connecting with the database secret's current value.
func recordSecretRotation(ctx context.Context, current, secret string) error {
	pool, err := connect(ctx, current)
	if err != nil {
		return fmt.Errorf("while connecting to the database to record the rotation: %v", err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx,
		"INSERT INTO jetsapi.secret_rotation (secret, last_update) VALUES ($1, DEFAULT)", secret)
	if err != nil {
		// Already got an entry, update it
		_, err = pool.Exec(ctx,
			"UPDATE jetsapi.secret_rotation SET last_update = DEFAULT WHERE secret = $1", secret)
		if err != nil {
			return fmt.Errorf("while updating last_update in secret_rotation table: %v", err)
		}
	}
	return nil
}
