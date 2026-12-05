// Command edi_layout works on segmented EDI layouts offline: it validates a
// layout, and parses a file with one, writing what the pre-processor writes.
// It needs no apiserver, database or cloud account, so a layout's author can
// work on their own machine.
//
//	edi_layout validate <layout file or directory>...
//	edi_layout parse <layout file or directory> <input file> <out dir>
//
// validate runs every check of ValidateLayout on each layout, and, when given
// several or a directory, that no two share a version key. It prints each
// finding with its JSON Pointer and exits 1 when any is an error.
//
// parse writes one `<record>.csv` per record type into the output directory,
// which must be new or empty, and the control report as control_report.json
// and control_report.csv. A rejected file writes the control report only, and
// exits 1. A directory of
// layouts selects the layout by the file's transaction and version.
//
// Exit status: 0 valid or accepted, 1 invalid or rejected, 2 usage or I/O.
// The format is documented in
// docs/src/content/docs/developer/engine/segmented-edi-layout.md.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/artisoft-io/jetstore/jets/edi/segmented"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

const usage = `usage:
  edi_layout validate <layout file or directory>...
  edi_layout parse <layout file or directory> <input file> <new or empty out dir>
`

func main() {
	// JSON logging, as every shipped main has. This command prints its own
	// output and logs nothing of its own.
	utils.UseJetStoreLogger()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "validate":
		if len(args) < 2 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return validate(args[1:], stdout, stderr)
	case "parse":
		if len(args) != 4 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return parse(args[1], args[2], args[3], stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return 2
}

// readLayouts reads the layouts the arguments name: files, and every file
// ending segmented.LayoutSuffix under a directory.
func readLayouts(paths []string) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			files[p] = b
			continue
		}
		err = filepath.WalkDir(p, func(name string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(name), segmented.LayoutSuffix) {
				return err
			}
			b, err := os.ReadFile(name)
			files[name] = b
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func validate(paths []string, stdout, stderr io.Writer) int {
	files, err := readLayouts(paths)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if len(files) == 0 {
		fmt.Fprintf(stderr, "no layout (*%s) found\n", segmented.LayoutSuffix)
		return 2
	}
	findings := segmented.ValidateLayoutSet(files)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	status := 0
	for _, n := range names {
		fs := findings[n]
		errs := wsvalidate.ErrorsOnly(fs)
		if len(errs) > 0 {
			status = 1
		}
		fmt.Fprintf(stdout, "%s: %d errors, %d warnings\n", n, len(errs), len(fs)-len(errs))
		for _, f := range fs {
			where := f.Path
			if where == "" {
				where = "/"
			}
			fmt.Fprintf(stdout, "  %s %s %s: %s\n", f.Severity, f.Code, where, f.Message)
		}
	}
	return status
}

func parse(layoutPath, inputPath, outDir string, stdout, stderr io.Writer) int {
	// The output directory must be new or empty: a rejected file writes the
	// control report only, and record files of an earlier run beside it would
	// read as this file's.
	if entries, err := os.ReadDir(outDir); err == nil && len(entries) > 0 {
		fmt.Fprintf(stderr, "%s is not empty; give a new or empty output directory\n", outDir)
		return 2
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	in, err := os.Open(inputPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer in.Close()
	var rep *segmented.Report
	info, err := os.Stat(layoutPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if info.IsDir() {
		lib, _, err := segmented.LoadLibrary(os.DirFS(layoutPath))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		rep, err = lib.ParseInto(in, outDir)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	} else {
		b, err := os.ReadFile(layoutPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		p, fs := segmented.NewParser(b)
		if p == nil {
			for _, f := range wsvalidate.ErrorsOnly(fs) {
				fmt.Fprintf(stderr, "%s%s: %s\n", layoutPath, f.Path, f.Message)
			}
			return 2
		}
		rep, err = p.Parse(in, segmented.NewDirSink(outDir, p))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if err := segmented.WriteControlReport(outDir, rep); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	return summarise(rep, outDir, stdout)
}

func summarise(rep *segmented.Report, outDir string, stdout io.Writer) int {
	verdict := "accepted"
	if !rep.Accepted {
		verdict = "rejected"
	}
	fmt.Fprintf(stdout, "%s %s: %s, %d segments, %d transactions\n", rep.Transaction, rep.Version, verdict, rep.Segments, rep.Transactions)
	for _, f := range rep.Faults {
		fmt.Fprintf(stdout, "  fault %s at segment %d %s: %s\n", f.Kind, f.Segment, f.SegmentID, f.Message)
	}
	if rep.FaultCount > len(rep.Faults) {
		fmt.Fprintf(stdout, "  ... %d faults in all\n", rep.FaultCount)
	}
	for _, r := range rep.Records {
		fmt.Fprintf(stdout, "  record %s (%s): %d\n", r.Record, r.ObjectType, r.Count)
	}
	for _, u := range rep.Unmapped {
		q := ""
		if u.Qualifier != "" {
			q = "[" + u.Qualifier + "]"
		}
		fmt.Fprintf(stdout, "  unmapped %s%s in %s: %d\n", u.Segment, q, u.Loop, u.Count)
	}
	for _, c := range rep.Controls {
		fmt.Fprintf(stdout, "  control %s: %d matched, %d failed, %d absent\n", c.Name, c.Matched, c.Failed, c.Absent)
	}
	fmt.Fprintf(stdout, "  written to %s\n", outDir)
	if !rep.Accepted {
		return 1
	}
	return 0
}
