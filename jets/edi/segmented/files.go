package segmented

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RecordFileSuffix ends each flattened file a DirSink writes:
// `<record name>.csv`, comma-separated, with a header row of column names.
const RecordFileSuffix = ".csv"

// partialSuffix ends a record file while it is written.
const partialSuffix = ".partial"

// DirSink writes one delimited file per record type into a directory. Each is
// written under a temporary name and renamed on Commit, and deleted on
// Discard, so a rejected file leaves no record file behind. Every record type
// has a file once committed, empty but for its header when it had no record.
type DirSink struct {
	dir     string
	types   []RecordType
	files   map[string]*os.File
	writers map[string]*csv.Writer
}

// NewDirSink makes a sink writing the parser's record types into dir, which
// must exist.
func NewDirSink(dir string, p *Parser) *DirSink {
	return &DirSink{dir: dir, types: p.RecordTypes(), files: map[string]*os.File{}, writers: map[string]*csv.Writer{}}
}

// RecordFile is the path of a record type's file.
func (s *DirSink) RecordFile(record string) string {
	return filepath.Join(s.dir, record+RecordFileSuffix)
}

func (s *DirSink) open(rt RecordType) (*csv.Writer, error) {
	if w := s.writers[rt.Name]; w != nil {
		return w, nil
	}
	f, err := os.Create(s.RecordFile(rt.Name) + partialSuffix)
	if err != nil {
		return nil, err
	}
	w := csv.NewWriter(f)
	if err := w.Write(rt.Columns); err != nil {
		f.Close()
		return nil, err
	}
	s.files[rt.Name], s.writers[rt.Name] = f, w
	return w, nil
}

func (s *DirSink) Write(record string, values []string) error {
	for _, rt := range s.types {
		if rt.Name == record {
			w, err := s.open(rt)
			if err != nil {
				return err
			}
			return w.Write(values)
		}
	}
	return fmt.Errorf("no record type %q", record)
}

func (s *DirSink) Commit() error {
	var errs []error
	for _, rt := range s.types {
		if _, err := s.open(rt); err != nil {
			errs = append(errs, err)
		}
	}
	for name, w := range s.writers {
		w.Flush()
		errs = append(errs, w.Error(), s.files[name].Close())
	}
	if err := errors.Join(errs...); err != nil {
		_ = s.Discard()
		return err
	}
	for name := range s.files {
		if err := os.Rename(s.RecordFile(name)+partialSuffix, s.RecordFile(name)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *DirSink) Discard() error {
	var errs []error
	for name, f := range s.files {
		_ = f.Close()
		if err := os.Remove(s.RecordFile(name) + partialSuffix); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	s.files, s.writers = map[string]*os.File{}, map[string]*csv.Writer{}
	return errors.Join(errs...)
}

// WriteControlReport writes the report into dir in both its forms,
// ControlReportJSON and ControlReportCSV.
func WriteControlReport(dir string, r *Report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ControlReportJSON), append(b, '\n'), 0o644); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(dir, ControlReportCSV))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write(ControlReportColumns)
	_ = w.WriteAll(r.Rows())
	return errors.Join(w.Error(), f.Close())
}
