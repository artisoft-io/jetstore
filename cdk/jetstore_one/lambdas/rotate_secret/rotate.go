package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"

	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/jackc/pgx/v5/pgxpool"
)

// secretStore is what the rotation needs of Secrets Manager. It is
// *awsi.SecretManagerClient in the Lambda and a fake in the tests.
type secretStore interface {
	DescribeSecret(secret string) (*secretsmanager.DescribeSecretOutput, error)
	GetSecretValue(secret, label string) (string, error)
	GetCurrentSecretValue(secret string) (string, error)
	GetRandomPassword(excludeCharacters string, length int) (string, error)
	PutSecretValue(secret, value, stageLabel, clientRequestToken string) error
	UpdateSecretVersionStage(secret, stageLabel, moveToVersion, removeFromVersion string) error
}

// The roles of the four secrets, as a reported event names them.
const (
	roleDatabase      = "database"
	roleApi           = "api"
	roleAdminPassword = "admin_password"
	roleEncryptionKey = "encryption_key"
	roleUnknown       = "unknown"
)

// rotation is one invocation of the Lambda: one step of one secret's
// rotation.
type rotation struct {
	sm    secretStore
	event *RotateSecretEvent
	// secret is the name of the secret being rotated, from the environment;
	// it is what jetsapi.secret_rotation records. Empty when the event names
	// none of the four.
	secret string
	role   string
	// values are the secret values read so far, which no log line or report
	// may carry (redact).
	values []string
	// revert is how the database password's revert ended, at a failed test of
	// the database secret; empty when none was tried.
	revert string
	// revertErr is why the revert failed, when it did.
	revertErr error
}

func newRotation(sm secretStore, event *RotateSecretEvent) *rotation {
	r := &rotation{sm: sm, event: event, role: roleUnknown}
	switch {
	case strings.Contains(event.SecretId, jetsDnsSecret):
		r.secret, r.role = jetsDnsSecret, roleDatabase
	case strings.Contains(event.SecretId, awsApiSecret):
		r.secret, r.role = awsApiSecret, roleApi
	case strings.Contains(event.SecretId, awsJetsAdminPwdSecret):
		r.secret, r.role = awsJetsAdminPwdSecret, roleAdminPassword
	case strings.Contains(event.SecretId, jetsEncryptionKeySecret):
		r.secret, r.role = jetsEncryptionKeySecret, roleEncryptionKey
	}
	return r
}

// rotate runs the event's step. A step that fails is recorded as a failed job
// and in jetsapi.reported_event (report.go) and its error returned, so
// Secrets Manager records the failure and tries again; a record that cannot be
// written is logged and changes nothing the step returns.
func rotate(ctx context.Context, sm secretStore, event RotateSecretEvent) (err error) {
	r := newRotation(sm, &event)
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic while rotating secret %s at step %s: %v", event.SecretId, event.Step, p)
		}
		if err != nil {
			// The error returned is redacted too: Secrets Manager and the
			// Lambda runtime log it.
			err = fmt.Errorf("%s", r.redact(err.Error()))
			log.Printf("Rotation of secret %s failed at step %s: %v", event.SecretId, event.Step, err)
			r.report(ctx, err)
		}
	}()
	return r.run(ctx)
}

// value reads a version of a secret, and remembers it so that it is redacted.
func (r *rotation) value(secret, label string) (string, error) {
	v, err := r.sm.GetSecretValue(secret, label)
	if err == nil {
		r.remember(v)
	}
	return v, err
}

// currentValue reads the current version of a secret, and remembers it.
func (r *rotation) currentValue(secret string) (string, error) {
	v, err := r.sm.GetCurrentSecretValue(secret)
	if err == nil {
		r.remember(v)
	}
	return v, err
}

