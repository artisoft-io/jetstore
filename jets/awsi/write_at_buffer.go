package awsi

import "sync"

// WriteAtBuffer is an in-memory io.WriterAt, for downloading an S3 object into
// memory with the transfer manager, whose parts arrive concurrently and out of
// order. It is safe to use concurrently.
//
// It replaces feature/s3/manager's WriteAtBuffer, which went with that
// deprecated package and has no counterpart in feature/s3/transfermanager. The
// behaviour is that one's: a write past the end grows the buffer to fit
// exactly, a gap is zero-filled, and overlapping writes overwrite.
type WriteAtBuffer struct {
	buf []byte
	m   sync.Mutex
}

// NewWriteAtBuffer returns a WriteAtBuffer that starts with buf. Give buf the
// expected size as its capacity and a length of 0 to avoid growing it; a
// non-zero length is kept as content.
func NewWriteAtBuffer(buf []byte) *WriteAtBuffer {
	return &WriteAtBuffer{buf: buf}
}

// WriteAt writes p at pos, growing the buffer when it ends past the content.
func (b *WriteAtBuffer) WriteAt(p []byte, pos int64) (int, error) {
	end := pos + int64(len(p))
	b.m.Lock()
	defer b.m.Unlock()
	if int64(len(b.buf)) < end {
		if int64(cap(b.buf)) < end {
			grown := make([]byte, end)
			copy(grown, b.buf)
			b.buf = grown
		}
		b.buf = b.buf[:end]
	}
	copy(b.buf[pos:], p)
	return len(p), nil
}

// Bytes returns what was written: the buffer up to the furthest byte written.
func (b *WriteAtBuffer) Bytes() []byte {
	b.m.Lock()
	defer b.m.Unlock()
	return b.buf
}
