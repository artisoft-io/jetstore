package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/artisoft-io/jetstore/jets/edi/segmented"
)

// config is what the handler needs from its environment, read once by main.
type config struct {
	// EdiPrefix is where raw files land, the prefix the Lambda is notified
	// on. InputPrefix is the normal input prefix the flattened files are
	// written under. ErrorPrefix is where a rejected file goes, with its
	// report. None carries a trailing slash.
	EdiPrefix, InputPrefix, ErrorPrefix string
	// Sentinel, when set, is the file name that makes a directory under the
	// input prefix a file key (JETS_SENTINEL_FILE_NAME): an empty object of
	// that name is written in each directory after its data.
	Sentinel string
	// MaxBytes is the size above which a file is refused without being read.
	MaxBytes int64
	// WorkDir is where the file and its outputs are staged.
	WorkDir string
}

// store is the bucket, as the handler uses it. The Lambda's is S3; the
// tests' is a directory.
type store interface {
	// Exists says whether an object is at key.
	Exists(ctx context.Context, key string) (bool, error)
	// Download writes the object at key into the file at local.
	Download(ctx context.Context, key, local string) error
	// Upload puts the file at local at key.
	Upload(ctx context.Context, key, local string) error
}

// job is where one raw file's outputs go.
type job struct {
	key  string // the raw file
	rel  string // key below EdiPrefix
	dir  []string
	name string // the raw file's name
	ot   int    // the index in dir of the object_type= component
}

const objectTypeComponent = "object_type="

func newJob(cfg *config, key string) (*job, error) {
	if !strings.HasPrefix(key, cfg.EdiPrefix+"/") {
		return nil, fmt.Errorf("%s is not under the prefix %s/", key, cfg.EdiPrefix)
	}
	rel := strings.TrimPrefix(key, cfg.EdiPrefix+"/")
	d, name := path.Split(rel)
	j := &job{key: key, rel: rel, name: name, ot: -1}
	if d != "" {
		j.dir = strings.Split(strings.TrimSuffix(d, "/"), "/")
	}
	for i, c := range j.dir {
		if strings.HasPrefix(c, objectTypeComponent) {
			j.ot = i
		}
	}
	return j, nil
}

// outputDir is the file key directory, under the input prefix, of the raw
// file's records of one object type: the raw file's directory with its
// object_type component set to objectType, and the raw file's name as a last
// directory, so the outputs of two raw files never share a file key.
func (j *job) outputDir(cfg *config, objectType string) string {
	dir := append([]string{}, j.dir...)
	dir[j.ot] = objectTypeComponent + objectType
	return cfg.InputPrefix + "/" + strings.Join(append(dir, j.name), "/") + "/"
}

// controlReportKey is where the control report CSV goes under the input
// prefix. It is written last, so its presence says the file was processed.
func (j *job) controlReportKey(cfg *config) string {
	return j.outputDir(cfg, segmented.ControlReportObjectType) + segmented.ControlReportCSV
}

