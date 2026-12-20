package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DirStore is a Store over a directory, a key being a path under Root. It is for
// tests, the hub's writers' included: it keeps Store's promises (no overwrite,
// ordered listing after a key, the size bound) so a test against it holds for
// S3.
//
// Put writes a temporary file beside the key and links it into place, so a
// reader never sees half an object and a second Put of the same key fails
// whatever the timing. The temporary files start with tmpPrefix and are not
// listed.
type DirStore struct {
	Root string
}

// tmpPrefix starts the name of a file DirStore.Put has not linked into place yet.
const tmpPrefix = ".tmp-"

// NewDirStore returns a DirStore over root, which it creates if need be.
func NewDirStore(root string) (*DirStore, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("while creating the hub store directory: %w", err)
	}
	return &DirStore{Root: root}, nil
}

func (d *DirStore) path(key string) string {
	return filepath.Join(d.Root, filepath.FromSlash(key))
}

// Put implements Store.
func (d *DirStore) Put(ctx context.Context, key string, body []byte) error {
	if err := CheckPut(key, body); err != nil {
		return err
	}
	target := d.path(key)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("while creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return fmt.Errorf("while writing %s: %w", key, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return fmt.Errorf("while writing %s: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("while writing %s: %w", key, err)
	}
	// A hard link fails when the target exists, which is the refusal to overwrite.
	if err := os.Link(tmp.Name(), target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExists
		}
		return fmt.Errorf("while writing %s: %w", key, err)
	}
	return nil
}

// Get implements Store.
func (d *DirStore) Get(ctx context.Context, key string) ([]byte, error) {
	if _, err := ParseKey(key); err != nil {
		return nil, err
	}
	f, err := os.Open(d.path(key))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("while reading %s: %w", key, err)
	}
	defer f.Close()
	return ReadBounded(f)
}

// ReadBounded reads r whole, refusing with ErrTooLarge past MaxObjectBytes.
func ReadBounded(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxObjectBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxObjectBytes {
		return nil, ErrTooLarge
	}
	return b, nil
}

// List implements Store.
func (d *DirStore) List(ctx context.Context, prefix, after string, limit int) ([]string, bool, error) {
	limit, err := CheckList(prefix, after, limit)
	if err != nil {
		return nil, false, err
	}
	var keys []string
	base := d.path(prefix)
	err = filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == base {
				return fs.SkipAll
			}
			return err
		}
		if e.IsDir() || strings.HasPrefix(e.Name(), tmpPrefix) {
			return nil
		}
		rel, err := filepath.Rel(d.Root, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if strings.HasPrefix(key, prefix) && key > after {
			keys = append(keys, key)
		}
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("while listing %s: %w", prefix, err)
	}
	sort.Strings(keys)
	if len(keys) > limit {
		return keys[:limit], true, nil
	}
	return keys, false, nil
}
