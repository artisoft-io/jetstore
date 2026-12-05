package segmented

// Sink receives the records of one file. Parse writes every record with
// Write while it reads, then calls Commit when the file is accepted or Discard
// when it is rejected, exactly once. **A sink makes nothing visible before
// Commit**: that is what lets a file be rejected whole, with no partial output,
// when its trailer's controls fail after its records were read.
type Sink interface {
	Write(record string, values []string) error
	Commit() error
	Discard() error
}

// MemorySink buffers records and publishes them on Commit. Records is nil
// until then, and stays nil after Discard.
type MemorySink struct {
	Records   map[string][][]string
	pending   map[string][][]string
	Committed bool
	Discarded bool
}

// NewMemorySink returns an empty MemorySink.
func NewMemorySink() *MemorySink {
	return &MemorySink{pending: map[string][][]string{}}
}

func (s *MemorySink) Write(record string, values []string) error {
	s.pending[record] = append(s.pending[record], values)
	return nil
}

func (s *MemorySink) Commit() error {
	s.Records, s.pending, s.Committed = s.pending, nil, true
	return nil
}

func (s *MemorySink) Discard() error {
	s.pending, s.Discarded = nil, true
	return nil
}
