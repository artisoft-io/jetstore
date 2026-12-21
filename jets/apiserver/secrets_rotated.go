package main

import (
	"fmt"
	"log"
	"os"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/user"
)

// currentSecretValue reads a secret's current value from Secrets Manager. A
// variable so that the tests stand in for it, as dsnFromSecret
// (replace_pool.go) does for the database secret.
var currentSecretValue = awsi.GetCurrentSecretValue

// SecretsRotated reloads the secrets the apiserver holds after a rotation: the
// API secret that signs the JWT, the database connection, and the encryption
// key of git tokens and user passwords. Each is required: one that is not
// configured, or cannot be read, is an error, and what was reloaded before it
// stays reloaded.
//
// The database connection string is read by reconnectDsn, as the pg_hba.conf
// recovery reads it (reopenPool). Until 2026-12-20 this function read the
// secret itself, with awsi.GetDsnFromSecret, so the secret was read in two
// places and this one could not be tested without Secrets Manager.
func (server *Server) SecretsRotated() error {
	var err error
	log.Println("Secrets have rotated, refreshed cached values in ui container")

	// Refresh the api secret to sign the jwt token
	if *awsApiSecret != "" {
		*apiSecret, err = currentSecretValue(*awsApiSecret)
		if err != nil {
			err = fmt.Errorf("rotate secrets: while rotating secrets(2): %v", err)
			log.Println(err)
			return err
		}
		user.ApiSecret = *apiSecret
	} else {
		return fmt.Errorf("error: secrets rotated but AWS_API_SECRET not available to reload")
	}

	// Refresh the db connection. Without a database secret reconnectDsn would
	// give the start-up connection string, which no rotation changes, so that
	// stays an error here.
	if *awsDsnSecret != "" {
		dsn, err := reconnectDsn()
		if err != nil {
			err = fmt.Errorf("rotate secrets: %v", err)
			log.Println(err)
			return err
		}
		// Re-open the db connection: the new pool before the old is closed, the
		// runbook executor and the restricted logins with it (replacePool).
		if err = server.replacePool(dsn); err != nil {
			err = fmt.Errorf("rotate secrets: %v", err)
			log.Println(err)
			return err
		}
	} else {
		return fmt.Errorf("error: secrets rotated but JETS_DSN_SECRET not available to reload")
	}

	// Update encrypt key, used to encrypt git token and user passwords
	ecSecret := os.Getenv("JETS_ENCRYPTION_KEY_SECRET")
	if ecSecret != "" {
		user.JetsEncriptionKey, err = currentSecretValue(ecSecret)
		if err != nil {
			err = fmt.Errorf("rotate secrets: while getting JETS_ENCRYPTION_KEY_SECRET from aws secret: %v", err)
			log.Println(err)
			return err
		}
	} else {
		err = fmt.Errorf("error: secrets rotated but JETS_ENCRYPTION_KEY_SECRET not available to reload")
		log.Println(err)
		return err
	}
	return nil
}