func (r *rotation) run(ctx context.Context) error {
	event := r.event
	if r.role == roleUnknown {
		return fmt.Errorf("error: unknown secret %s to rotate", event.SecretId)
	}

	// Make sure the version is staged correctly
	secretInfo, err := r.sm.DescribeSecret(event.SecretId)
	if err != nil {
		return fmt.Errorf("while describing secret %s: %v", event.SecretId, err)
	}
	if secretInfo.RotationEnabled == nil || !*secretInfo.RotationEnabled {
		return fmt.Errorf("error: secret %s is not enabled for rotation", event.SecretId)
	}
	// Get the version with the label of event.ClientRequestToken
	stageLabels := secretInfo.VersionIdsToStages[event.ClientRequestToken]
	if len(stageLabels) == 0 {
		return fmt.Errorf("error: secret %s at version %s does not have stage labels", event.SecretId, event.ClientRequestToken)
	}

	// Check if secret version is already AWSCURRENT
	hasPending := false
	for _, label := range stageLabels {
		if label == "AWSCURRENT" {
			log.Printf("Secret version %s already set as AWSCURRENT for secret %s.", event.ClientRequestToken, event.SecretId)
			return nil
		}
		if label == "AWSPENDING" {
			hasPending = true
		}
	}
	// Make sure the secret version in the AWSPENDING
	if !hasPending {
		return fmt.Errorf("secret version %s not set as AWSPENDING for rotation of secret %s", event.ClientRequestToken,
			event.SecretId)
	}

	switch event.Step {
	case "create_secret", "createSecret":
		return r.createSecret()

	case "set_secret", "setSecret":
		return r.setSecret(ctx)

	case "test_secret", "testSecret":
		err = r.testSecret(ctx)
		if err != nil && r.role == roleDatabase {
			r.revertDbPassword(ctx, err)
		}
		return err

	case "finish_secret", "finishSecret":
		// Get the AWSCURRENT version of the secret
		for version, labels := range secretInfo.VersionIdsToStages {
			for _, label := range labels {
				if label == "AWSCURRENT" {
					log.Printf("Move AWSPENDING version to AWSCURRENT for secret %s.", event.SecretId)
					err = r.sm.UpdateSecretVersionStage(event.SecretId, "AWSCURRENT", event.ClientRequestToken, version)
					if err != nil {
						return fmt.Errorf("while moving the AWSPENDING version as AWSCURRENT for secret %s: %v", event.SecretId, err)
					}
					// Update database with last update time
					return r.recordSecretRotation(ctx)
				}
			}
		}
		return fmt.Errorf("error: AWSCURRENT version not found for secret %s", event.SecretId)

	default:
		return fmt.Errorf("error: unknown step %s while rotating secret %s", event.Step, event.SecretId)
	}
}

func (r *rotation) createSecret() error {
	event := r.event
	// Make sure the current secret exists
	currentValue, err := r.currentValue(event.SecretId)
	if err != nil {
		return fmt.Errorf("while getting current value of secret %s: %v", event.SecretId, err)
	}
	// Now try to get the secret version, if that fails, put a new secret
	if _, err = r.value(event.SecretId, "AWSPENDING"); err == nil {
		return nil
	}
	log.Printf("Creating a pending value for secret %s", event.SecretId)
	var pendingValue string
	switch r.role {
	case roleDatabase:
		// Get a new password
		password, err := r.sm.GetRandomPassword(" %+~`#$&*()|[]{}:;<>?!'/@\"\\", 30)
		if err != nil {
			return fmt.Errorf("while generating new password for secret %s: %v", event.SecretId, err)
		}
		r.remember(password)
		pendingValue, err = withPassword(currentValue, password)
		if err != nil {
			return fmt.Errorf("current value of secret %s: %v", event.SecretId, err)
		}

	case roleApi, roleAdminPassword:
		pendingValue, err = r.sm.GetRandomPassword(" ", 15)
		if err != nil {
			return fmt.Errorf("while GetRandomPassword for secret %s: %v", event.SecretId, err)
		}

	case roleEncryptionKey:
		pendingValue, err = r.sm.GetRandomPassword(" !\"#$%&'()*+,./:;<=>?@[\\]^_`{|}~", 32)
		if err != nil {
			return fmt.Errorf("while GetRandomPassword for secret %s: %v", event.SecretId, err)
		}
	}
	r.remember(pendingValue)

	// Put the secret in aws secret manager
	err = r.sm.PutSecretValue(event.SecretId, pendingValue, "AWSPENDING", event.ClientRequestToken)
	if err != nil {
		return fmt.Errorf("while calling PutSecretValue for secret %s: %v", event.SecretId, err)
	}
	return nil
}

