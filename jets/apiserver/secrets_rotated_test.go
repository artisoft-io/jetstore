package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

// The hourly reload after a rotation reads the database connection string
// through reconnectDsn, so through dsnFromSecret: the secret's current value
// replaces the pool. A database secret that cannot be read keeps the old pool
// and reloads nothing after it, and an apiserver with no database secret is
// still an error, with no secret read.
func TestSecretsRotatedReadsTheDatabaseSecretThroughReconnectDsn(t *testing.T) {
	base := purgetest.DB(t, "apiserver_secrets_rotated")
	t.Cleanup(datatable.CloseRestrictedLogins)
	good := base.Config().ConnString()

	savedDsn, savedDsnSecret, savedRead := *dsn, *awsDsnSecret, dsnFromSecret
	savedApi, savedAwsApi, savedValue := *apiSecret, *awsApiSecret, currentSecretValue
	savedUserApi, savedKey := user.ApiSecret, user.JetsEncriptionKey
	t.Cleanup(func() {
		*dsn, *awsDsnSecret, dsnFromSecret = savedDsn, savedDsnSecret, savedRead
		*apiSecret, *awsApiSecret, currentSecretValue = savedApi, savedAwsApi, savedValue
		user.ApiSecret, user.JetsEncriptionKey = savedUserApi, savedKey
	})
	*awsApiSecret = "apiSecretName"
	t.Setenv("JETS_ENCRYPTION_KEY_SECRET", "keySecretName")
	values := map[string]string{"apiSecretName": "the-rotated-api-secret", "keySecretName": "the-rotated-key"}
	var valueReads []string
	currentSecretValue = func(name string) (string, error) {
		valueReads = append(valueReads, name)
		v, ok := values[name]
		if !ok {
			t.Errorf("read secret %q", name)
			return "", errors.New("no such secret")
		}
		return v, nil
	}
	dsnReads := 0
	dsnFromSecret = func(secret string, _ bool, _ int) (string, error) {
		dsnReads++
		if secret != "dbSecret" {
			t.Errorf("read database secret %q, want dbSecret", secret)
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

	// Every secret configured: each is reloaded, the database one by dsnFromSecret.
	*dsn, *awsDsnSecret = "postgres://the-start-up-dsn-is-not-read", "dbSecret"
	server := newServer()
	old := server.dbpool
	if err := server.SecretsRotated(); err != nil {
		t.Fatalf("reloading the rotated secrets: %v", err)
	}
	t.Cleanup(server.dbpool.Close)
	if dsnReads != 1 || server.dbpool == old {
		t.Fatalf("the database secret was read %d times and the pool replaced: %v; want once, and replaced",
			dsnReads, server.dbpool != old)
	}
	if user.ApiSecret != "the-rotated-api-secret" || user.JetsEncriptionKey != "the-rotated-key" {
		t.Errorf("the API secret and the encryption key were not reloaded: %q, %q", user.ApiSecret, user.JetsEncriptionKey)
	}

	// A database secret that cannot be read: the old pool stays, the error says
	// so, and the encryption key, reloaded after it, is not read.
	dsnFromSecret = func(string, bool, int) (string, error) { return "", errors.New("no access to the secret") }
	valueReads = nil
	server = newServer()
	old = server.dbpool
	err := server.SecretsRotated()
	if err == nil || !strings.Contains(err.Error(), "rotate secrets: while getting dsn from aws secret: no access to the secret") {
		t.Fatalf("a database secret that cannot be read: %v", err)
	}
	if server.dbpool != old {
		t.Fatal("a database secret that cannot be read replaced the pool")
	}
	if strings.Join(valueReads, ",") != "apiSecretName" {
		t.Errorf("secrets read: %v, want the API secret alone", valueReads)
	}

	// No database secret: an error, as before, and no secret read.
	dsnFromSecret = func(string, bool, int) (string, error) {
		t.Error("the database secret was read when the apiserver has none")
		return "", errors.New("no secret")
	}
	*dsn, *awsDsnSecret = good, ""
	server = newServer()
	old = server.dbpool
	if err := server.SecretsRotated(); err == nil || !strings.Contains(err.Error(), "JETS_DSN_SECRET not available to reload") {
		t.Fatalf("no database secret: %v", err)
	}
	if server.dbpool != old {
		t.Fatal("with no database secret the pool was replaced")
	}
}
