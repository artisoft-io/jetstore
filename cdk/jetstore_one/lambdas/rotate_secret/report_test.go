package main

import (
	"errors"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	r := &rotation{}
	value := `{"username":"postgres","password":"p@ss w/rd%","host":"h","port":5432}`
	r.remember(value)
	r.remember("api-secret-value")
	for _, s := range []string{
		"connecting with " + value,
		"password is p@ss w/rd%",
		"postgresql://postgres:p%40ss+w%2Frd%25@h:5432/postgres",
		"postgresql://postgres:p%40ss%20w%2Frd%25@h:5432/postgres",
		"the key api-secret-value",
	} {
		got := r.redact(s)
		for _, secret := range []string{"p@ss w/rd%", "p%40ss", "api-secret-value"} {
			if strings.Contains(got, secret) {
				t.Errorf("redact(%q) = %q", s, got)
			}
		}
		if !strings.Contains(got, redacted) {
			t.Errorf("redact(%q) = %q, nothing redacted", s, got)
		}
	}
}

func TestParseDbCredentialsQuotesNothing(t *testing.T) {
	for _, value := range []string{`{"username":"u","password":"s3cr`, `not json s3cr3t`, `{"username":"u"}`} {
		_, err := parseDbCredentials(value)
		if err == nil || strings.Contains(err.Error(), "s3cr") {
			t.Errorf("%q: %v", value, err)
		}
	}
}

func TestReportedEvent(t *testing.T) {
	r := newRotation(nil, &RotateSecretEvent{Step: "setSecret",
		SecretId: "arn:aws:secretsmanager:us-east-1:000000000000:secret:" + testApiSecret + "-Z9", ClientRequestToken: "v9"})
	r.remember("the-api-key")
	e := r.reportedEvent(errors.New("while describing secret " + r.event.SecretId + ": the-api-key"))
	if e.Source != "rotate_secret" || e.Code != "secret_rotation_step_failed" || e.Severity != "error" {
		t.Errorf("%+v", e)
	}
	want := map[string]any{"secret_role": roleApi, "secret_name": testApiSecret + "-Z9", "step": "setSecret",
		"version_id": "v9", "revert": "not_attempted",
		"error": "while describing secret " + testApiSecret + "-Z9: " + redacted}
	for k, v := range want {
		if e.Details[k] != v {
			t.Errorf("details[%s] = %v, want %v", k, e.Details[k], v)
		}
	}
	if strings.Contains(e.Message, "000000000000") || strings.Contains(e.Message, "the-api-key") {
		t.Errorf("message: %s", e.Message)
	}
}
