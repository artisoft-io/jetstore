package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Store is the hub's bucket as the hub and its spokes see it. Two
// implementations: s3store.Store over S3, and DirStore over a directory, for
// tests.
//
// Every implementation refuses a key ParseKey refuses on Put and Get, and a
// prefix ValidateListPrefix refuses on List, before it reaches the bucket.
type Store interface {
	// Put writes body at key, and refuses with ErrExists when an object is
	// already there: no object is ever overwritten. A body over MaxObjectBytes
	// is refused with ErrTooLarge.
	Put(ctx context.Context, key string, body []byte) error
	// Get reads the object at key: ErrNotFound when there is none, ErrTooLarge
	// when it is over MaxObjectBytes.
	Get(ctx context.Context, key string) ([]byte, error)
	// List returns, in ascending order, up to limit keys under prefix that sort
	// after after (all of them when after is empty), and more is true when there
	// are others after the last one returned: list again with it as after.
	//
	// The keys are every key under the prefix, the malformed ones included, so a
	// reader parses each with ParseKey and can record the ones it refuses. A limit
	// of 0 means DefaultListLimit; more than MaxListLimit is refused.
	List(ctx context.Context, prefix, after string, limit int) (keys []string, more bool, err error)
}

// MaxObjectBytes bounds an object's size, written or read. A batch or a request
// is a few kilobytes; the bound keeps a hub from reading a spoke's mistake into
// memory whole.
const MaxObjectBytes = 8 << 20

// DefaultListLimit and MaxListLimit bound a List: S3 returns at most 1,000 keys a call.
const (
	DefaultListLimit = 1000
	MaxListLimit     = 1000
)

var (
	// ErrExists is Put's refusal to overwrite an object.
	ErrExists = errors.New("hub transport: an object is already at the key")
	// ErrNotFound is Get's answer for a key with no object.
	ErrNotFound = errors.New("hub transport: no object at the key")
	// ErrTooLarge is the refusal of an object over MaxObjectBytes.
	ErrTooLarge = fmt.Errorf("hub transport: the object is over %d bytes", MaxObjectBytes)
)

// CheckPut is what every Store checks before a Put.
func CheckPut(key string, body []byte) error {
	if _, err := ParseKey(key); err != nil {
		return err
	}
	if len(body) > MaxObjectBytes {
		return ErrTooLarge
	}
	return nil
}

// CheckList is what every Store checks before a List, and the limit it applies.
func CheckList(prefix, after string, limit int) (int, error) {
	if err := ValidateListPrefix(prefix); err != nil {
		return 0, err
	}
	if after != "" && !strings.HasPrefix(after, prefix) {
		return 0, fmt.Errorf("the key to list after, %q, is not under the prefix %q", after, prefix)
	}
	switch {
	case limit == 0:
		return DefaultListLimit, nil
	case limit < 0 || limit > MaxListLimit:
		return 0, fmt.Errorf("a list limit of %d is not between 1 and %d", limit, MaxListLimit)
	}
	return limit, nil
}