// process pre-processes one raw file. It returns an error only for a failure
// worth retrying (the bucket, the disk); a file that cannot be read as a
// segmented EDI file is rejected, with its report, and process returns nil.
//
// What it writes, every key outside EdiPrefix so the Lambda is never notified
// of its own output:
//   - accepted: one <record>.csv per record type that has records, under
//     outputDir of the record's object type, then the control report CSV
//     under outputDir of segmented.ControlReportObjectType;
//   - rejected: a copy of the raw file at ErrorPrefix/<rel>, its control
//     report as <rel>.control_report.json and .csv beside it, then the
//     control report CSV under the input prefix as for an accepted file, so
//     a reader of control reports sees rejected files too.
//
// Each key already present is left as it is, and a file whose control report
// is already under the input prefix is not processed again (only the
// report's sentinel is written, if an earlier attempt stopped before it), so
// a retried or repeated event writes nothing twice and registers nothing twice.
func process(ctx context.Context, cfg *config, st store, lib *segmented.Library, key string, size int64) error {
	j, err := newJob(cfg, key)
	if err != nil {
		return err
	}
	if j.name == "" {
		return nil // a directory marker
	}
	var refuse string
	switch {
	case j.ot < 0:
		refuse = fmt.Sprintf("the key %s has no %s component, so its outputs would have no object type", key, objectTypeComponent)
		j.dir = append(j.dir, objectTypeComponent)
		j.ot = len(j.dir) - 1
	case cfg.Sentinel != "" && j.name == cfg.Sentinel:
		log.Printf("%s is a sentinel file; nothing to pre-process", key)
		return nil
	}
	reportKey := j.controlReportKey(cfg)
	reportDir := j.outputDir(cfg, segmented.ControlReportObjectType)
	done, err := st.Exists(ctx, reportKey)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(cfg.WorkDir, "edi-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if done {
		// An earlier attempt may have stopped between the control report and
		// its sentinel; without the sentinel the report's directory is never
		// registered. Every other sentinel precedes the report.
		log.Printf("%s was pre-processed already: %s exists", key, reportKey)
		return putSentinel(ctx, cfg, st, reportDir, work)
	}
	raw := filepath.Join(work, "raw")
	records := filepath.Join(work, "records")
	reports := filepath.Join(work, "reports")
	for _, d := range []string{records, reports} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return err
		}
	}

	var rep *segmented.Report
	switch {
	case refuse != "":
	case cfg.MaxBytes > 0 && size > cfg.MaxBytes:
		refuse = fmt.Sprintf("the file is %d bytes, above the limit of %d (JETS_EDI_MAX_FILE_MB); it was not read", size, cfg.MaxBytes)
	default:
		if err := st.Download(ctx, key, raw); err != nil {
			return err
		}
		if rep, err = parseFile(lib, raw, records); err != nil {
			return err
		}
	}
	if refuse != "" {
		rep = &segmented.Report{FaultCount: 1, Faults: []segmented.Fault{{Kind: segmented.FaultInput, Message: refuse}}}
	}
	if err := segmented.WriteControlReport(reports, rep); err != nil {
		return err
	}
	csvReport := filepath.Join(reports, segmented.ControlReportCSV)

	if rep.Accepted {
		// Every record file first, then one sentinel per directory: two record
		// types of one layout may share an object type, and so a directory, and
		// a sentinel between their files would register the directory with
		// part of its data. A directory the control report shares gets its
		// sentinel after the report, below.
		var dirs []string
		seen := map[string]bool{reportDir: true}
		for _, rc := range rep.Records {
			if rc.Count == 0 {
				continue
			}
			dir := j.outputDir(cfg, rc.ObjectType)
			if err := put(ctx, st, dir+rc.Record+segmented.RecordFileSuffix, filepath.Join(records, rc.Record+segmented.RecordFileSuffix)); err != nil {
				return err
			}
			if !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
		for _, dir := range dirs {
			if err := putSentinel(ctx, cfg, st, dir, work); err != nil {
				return err
			}
		}
		log.Printf("%s accepted: %s %s, %d segments", key, rep.Transaction, rep.Version, rep.Segments)
	} else {
		errorKey := cfg.ErrorPrefix + "/" + j.rel
		if refuse == "" {
			if err := put(ctx, st, errorKey, raw); err != nil {
				return err
			}
		}
		if err := put(ctx, st, errorKey+"."+segmented.ControlReportJSON, filepath.Join(reports, segmented.ControlReportJSON)); err != nil {
			return err
		}
		if err := put(ctx, st, errorKey+"."+segmented.ControlReportCSV, csvReport); err != nil {
			return err
		}
		log.Printf("%s rejected, %d faults; the report is at %s", key, rep.FaultCount, errorKey+"."+segmented.ControlReportJSON)
	}
	if err := put(ctx, st, reportKey, csvReport); err != nil {
		return err
	}
	return putSentinel(ctx, cfg, st, reportDir, work)
}

// parseFile parses the raw file into dir with the layout the library selects.
func parseFile(lib *segmented.Library, raw, dir string) (*segmented.Report, error) {
	f, err := os.Open(raw)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rep, err := lib.ParseInto(f, dir)
	if err != nil {
		// A read error of the staged file is the disk's, and is retried; the
		// parser reports everything about the file's content in rep.
		return nil, fmt.Errorf("while parsing %s: %w", raw, err)
	}
	return rep, nil
}

// put uploads local to key unless an object is already there.
func put(ctx context.Context, st store, key, local string) error {
	ok, err := st.Exists(ctx, key)
	if err != nil || ok {
		return err
	}
	return st.Upload(ctx, key, local)
}

func putSentinel(ctx context.Context, cfg *config, st store, dir, work string) error {
	if cfg.Sentinel == "" {
		return nil
	}
	empty := filepath.Join(work, "sentinel")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		return err
	}
	return put(ctx, st, dir+cfg.Sentinel, empty)
}

// checkPrefixes refuses prefixes that would make the Lambda read its own
// output, or the normal registration read raw files: no one of them may be a
// prefix of another, as strings. jets/input_edi is refused beside jets/input:
// the register-key Lambda's notification filter is the input prefix as a
// string, so it would be notified of every raw file.
func checkPrefixes(named map[string]string) error {
	var errs []error
	for a, pa := range named {
		if pa == "" {
			errs = append(errs, fmt.Errorf("%s is empty", a))
			continue
		}
		for b, pb := range named {
			if a != b && pb != "" && strings.HasPrefix(pb, pa) {
				errs = append(errs, fmt.Errorf("%s (%s) contains %s (%s)", a, pa, b, pb))
			}
		}
	}
	return errors.Join(errs...)
}
