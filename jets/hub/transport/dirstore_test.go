package transport_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/hub/transport/storetest"
)

func TestDirStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) transport.Store {
		s, err := transport.NewDirStore(filepath.Join(t.TempDir(), "hub"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// A listing returns a key a writer put outside the layout, so the reader can
// refuse it, and leaves out the directory store's own unfinished writes.
func TestDirStoreListsMalformedKeysAndNotItsTemporaryFiles(t *testing.T) {
	root := t.TempDir()
	s, _ := transport.NewDirStore(root)
	p, _ := transport.Prefix(transport.Address{Account: "111111111111", StackID: "spoke-1"}, transport.Telemetry)
	dir := filepath.Join(root, filepath.FromSlash(p))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"not-a-batch.json", ".tmp-123"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	good, _ := transport.TelemetryKey(transport.Address{Account: "111111111111", StackID: "spoke-1"}, transport.NewBatchName(time.Now()))
	if err := s.Put(context.Background(), good, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	keys, _, err := s.List(context.Background(), p, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0] != good || keys[1] != p+"not-a-batch.json" {
		t.Fatalf("List gave %v, want the batch and the malformed key, and no temporary file", keys)
	}
	if _, err := transport.ParseKey(keys[1]); err == nil {
		t.Error("ParseKey accepted the malformed key")
	}
}
