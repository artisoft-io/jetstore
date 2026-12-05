package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/edi/segmented"
)

// The tests use the fictional standard of jets/edi/segmented's tests.
const testdata = "../../../../jets/edi/segmented/testdata"

// dirStore is a bucket in a directory, recording what is uploaded, in order.
type dirStore struct {
	root      string
	uploads   []string
	downloads int
	// failOn, when set, fails the next upload of that key, once.
	failOn string
}

func (s *dirStore) Exists(_ context.Context, key string) (bool, error) {
	_, err := os.Stat(filepath.Join(s.root, key))
	return err == nil, nil
}

func (s *dirStore) Download(_ context.Context, key, local string) error {
	s.downloads++
	return copyFile(filepath.Join(s.root, key), local)
}

func (s *dirStore) Upload(_ context.Context, key, local string) error {
	if key == s.failOn {
		s.failOn = ""
		return errors.New("injected upload failure")
	}
	s.uploads = append(s.uploads, key)
	dst := filepath.Join(s.root, key)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return copyFile(local, dst)
}

// keys lists every object in the bucket.
func (s *dirStore) keys(t *testing.T) []string {
	t.Helper()
	var keys []string
	err := filepath.WalkDir(s.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(s.root, p)
			keys = append(keys, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(keys)
	return keys
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func testConfig(t *testing.T) *config {
	return &config{EdiPrefix: "jets/edi_input", InputPrefix: "jets/input", ErrorPrefix: "jets/edi_error",
		MaxBytes: 1 << 20, WorkDir: t.TempDir()}
}

func testLibrary(t *testing.T) *segmented.Library {
	t.Helper()
	dir := t.TempDir()
	if err := copyFile(filepath.Join(testdata, "widget_notice.edilayout.json"), filepath.Join(dir, "widget_notice.edilayout.json")); err != nil {
		t.Fatal(err)
	}
	lib, _, err := segmented.LoadLibrary(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// land puts content in the bucket at key and returns its size.
func land(t *testing.T, st *dirStore, key, content string) int64 {
	t.Helper()
	p := filepath.Join(st.root, key)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return int64(len(content))
}

func sample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(testdata, "widget_notice.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const rawKey = "jets/edi_input/client=Widgets/org=North/object_type=WidgetNoticeRaw/year=2026/month=12/day=4/notice_1.txt"

func TestAnAcceptedFileIsFlattenedUnderTheInputPrefix(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	st := &dirStore{root: t.TempDir()}
	size := land(t, st, rawKey, sample(t))
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	const dir = "client=Widgets/org=North/object_type=%s/year=2026/month=12/day=4/notice_1.txt/"
	want := []string{rawKey}
	for _, f := range []string{"WidgetNotice/notice.csv", "WidgetShipment/shipment.csv", "WidgetItem/item.csv", "WidgetCharge/charge.csv", segmented.ControlReportObjectType + "/" + segmented.ControlReportCSV} {
		ot, file, _ := strings.Cut(f, "/")
		want = append(want, "jets/input/"+strings.Replace(dir, "%s", ot, 1)+file)
	}
	sort.Strings(want)
	if got := st.keys(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("bucket:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if last := st.uploads[len(st.uploads)-1]; !strings.HasSuffix(last, segmented.ControlReportCSV) {
		t.Errorf("the control report was not written last: %v", st.uploads)
	}
	b, _ := os.ReadFile(filepath.Join(st.root, "jets/input", strings.Replace(dir, "%s", "WidgetCharge", 1), "charge.csv"))
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 5 {
		t.Errorf("charge.csv has %d lines:\n%s", len(lines), b)
	}

	// The same event again, and a retry after a partial run, write nothing twice.
	st.uploads = nil
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil || len(st.uploads) != 0 {
		t.Errorf("a repeated event uploaded %v (%v)", st.uploads, err)
	}
	report := filepath.Join(st.root, "jets/input", strings.Replace(dir, "%s", segmented.ControlReportObjectType, 1), segmented.ControlReportCSV)
	items := filepath.Join(st.root, "jets/input", strings.Replace(dir, "%s", "WidgetItem", 1), "item.csv")
	os.Remove(report)
	os.Remove(items)
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	if len(st.uploads) != 2 || !strings.HasSuffix(st.uploads[0], "item.csv") || !strings.HasSuffix(st.uploads[1], segmented.ControlReportCSV) {
		t.Errorf("a retry after a partial run uploaded %v; want the item file and the report", st.uploads)
	}
}

func TestARecordTypeWithNoRecordWritesNoFile(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	st := &dirStore{root: t.TempDir()}
	// Drop both charges: the charge record type has no record.
	file := sample(t)
	file = strings.Replace(file, "CHG|LN|FR|1.50|1|HD|0.75|1~\n", "", 1)
	file = strings.Replace(file, "CHG|LN|FR|2.00|1||||IN|0.25|5~\n", "", 1)
	file = strings.Replace(file, "TXT|29|", "TXT|27|", 1)
	size := land(t, st, rawKey, file)
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	for _, k := range st.keys(t) {
		if strings.Contains(k, "WidgetCharge") {
			t.Errorf("an empty record type was written: %s", k)
		}
	}
	if len(st.uploads) != 4 {
		t.Errorf("uploads %v; want three record files and the report", st.uploads)
	}
}

func TestARejectedFileGoesWholeToTheErrorPrefix(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	st := &dirStore{root: t.TempDir()}
	size := land(t, st, rawKey, strings.Replace(sample(t), "TXT|29|", "TXT|28|", 1))
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	errorKey := "jets/edi_error/client=Widgets/org=North/object_type=WidgetNoticeRaw/year=2026/month=12/day=4/notice_1.txt"
	want := []string{
		errorKey, errorKey + "." + segmented.ControlReportCSV, errorKey + "." + segmented.ControlReportJSON,
		rawKey,
		"jets/input/client=Widgets/org=North/object_type=" + segmented.ControlReportObjectType + "/year=2026/month=12/day=4/notice_1.txt/" + segmented.ControlReportCSV,
	}
	sort.Strings(want)
	if got := st.keys(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("bucket:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	b, _ := os.ReadFile(filepath.Join(st.root, errorKey+"."+segmented.ControlReportJSON))
	if !strings.Contains(string(b), `"accepted": false`) && !strings.Contains(string(b), `"accepted":false`) {
		t.Errorf("report:\n%s", b)
	}
}

func TestAFileAboveTheLimitIsRefusedUnread(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	cfg.MaxBytes = 100
	st := &dirStore{root: t.TempDir()}
	size := land(t, st, rawKey, sample(t))
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	if st.downloads != 0 {
		t.Errorf("the file was read")
	}
	errorKey := "jets/edi_error/client=Widgets/org=North/object_type=WidgetNoticeRaw/year=2026/month=12/day=4/notice_1.txt"
	b, err := os.ReadFile(filepath.Join(st.root, errorKey+"."+segmented.ControlReportJSON))
	if err != nil || !strings.Contains(string(b), "above the limit of 100") {
		t.Errorf("report %v:\n%s", err, b)
	}
	if _, err := os.Stat(filepath.Join(st.root, errorKey)); err == nil {
		t.Errorf("a refused file was copied")
	}
}

func TestAKeyWithNoObjectTypeIsRefused(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	st := &dirStore{root: t.TempDir()}
	key := "jets/edi_input/client=Widgets/notice_1.txt"
	size := land(t, st, key, sample(t))
	if err := process(context.Background(), cfg, st, lib, key, size); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(st.root, "jets/edi_error/client=Widgets/notice_1.txt."+segmented.ControlReportJSON))
	if err != nil || !strings.Contains(string(b), "no object_type= component") {
		t.Errorf("report %v:\n%s", err, b)
	}
	for _, k := range st.keys(t) {
		if strings.HasPrefix(k, "jets/input/") && !strings.Contains(k, segmented.ControlReportObjectType) {
			t.Errorf("a refused file wrote %s", k)
		}
	}
}

func TestSentinelFilesFollowTheirData(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	cfg.Sentinel = "_DONE"
	st := &dirStore{root: t.TempDir()}
	size := land(t, st, rawKey, sample(t))
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	dirs := map[string]bool{}
	for _, k := range st.uploads {
		dir, file := k[:strings.LastIndex(k, "/")+1], k[strings.LastIndex(k, "/")+1:]
		if file == "_DONE" {
			if !dirs[dir] {
				t.Errorf("a sentinel came before its data in %s", dir)
			}
			continue
		}
		if dirs[dir] {
			t.Errorf("two data files in %s", dir)
		}
		dirs[dir] = true
	}
	if len(st.uploads) != 10 {
		t.Errorf("uploads %v; want five data files and five sentinels", st.uploads)
	}
	// A sentinel landing under the raw prefix is not a file to read.
	st.uploads = nil
	sentinel := strings.TrimSuffix(rawKey, "notice_1.txt") + "_DONE"
	if err := process(context.Background(), cfg, st, lib, sentinel, land(t, st, sentinel, "")); err != nil || len(st.uploads) != 0 {
		t.Errorf("a sentinel was processed: %v %v", st.uploads, err)
	}
}

func TestPrefixesMustNotContainEachOther(t *testing.T) {
	if err := checkPrefixes(map[string]string{"edi": "jets/edi_input", "input": "jets/input", "error": "jets/edi_error"}); err != nil {
		t.Errorf("distinct prefixes: %v", err)
	}
	for name, p := range map[string]map[string]string{
		"edi under input":   {"edi": "jets/input/edi", "input": "jets/input", "error": "jets/edi_error"},
		"error equal input": {"edi": "jets/edi_input", "input": "jets/input", "error": "jets/input"},
		"empty":             {"edi": "", "input": "jets/input", "error": "jets/edi_error"},
	} {
		if checkPrefixes(p) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A prefix that only shares leading characters is refused too: the
	// register-key Lambda's filter is the input prefix as a string.
	if checkPrefixes(map[string]string{"edi": "jets/input_edi", "input": "jets/input", "error": "jets/edi_error"}) == nil {
		t.Errorf("jets/input_edi beside jets/input: accepted")
	}
}

func TestSetupRefusesABadEnvironment(t *testing.T) {
	layouts := t.TempDir()
	if err := copyFile(filepath.Join(testdata, "widget_notice.edilayout.json"), filepath.Join(layouts, "widget_notice.edilayout.json")); err != nil {
		t.Fatal(err)
	}
	good := map[string]string{
		"JETS_BUCKET": "bucket", "JETS_EDI_LAYOUTS_DIR": layouts, "JETS_EDI_MAX_FILE_MB": "",
		"JETS_s3_EDI_PREFIX": "jets/edi_input", "JETS_s3_INPUT_PREFIX": "jets/input", "JETS_s3_EDI_ERROR_PREFIX": "jets/edi_error",
	}
	set := func(edit map[string]string) {
		for k, v := range good {
			t.Setenv(k, v)
		}
		for k, v := range edit {
			t.Setenv(k, v)
		}
	}
	set(nil)
	cfg, lib, err := setup()
	if err != nil || len(lib.Layouts()) != 1 || cfg.MaxBytes != defaultMaxFileMB<<20 {
		t.Fatalf("a good environment: %v", err)
	}
	for name, edit := range map[string]map[string]string{
		"no layouts dir":      {"JETS_EDI_LAYOUTS_DIR": ""},
		"empty layouts dir":   {"JETS_EDI_LAYOUTS_DIR": t.TempDir()},
		"a bad limit":         {"JETS_EDI_MAX_FILE_MB": "2GB"},
		"overlapping prefix":  {"JETS_s3_EDI_PREFIX": "jets/input/edi"},
		"no bucket":           {"JETS_BUCKET": ""},
		"an unset error area": {"JETS_s3_EDI_ERROR_PREFIX": ""},
	} {
		set(edit)
		if _, _, err := setup(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckLayouts(t *testing.T) {
	dir := t.TempDir()
	var out strings.Builder
	if checkLayouts(dir, &out) != 1 || !strings.Contains(out.String(), "no layout") {
		t.Errorf("an empty directory: %s", out.String())
	}
	if err := copyFile(filepath.Join(testdata, "widget_notice.edilayout.json"), filepath.Join(dir, "a.edilayout.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if checkLayouts(dir, &out) != 0 || !strings.Contains(out.String(), "1 layouts in") {
		t.Errorf("one layout: %s", out.String())
	}
	// the same version key twice is refused
	if err := copyFile(filepath.Join(testdata, "widget_notice.edilayout.json"), filepath.Join(dir, "b.edilayout.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if checkLayouts(dir, &out) != 1 || !strings.Contains(out.String(), "duplicate_version_key") {
		t.Errorf("a duplicate: %s", out.String())
	}
}

// Two record types of one layout may share an object type, and so a
// directory: in sentinel mode its one sentinel follows both files.
func TestASharedObjectTypeGetsOneSentinelAfterAllItsData(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(testdata, "widget_notice.edilayout.json"))
	if err != nil {
		t.Fatal(err)
	}
	var layout map[string]any
	if err := json.Unmarshal(b, &layout); err != nil {
		t.Fatal(err)
	}
	for _, r := range layout["records"].([]any) {
		if rec := r.(map[string]any); rec["name"] == "item" || rec["name"] == "charge" {
			rec["objectType"] = "WidgetLine"
		}
	}
	if b, err = json.Marshal(layout); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shared.edilayout.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	lib, _, err := segmented.LoadLibrary(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t)
	cfg.Sentinel = "_DONE"
	st := &dirStore{root: t.TempDir()}
	size := land(t, st, rawKey, sample(t))
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	data, sentinels := map[string]int{}, map[string]int{}
	for _, k := range st.uploads {
		d, file := k[:strings.LastIndex(k, "/")+1], k[strings.LastIndex(k, "/")+1:]
		if file == "_DONE" {
			sentinels[d]++
			continue
		}
		if sentinels[d] > 0 {
			t.Errorf("%s was written after the sentinel of its directory", k)
		}
		data[d]++
	}
	shared := "jets/input/client=Widgets/org=North/object_type=WidgetLine/year=2026/month=12/day=4/notice_1.txt/"
	if data[shared] != 2 {
		t.Errorf("the shared directory has %d data files, want 2: %v", data[shared], st.uploads)
	}
	for d := range data {
		if sentinels[d] != 1 {
			t.Errorf("%s has %d sentinels, want 1", d, sentinels[d])
		}
	}
	if len(sentinels) != len(data) {
		t.Errorf("sentinels in %d directories, data in %d: %v", len(sentinels), len(data), st.uploads)
	}
}

// A run that stops between the control report and its sentinel is finished
// by the retry, which writes that sentinel and nothing else.
func TestARetryWritesTheControlReportsMissingSentinel(t *testing.T) {
	cfg, lib := testConfig(t), testLibrary(t)
	cfg.Sentinel = "_DONE"
	st := &dirStore{root: t.TempDir()}
	reportSentinel := "jets/input/client=Widgets/org=North/object_type=" + segmented.ControlReportObjectType +
		"/year=2026/month=12/day=4/notice_1.txt/_DONE"
	st.failOn = reportSentinel
	size := land(t, st, rawKey, sample(t))
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err == nil {
		t.Fatal("the injected failure was not returned")
	}
	if last := st.uploads[len(st.uploads)-1]; !strings.HasSuffix(last, segmented.ControlReportCSV) {
		t.Fatalf("the failed run did not stop right after the control report: %v", st.uploads)
	}
	st.uploads = nil
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil {
		t.Fatal(err)
	}
	if len(st.uploads) != 1 || st.uploads[0] != reportSentinel {
		t.Errorf("the retry uploaded %v; want only %s", st.uploads, reportSentinel)
	}
	if st.downloads != 1 {
		t.Errorf("the retry read the file again: %d downloads", st.downloads)
	}
	// and a further retry writes nothing
	st.uploads = nil
	if err := process(context.Background(), cfg, st, lib, rawKey, size); err != nil || len(st.uploads) != 0 {
		t.Errorf("a third run uploaded %v (%v)", st.uploads, err)
	}
}
