package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The test runs this package's main in a child process, the way compilerv2 is run.
const runMainEnv = "COMPILERV2_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		os.Args = append([]string{"compilerv2"}, strings.Fields(os.Getenv(runMainEnv))...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// With -s and the default run options, compilerv2 writes the analysis json once,
// inside Analyze, and the rule file's json once: two saves, not three.
func TestSaveJsonWritesEachFileOnce(t *testing.T) {
	src := "resource ex:A = \"ex:A\";\nresource ex:B = \"ex:B\";\n" +
		"[R1]: (?s rdf:type ex:A) -> (?s rdf:type ex:B);\n"
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "main_rules.jr"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), runMainEnv+"=-b "+base+" -f main_rules.jr -s")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("compilerv2 failed: %v\n%s", err, out)
	}
	saves := map[string]int{}
	for _, m := range regexp.MustCompile(`Saving json to ([^"\s]+)`).FindAllStringSubmatch(string(out), -1) {
		saves[filepath.Base(m[1])]++
	}
	if len(saves) != 2 {
		t.Errorf("saved %v, want the analysis json and the rule file's json", saves)
	}
	for name, n := range saves {
		if n != 1 {
			t.Errorf("%s saved %d times, want once", name, n)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "workspace.db")); err != nil {
		t.Errorf("no workspace.db: %v", err)
	}
}
