package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// An SDK API error, as far as awsi.IsNoSuchKey looks: it carries ErrorCode().
type stageAPIError struct{ code string }

func (e *stageAPIError) Error() string     { return e.code }
func (e *stageAPIError) ErrorCode() string { return e.code }

// TestStageFetchStatus pins that a missing stage object is
// a 404, so the client can say "no manifest for this run" without matching text,
// and every other failure stays the 400 it always was.
func TestStageFetchStatus(t *testing.T) {
	wrapped := func(code string) error {
		return fmt.Errorf("failed to download s3 file 's3://b/k': %w",
			fmt.Errorf("operation error S3: GetObject, %w", &stageAPIError{code: code}))
	}
	cases := map[string]struct {
		err  error
		want int
	}{
		"no such key":            {wrapped("NoSuchKey"), http.StatusNotFound},
		"not found":              {wrapped("NotFound"), http.StatusNotFound},
		"access denied":          {wrapped("AccessDenied"), http.StatusBadRequest},
		"a failure with no code": {errors.New("connection reset"), http.StatusBadRequest},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := stageFetchStatus(c.err); got != c.want {
				t.Errorf("stageFetchStatus = %d, want %d", got, c.want)
			}
		})
	}
}

// TestFetchFileFromStageAnswersWithStageFetchStatus ties the arm to the function
// above, so the 404 cannot be lost by an edit that writes a literal 400 back. A
// text check over the arm, which is what write_dispatch_test.go's
// TestDelegatedActionsCallTheMethodTheyClaimTo does for the delegated arms.
func TestFetchFileFromStageAnswersWithStageFetchStatus(t *testing.T) {
	arms, _ := dispatchArms(t)
	body, ok := arms["fetch_file_from_stage"]
	if !ok {
		t.Fatal("no fetch_file_from_stage arm in DoDataTableAction")
	}
	if !strings.Contains(body, "stageFetchStatus") {
		t.Error("the fetch_file_from_stage arm no longer answers a failed download with stageFetchStatus")
	}
}

// A run manifest is read from the run manifest prefix, where it is written, then
// from the stage, where one written before the two were apart still is; every
// other file from the stage alone.
func TestStageFetchKeys(t *testing.T) {
	const manifest = "process_name=p1/session_id=s1/run_manifest.json"
	for _, c := range []struct {
		name, filePath, stage, manifests string
		want                             []string
	}{
		{"a run manifest", manifest, "jetstore/stage", "jetstore/run_manifests",
			[]string{"jetstore/run_manifests/" + manifest, "jetstore/stage/" + manifest}},
		{"another file", "process_name=p1/session_id=s1/report.csv", "jetstore/stage", "jetstore/run_manifests",
			[]string{"jetstore/stage/process_name=p1/session_id=s1/report.csv"}},
		{"a name that only ends like one", "process_name=p1/session_id=s1/my_run_manifest.json", "jetstore/stage", "jetstore/run_manifests",
			[]string{"jetstore/stage/process_name=p1/session_id=s1/my_run_manifest.json"}},
		{"the two prefixes the same", manifest, "jetstore/stage", "jetstore/stage",
			[]string{"jetstore/stage/" + manifest}},
	} {
		if got := stageFetchKeys(c.filePath, c.stage, c.manifests); strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDownloadStageFile(t *testing.T) {
	const manifest = "process_name=p1/session_id=s1/run_manifest.json"
	missing := &stageAPIError{code: "NoSuchKey"}
	fetch := func(objects map[string]string) (func(string) ([]byte, error), *[]string) {
		var asked []string
		return func(key string) ([]byte, error) {
			asked = append(asked, key)
			if v, ok := objects[key]; ok {
				return []byte(v), nil
			}
			return nil, missing
		}, &asked
	}
	// Written after the move: read from the run manifest prefix, the stage not asked
	download, asked := fetch(map[string]string{"m/" + manifest: "new"})
	if obj, err := downloadStageFile(manifest, "s", "m", download); err != nil || string(obj) != "new" || len(*asked) != 1 {
		t.Errorf("new manifest: %q %v, asked %v", obj, err, *asked)
	}
	// Written before it: found in the stage
	download, _ = fetch(map[string]string{"s/" + manifest: "old"})
	if obj, err := downloadStageFile(manifest, "s", "m", download); err != nil || string(obj) != "old" {
		t.Errorf("old manifest: %q %v", obj, err)
	}
	// In neither: missing, a 404
	download, _ = fetch(nil)
	if _, err := downloadStageFile(manifest, "s", "m", download); stageFetchStatus(err) != http.StatusNotFound {
		t.Errorf("no manifest: %v", err)
	}
}