// setSecret applies the pending value: the database user's password when
// rotating the database secret, the administrator's password hash when
// rotating the admin password, the git tokens re-encrypted when rotating the
// encryption key. The API secret has nothing in the database.
func (r *rotation) setSecret(ctx context.Context) error {
	event := r.event
	pendingValue, err := r.value(event.SecretId, "AWSPENDING")
	if err != nil {
		return fmt.Errorf("while getting pending value of secret %s: %v", event.SecretId, err)
	}
	if r.role == roleApi {
		return nil
	}
	// The current value of the database credentials
	currentDsn, err := r.currentValue(jetsDnsSecret)
	if err != nil {
		return fmt.Errorf("while getting current value of secret %s: %v", jetsDnsSecret, err)
	}

	switch r.role {
	case roleDatabase:
		changed, err := setDbPassword(ctx, currentDsn, pendingValue)
		if err != nil {
			return fmt.Errorf("set_secret: secret %s: %v", event.SecretId, err)
		}
		if !changed {
			log.Printf("set_secret: AWSPENDING secret is already set as password in PostgreSQL DB for secret %s", event.SecretId)
		} else {
			log.Printf("set_secret: the database password is now the AWSPENDING value of secret %s", event.SecretId)
		}
		return nil

	case roleAdminPassword:
		dbpool, err := connect(ctx, currentDsn)
		if err != nil {
			return fmt.Errorf("while connecting to the database with the current value of secret %s: %v", jetsDnsSecret, err)
		}
		defer dbpool.Close()
		// Update jets admin password in database
		// hash the password
		hashedPassword, err := user.Hash(pendingValue)
		if err != nil {
			return fmt.Errorf("while hashing admin password (secret %s): %v", event.SecretId, err)
		}
		stmt := "UPDATE jetsapi.users SET password = $1 WHERE user_email = $2"
		_, err = dbpool.Exec(ctx, stmt, string(hashedPassword), jetsAdminEmail)
		if err != nil {
			return fmt.Errorf("while updating admin password in db (secret %s): %v", event.SecretId, err)
		}

	case roleEncryptionKey:
		currentValue, err := r.currentValue(event.SecretId)
		if err != nil {
			return fmt.Errorf("while getting current value of secret %s: %v", event.SecretId, err)
		}
		dbpool, err := connect(ctx, currentDsn)
		if err != nil {
			return fmt.Errorf("while connecting to the database with the current value of secret %s: %v", jetsDnsSecret, err)
		}
		defer dbpool.Close()
		return updateEncryptedToken(ctx, dbpool, pendingValue, currentValue)
	}
	return nil
}

// testSecret connects to the database with a pending database secret; the
// other three have nothing to test.
func (r *rotation) testSecret(ctx context.Context) error {
	if r.role != roleDatabase {
		return nil
	}
	pendingValue, err := r.value(r.event.SecretId, "AWSPENDING")
	if err != nil {
		return fmt.Errorf("while getting pending value of secret %s: %v", r.event.SecretId, err)
	}
	return testDbConnection(ctx, pendingValue)
}

