// Package transport moves the hub's objects between a spoke and its hub: the
// layout of the keys in the hub's bucket, a small Store over that bucket, and
// the deployment settings of either side.
//
// The hub's bucket has one prefix per spoke, under the spoke's AWS account:
//
//	spokes/<account>/<stack_id>/telemetry/<batch>.json       the spoke writes: a batch of contract records
//	spokes/<account>/<stack_id>/requests/<request_id>.json   the hub writes, the spoke reads: a request
//	spokes/<account>/<stack_id>/acks/<request_id>.json       the spoke writes: its answer to a request
//	spokes/<account>/<stack_id>/results/<request_id>.json    the spoke writes: a released result
//
// The account comes first so the bucket policy can grant every spoke its own
// prefix in three statements, whatever the number of spokes: a statement's
// resource names spokes/${aws:PrincipalAccount}/, which S3 fills in with the
// account of the caller, and which the caller cannot choose. One account holds
// at most one spoke (ParseSpokesJSON), so the account's prefix is the spoke's;
// a key under it naming another stack_id is the hub's ingestion's to refuse.
//
// Nothing listens on a spoke: a spoke reaches its hub's bucket over its own
// outbound connection and the hub only accepts writes into its bucket. No object
// is ever overwritten (Store.Put refuses), so a reader records what it has read
// and lists after it.
//
// This package imports nothing outside the standard library, so the CDK app can
// validate the settings with the code the apiserver runs. The S3 Store is in
// the s3store subpackage.
package transport

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// SpokesPrefix is the prefix every key in a hub's bucket starts with.
const SpokesPrefix = "spokes/"

// objectSuffix ends every object's key: each object is one JSON document.
const objectSuffix = ".json"

// Folder is one of the four folders under a spoke's prefix.
type Folder string

const (
	// Telemetry holds the spoke's batches of contract records.
	Telemetry Folder = "telemetry"
	// Requests holds the hub's requests to the spoke.
	Requests Folder = "requests"
	// Acks holds the spoke's answers to the requests: accepted, refused, or the run it started.
	Acks Folder = "acks"
	// Results holds the spoke's released results, one per request.
	Results Folder = "results"
)

// Folders lists the four folders, in the order the key layout gives them.
var Folders = []Folder{Telemetry, Requests, Acks, Results}

func (f Folder) valid() bool {
	switch f {
	case Telemetry, Requests, Acks, Results:
		return true
	}
	return false
}

// stackIDPattern is a stack_id: lower-case letters, digits and hyphens, starting
// with a letter or a digit, at most 40 characters. It is a path segment of every
// key and a value in a bucket policy, so nothing else is accepted.
var stackIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// ValidateStackID refuses a stack_id that does not match the fleet's pattern.
func ValidateStackID(stackID string) error {
	if !stackIDPattern.MatchString(stackID) {
		return fmt.Errorf("stack_id %q is not 1 to 40 lower-case letters, digits or hyphens starting with a letter or a digit", stackID)
	}
	return nil
}

// nameTimeLayout is the time part of a batch name or a request_id: RFC 3339's
// basic UTC form with milliseconds. Every field is fixed width, so names sort as
// strings in the order of their times.
const nameTimeLayout = "20060102T150405.000Z"

// nameSuffixBytes is the random part of a name, in bytes: 48 bits, so two names
// made in the same millisecond by one writer do not collide.
const nameSuffixBytes = 6

