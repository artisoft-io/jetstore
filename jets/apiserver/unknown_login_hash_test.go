package main

import (
	"testing"

	"github.com/artisoft-io/jetstore/jets/user"
	"golang.org/x/crypto/bcrypt"
)

// A sign-in for an unknown login must do a wrong password's bcrypt work, so what
// it compares against has to be a bcrypt hash, of the cost a stored password has.
// A test on the cost and not on a clock: comparing with anything else returns at
// once, whatever the machine.
func TestUnknownLoginCostsAPasswordCheck(t *testing.T) {
	stored, err := user.Hash("a stored password")
	if err != nil {
		t.Fatal(err)
	}
	want, err := bcrypt.Cost(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := bcrypt.Cost(unknownUserHash())
	if err != nil {
		t.Fatalf("what an unknown login is checked against is not a bcrypt hash: %v", err)
	}
	if got != want {
		t.Errorf("an unknown login costs %d, a stored password %d", got, want)
	}
	if err = bcrypt.CompareHashAndPassword(unknownUserHash(), []byte("x")); err != bcrypt.ErrMismatchedHashAndPassword {
		t.Errorf("comparing a password with it: %v, want a mismatch", err)
	}
}