// revertDbPassword puts back the current password after a failed test of the
// database secret (dbsecret.go's revertDbPassword says how). How it ended is
// kept for the report; it never changes what the step returns, which is the
// test's error.
func (r *rotation) revertDbPassword(ctx context.Context, testErr error) {
	log.Printf("Failed to test secret %s: %v", r.event.SecretId, r.redact(testErr.Error()))
	log.Println("Reverting the database password to the AWSCURRENT value")
	currentDsn, err := r.currentValue(r.event.SecretId)
	if err != nil {
		r.revert, r.revertErr = revertFailed,
			fmt.Errorf("while getting current value of secret %s: %v", r.event.SecretId, err)
	} else {
		var pendingDsn string
		pendingDsn, err = r.value(r.event.SecretId, "AWSPENDING")
		if err != nil {
			r.revert, r.revertErr = revertFailed,
				fmt.Errorf("while getting pending value of secret %s: %v", r.event.SecretId, err)
		} else {
			r.revert, r.revertErr = revertDbPassword(ctx, currentDsn, pendingDsn)
		}
	}
	switch r.revert {
	case revertRestored:
		log.Println("Reverted: the database password is the AWSCURRENT value again")
	case revertNothingToDo:
		log.Println("Nothing to revert: the AWSPENDING value does not log in, so the database password was never changed")
	default:
		log.Printf("error: failed to revert the user password in database: %s", r.redact(r.revertErr.Error()))
	}
}

func updateEncryptedToken(ctx context.Context, dbpool *pgxpool.Pool, encryptKey, decryptKey string) error {
	// Decrypt and re-encrypt the git tokens in database
	// Get the current encrypted values
	gitUserTokens, err := getGitTokens(ctx, dbpool)
	if err != nil {
		return err
	}
	if len(gitUserTokens) > 0 {
		return updateGitTokens(ctx, dbpool, encryptKey, decryptKey, gitUserTokens)
	}
	return nil
}

func getGitTokens(ctx context.Context, dbpool *pgxpool.Pool) (gitUserTokens map[string]string, err error) {
	gitUserTokens = make(map[string]string)
	rows, err := dbpool.Query(ctx, "SELECT git_token, user_email FROM jetsapi.users")
	if err != nil {
		err = fmt.Errorf("while querying git_token from users table: %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		// scan the row
		var token, user sql.NullString
		if err = rows.Scan(&token, &user); err != nil {
			err = fmt.Errorf("while scanning users table: %v", err)
			return
		}
		if token.Valid && len(token.String) > 0 && user.Valid {
			gitUserTokens[user.String] = token.String
		}
	}
	err = rows.Err()
	return
}

func updateGitTokens(ctx context.Context, dbpool *pgxpool.Pool, encryptKey, decryptKey string, gitUserTokens map[string]string) error {
	stmt := "UPDATE jetsapi.users SET git_token = $1 WHERE user_email = $2"
	for userEmail, token := range gitUserTokens {
		tok, err := user.DecryptValue(token, decryptKey)
		if err != nil {
			log.Printf("while decrypting user git token: %v, skipping user %s", err, userEmail)
			continue
		}
		token, err = user.EncryptValue(tok, encryptKey)
		if err != nil {
			return fmt.Errorf("while encrypting user git token: %v", err)
		}
		// put it back in the database
		_, err = dbpool.Exec(ctx, stmt, token, userEmail)
		if err != nil {
			return fmt.Errorf("while updating git_token in db: %v", err)
		}
	}
	return nil
}

// recordSecretRotation puts a record in the secret_rotation table, which is
// how the running processes learn of the rotation. For the database secret it
// runs after AWSCURRENT has moved, so it connects with the new value.
func (r *rotation) recordSecretRotation(ctx context.Context) error {
	currentDsn, err := r.currentValue(jetsDnsSecret)
	if err != nil {
		return fmt.Errorf("while getting current value of secret %s: %v", jetsDnsSecret, err)
	}
	return recordSecretRotation(ctx, currentDsn, r.secret)
}