// namePattern is a batch name or a request_id: the time, a hyphen, 12 lower-case
// hexadecimal digits.
var namePattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{3}Z-[0-9a-f]{12}$`)

// NewName returns a new object name for the time now: a batch name, or a
// request_id. Names made later sort after names made earlier, to the
// millisecond; two in the same millisecond sort by their random part.
func NewName(now time.Time) string {
	b := make([]byte, nameSuffixBytes)
	// crypto/rand.Read does not fail on the platforms JetStore runs on, and
	// panics rather than return a short read.
	_, _ = rand.Read(b)
	return now.UTC().Format(nameTimeLayout) + "-" + hex.EncodeToString(b)
}

// NewBatchName returns the name of a new telemetry batch made at now.
func NewBatchName(now time.Time) string { return NewName(now) }

// NewRequestID returns the request_id of a new request made at now. A
// request_id is made like a batch name, so a spoke lists the requests after the
// last one it has read in the order the hub made them.
func NewRequestID(now time.Time) string { return NewName(now) }

// ValidateName refuses a batch name or a request_id that NewName could not have made.
func ValidateName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%q is not a hub object name (a UTC time as %s, a hyphen and 12 hexadecimal digits)", name, nameTimeLayout)
	}
	if _, err := time.Parse(nameTimeLayout, name[:len(nameTimeLayout)]); err != nil {
		return fmt.Errorf("%q is not a hub object name: %v", name, err)
	}
	return nil
}

// NameTime returns the time a name was made at, to the millisecond.
func NameTime(name string) (time.Time, error) {
	if err := ValidateName(name); err != nil {
		return time.Time{}, err
	}
	return time.Parse(nameTimeLayout, name[:len(nameTimeLayout)])
}

// ValidateAccount refuses an account that is not a 12-digit AWS account id.
func ValidateAccount(account string) error {
	if !accountPattern.MatchString(account) {
		return fmt.Errorf("account %q is not a 12-digit AWS account id", account)
	}
	return nil
}

// Address is where a spoke's objects are in its hub's bucket: its AWS account
// and its stack_id. Both are needed, and a stack_id may be twelve digits, so
// the two travel together rather than as two strings that could be swapped.
type Address struct {
	Account string
	StackID string
}

// Validate refuses an address whose account or stack_id is malformed.
func (a Address) Validate() error {
	if err := ValidateAccount(a.Account); err != nil {
		return err
	}
	return ValidateStackID(a.StackID)
}

func (a Address) String() string { return a.Account + "/" + a.StackID }

// AccountPrefix is the prefix of every object under one account: spokes/<account>/.
// It holds one spoke's prefix, and whatever else that account wrote.
func AccountPrefix(account string) (string, error) {
	if err := ValidateAccount(account); err != nil {
		return "", err
	}
	return SpokesPrefix + account + "/", nil
}

// SpokePrefix is the prefix of every object of one spoke: spokes/<account>/<stack_id>/.
func SpokePrefix(a Address) (string, error) {
	if err := a.Validate(); err != nil {
		return "", err
	}
	return SpokesPrefix + a.Account + "/" + a.StackID + "/", nil
}

// Prefix is the prefix of one folder of one spoke, to list: spokes/<account>/<stack_id>/<folder>/.
func Prefix(a Address, folder Folder) (string, error) {
	p, err := SpokePrefix(a)
	if err != nil {
		return "", err
	}
	if !folder.valid() {
		return "", fmt.Errorf("%q is not a folder of a spoke's prefix", folder)
	}
	return p + string(folder) + "/", nil
}

// Key is the key of the object name in one folder of one spoke.
func Key(a Address, folder Folder, name string) (string, error) {
	p, err := Prefix(a, folder)
	if err != nil {
		return "", err
	}
	if err := ValidateName(name); err != nil {
		return "", err
	}
	return p + name + objectSuffix, nil
}

// TelemetryKey is the key of a telemetry batch.
func TelemetryKey(a Address, batch string) (string, error) { return Key(a, Telemetry, batch) }

// RequestKey is the key of a request.
func RequestKey(a Address, requestID string) (string, error) { return Key(a, Requests, requestID) }

// AckKey is the key of the spoke's answer to a request.
func AckKey(a Address, requestID string) (string, error) { return Key(a, Acks, requestID) }

// ResultKey is the key of the spoke's released result for a request.
func ResultKey(a Address, requestID string) (string, error) { return Key(a, Results, requestID) }

// ObjectKey is a key of the layout, split into its parts.
type ObjectKey struct {
	Account string
	StackID string
	Folder  Folder
	// Name is the batch name or the request_id, without the .json suffix.
	Name string
}

// Address is the key's spoke.
func (k ObjectKey) Address() Address { return Address{Account: k.Account, StackID: k.StackID} }

// ErrMalformedKey is the error ParseKey returns, wrapped, for a key outside the layout.
var ErrMalformedKey = errors.New("not a key of the hub's layout")

// ParseKey splits a key into its account, stack_id, folder and name, and refuses any key
// the layout does not make. A listing returns every key under its prefix, and a
// writer could put an object at any key its grant covers, so a reader parses
// each listed key before it reads the object.
func ParseKey(key string) (ObjectKey, error) {
	rest, ok := strings.CutPrefix(key, SpokesPrefix)
	if !ok {
		return ObjectKey{}, fmt.Errorf("%w: it does not start with %s", ErrMalformedKey, SpokesPrefix)
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 4 {
		return ObjectKey{}, fmt.Errorf("%w: it is not spokes/<account>/<stack_id>/<folder>/<name>%s", ErrMalformedKey, objectSuffix)
	}
	out := ObjectKey{Account: parts[0], StackID: parts[1], Folder: Folder(parts[2])}
	if err := out.Address().Validate(); err != nil {
		return ObjectKey{}, fmt.Errorf("%w: %v", ErrMalformedKey, err)
	}
	if !out.Folder.valid() {
		return ObjectKey{}, fmt.Errorf("%w: %q is not a folder of a spoke's prefix", ErrMalformedKey, parts[2])
	}
	name, ok := strings.CutSuffix(parts[3], objectSuffix)
	if !ok {
		return ObjectKey{}, fmt.Errorf("%w: it does not end with %s", ErrMalformedKey, objectSuffix)
	}
	if err := ValidateName(name); err != nil {
		return ObjectKey{}, fmt.Errorf("%w: %v", ErrMalformedKey, err)
	}
	out.Name = name
	return out, nil
}

// ValidateListPrefix refuses a prefix to list that is not spokes/, an
// account's prefix, a spoke's prefix, or one of a spoke's folders.
func ValidateListPrefix(prefix string) error {
	if prefix == SpokesPrefix {
		return nil
	}
	rest, ok := strings.CutPrefix(prefix, SpokesPrefix)
	if !ok || !strings.HasSuffix(rest, "/") {
		return fmt.Errorf("%q is not a prefix of the hub's layout", prefix)
	}
	parts := strings.Split(strings.TrimSuffix(rest, "/"), "/")
	if len(parts) > 3 {
		return fmt.Errorf("%q is not a prefix of the hub's layout", prefix)
	}
	if err := ValidateAccount(parts[0]); err != nil {
		return fmt.Errorf("%q is not a prefix of the hub's layout: %v", prefix, err)
	}
	if len(parts) >= 2 {
		if err := ValidateStackID(parts[1]); err != nil {
			return fmt.Errorf("%q is not a prefix of the hub's layout: %v", prefix, err)
		}
	}
	if len(parts) == 3 && !Folder(parts[2]).valid() {
		return fmt.Errorf("%q is not a prefix of the hub's layout: %q is not a folder", prefix, parts[2])
	}
	return nil
}
