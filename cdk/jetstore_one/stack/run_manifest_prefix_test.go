package stack

import "testing"

func TestGetS3RunManifestPrefix(t *testing.T) {
	t.Setenv("JETS_s3_INPUT_PREFIX", "jetstore/input")
	t.Setenv("JETS_s3_STAGE_PREFIX", "elsewhere/stage")
	for explicit, want := range map[string]string{
		"":                   "jetstore/run_manifests", // derived from the input prefix, not the stage
		"archive/manifests":  "archive/manifests",
		"archive/manifests/": "archive/manifests",
	} {
		t.Setenv("JETS_s3_RUN_MANIFEST_PREFIX", explicit)
		if got := GetS3RunManifestPrefix(); got != want {
			t.Errorf("JETS_s3_RUN_MANIFEST_PREFIX=%q: %q, want %q", explicit, got, want)
		}
	}
	unsetEnv(t, "JETS_s3_RUN_MANIFEST_PREFIX")
	if got := GetS3RunManifestPrefix(); got != "jetstore/run_manifests" {
		t.Errorf("unset: %q", got)
	}
}

func TestCheckRunManifestPrefix(t *testing.T) {
	named := map[string]string{"input": "jetstore/input", "stage": "jetstore/stage", "schema": "jetstore/schema_triggers"}
	for _, ok := range []string{"jetstore/run_manifests", "archive/manifests"} {
		if err := CheckRunManifestPrefix(ok, named); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for name, manifest := range map[string]string{
		"the stage itself":                      "jetstore/stage",
		"under the stage":                       "jetstore/stage/run_manifests",
		"sharing the stage's start":             "jetstore/stage_manifests",
		"the start of the stage":                "jetstore/st",
		"under the input prefix":                "jetstore/input/run_manifests",
		"no /input to derive from: the input":   "jetstore/input",
		"the start of every prefix":             "jetstore",
		"empty":                                 "",
		"the schema triggers prefix by its end": "jetstore/schema_triggers/manifests",
	} {
		if CheckRunManifestPrefix(manifest, named) == nil {
			t.Errorf("%s (%q): accepted", name, manifest)
		}
	}
}
