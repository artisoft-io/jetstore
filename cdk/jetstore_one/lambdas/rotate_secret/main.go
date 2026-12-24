package main

import (
	"context"
	"log"
	"os"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/aws/aws-lambda-go/lambda"
)

// Env variable:
// JETS_DSN_SECRET
// AWS_API_SECRET
// AWS_JETS_ADMIN_PWD_SECRET
// JETS_ENCRYPTION_KEY_SECRET
// JETS_REGION
// JETS_ADMIN_EMAIL (optional, the administrator's login, default admin)

// Lambda function to rotate secret
// Based on https://github.com/aws-samples/aws-secrets-manager-rotation-lambdas/blob/master/SecretsManagerRotationTemplate/lambda_function.py
//
// The files of the package:
//   - main.go: the environment and the handler;
//   - rotate.go: the four steps, reading and writing Secrets Manager through
//     secretStore;
//   - dbsecret.go: what the steps do in the database, given secret values;
//   - report.go: a failed step recorded as a failed job and in
//     jetsapi.reported_event.

var (
	jetsDnsSecret           string = os.Getenv("JETS_DSN_SECRET")
	awsApiSecret            string = os.Getenv("AWS_API_SECRET")
	awsJetsAdminPwdSecret   string = os.Getenv("AWS_JETS_ADMIN_PWD_SECRET")
	jetsEncryptionKeySecret string = os.Getenv("JETS_ENCRYPTION_KEY_SECRET")
	jetsAdminEmail          string = user.AdminLoginFromEnv()
)

// Input Event as json:
//
//	{
//		"Step" : "request.type",
//		"SecretId" : "string",
//		"ClientRequestToken" : "string",
//		"RotationToken" : "string"
//	}

type RotateSecretEvent struct {
	Step               string `json:"Step"`
	SecretId           string `json:"SecretId"`
	ClientRequestToken string `json:"ClientRequestToken"`
	RotationToken      string `json:"RotationToken"`
}

func handler(ctx context.Context, event RotateSecretEvent) error {
	if len(jetsDnsSecret) == 0 {
		log.Panic("Missing env var JETS_DSN_SECRET")
	}
	if len(awsApiSecret) == 0 {
		log.Panic("Missing env var AWS_API_SECRET")
	}
	if len(awsJetsAdminPwdSecret) == 0 {
		log.Panic("Missing env var AWS_JETS_ADMIN_PWD_SECRET")
	}
	if len(jetsEncryptionKeySecret) == 0 {
		log.Panic("Missing env var JETS_ENCRYPTION_KEY_SECRET")
	}

	log.Printf("RotateSecret Lambda Called for secret %s at step %s for version %s",
		event.SecretId, event.Step, event.ClientRequestToken)

	// Get the Secret Manager client. Without it the database secret cannot be
	// read either, so the failure cannot be reported: the log is the signal.
	smClient, err := awsi.NewSecretManagerClient()
	if err != nil {
		log.Printf("while creating the Secrets Manager client (not reported): %v", err)
		return err
	}
	return rotate(ctx, smClient, event)
}

func main() {
	utils.UseJetStoreLogger()
	lambda.Start(handler)
}
