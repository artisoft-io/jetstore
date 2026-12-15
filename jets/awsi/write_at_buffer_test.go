package awsi

import (
	"bytes"
	"sync"
	"testing"
)

// Parts written out of order and concurrently give the object, and the
// preallocated capacity is used rather than grown.
func TestWriteAtBufferAssemblesConcurrentParts(t *testing.T) {
	want := []byte("0123456789abcdefghij")
	w := NewWriteAtBuffer(make([]byte, 0, len(want)))
	backing := &w.buf[:1][0]
	var wg sync.WaitGroup
	for _, off := range []int{15, 0, 10, 5} {
		wg.Go(func() {
			if n, err := w.WriteAt(want[off:off+5], int64(off)); n != 5 || err != nil {
				t.Errorf("WriteAt(%d) = %d, %v", off, n, err)
			}
		})
	}
	wg.Wait()
	if got := w.Bytes(); !bytes.Equal(got, want) {
		t.Errorf("Bytes() = %q, want %q", got, want)
	}
	if &w.Bytes()[0] != backing {
		t.Error("the preallocated buffer was replaced, though it had the capacity")
	}
}

// A write past the capacity grows the buffer, keeps what was there, and
// zero-fills a gap; an overlapping write overwrites.
func TestWriteAtBufferGrowsAndOverwrites(t *testing.T) {
	w := NewWriteAtBuffer([]byte("ab"))
	if _, err := w.WriteAt([]byte("yz"), 4); err != nil {
		t.Fatal(err)
	}
	if got, want := w.Bytes(), []byte("ab\x00\x00yz"); !bytes.Equal(got, want) {
		t.Errorf("after a write past the end, Bytes() = %q, want %q", got, want)
	}
	if _, err := w.WriteAt([]byte("BC"), 1); err != nil {
		t.Fatal(err)
	}
	if got, want := w.Bytes(), []byte("aBC\x00yz"); !bytes.Equal(got, want) {
		t.Errorf("after an overlapping write, Bytes() = %q, want %q", got, want)
	}
	if got := NewWriteAtBuffer(nil).Bytes(); len(got) != 0 {
		t.Errorf("an unwritten buffer has %d bytes", len(got))
	}
}
