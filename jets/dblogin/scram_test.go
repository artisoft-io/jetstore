package dblogin

import (
	"encoding/base64"
	"strings"
	"testing"
)

// The verifier PostgreSQL 15 stored for the password "pencil" (CREATE ROLE ...
// PASSWORD 'pencil' under password_encryption scram-sha-256, read from
// pg_authid.rolpassword). From the same salt and iterations, the verifier
// computed here is the same string.
func TestScramVerifierMatchesPostgreSQL(t *testing.T) {
	const want = "SCRAM-SHA-256$4096:aQqxrJMNEOzIh/VoNmIDwQ==$" +
		"W+RPcqwf8l0Q235oPXWr0iSzESPULZznAD8RB7ZYEnc=:EJGAeV4aUX1RFbY3euDgp75K9CyDlaSULQA8MkT0fJY="
	salt, err := base64.StdEncoding.DecodeString("aQqxrJMNEOzIh/VoNmIDwQ==")
	if err != nil {
		t.Fatal(err)
	}
	got, err := scramVerifierWithSalt("pencil", salt, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("verifier of pencil:\n got %s\nwant %s", got, want)
	}
}

// ScramVerifier takes a fresh 16-byte salt each time, uses 4096 iterations,
// and does not carry the password.
func TestScramVerifierSaltsEachCall(t *testing.T) {
	const password = "a-Password_with'quote\\and$dollar"
	a, err := ScramVerifier(password)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ScramVerifier(password)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Error("two verifiers of one password are equal: the salt is not random")
	}
	if !strings.HasPrefix(a, "SCRAM-SHA-256$4096:") || strings.Contains(a, password) {
		t.Errorf("verifier %s", a)
	}
	salt := strings.SplitN(strings.SplitN(a, "$", 3)[1], ":", 2)[1]
	if raw, err := base64.StdEncoding.DecodeString(salt); err != nil || len(raw) != 16 {
		t.Errorf("salt %s: %d bytes, %v; want 16", salt, len(raw), err)
	}
	if strings.ContainsAny(a, "'\\") {
		t.Errorf("verifier %s holds a quote or a backslash", a)
	}
}

// A password that is not ASCII is refused, and the error does not quote it.
func TestScramVerifierRefusesANonASCIIPassword(t *testing.T) {
	_, err := ScramVerifier("mot-de-passe-é")
	if err == nil {
		t.Fatal("a password that is not ASCII was given a verifier")
	}
	if strings.Contains(err.Error(), "passe") {
		t.Errorf("the error quotes the password: %v", err)
	}
}
