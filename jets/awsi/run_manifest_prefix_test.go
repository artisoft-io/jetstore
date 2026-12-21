package awsi

import "testing"

func TestRunManifestPrefix(t *testing.T) {
	for _, c := range []struct {
		name, explicit, input, stage, want string
	}{
		{"derived from the input prefix", "", "jetstore/input", "jetstore/stage", "jetstore/run_manifests"},
		{"derived even when the stage prefix is set apart", "", "jetstore/input", "elsewhere/stage", "jetstore/run_manifests"},
		{"explicit", "archive/manifests", "jetstore/input", "jetstore/stage", "archive/manifests"},
		{"explicit, trailing slash trimmed", "archive/manifests/", "jetstore/input", "jetstore/stage", "archive/manifests"},
		{"explicit slash alone is unset", "/", "jetstore/input", "jetstore/stage", "jetstore/run_manifests"},
		{"nothing to derive from: the stage", "", "input", "stage", "stage"},
		{"no input prefix: the stage", "", "", "jetstore/stage", "jetstore/stage"},
	} {
		if got := RunManifestPrefix(c.explicit, c.input, c.stage); got != c.want {
			t.Errorf("%s: RunManifestPrefix(%q, %q, %q) = %q, want %q", c.name, c.explicit, c.input, c.stage, got, c.want)
		}
	}
}

// JetStoreRunManifestPrefix reads the variable at each call, so a process that
// sets it after start (a test, here) is not handed the value of init.
func TestJetStoreRunManifestPrefixReadsTheVariable(t *testing.T) {
	saved := jetsS3InputPrefix
	t.Cleanup(func() { jetsS3InputPrefix = saved })
	jetsS3InputPrefix = "jetstore/input"
	t.Setenv(RunManifestPrefixVariable, "")
	if got := JetStoreRunManifestPrefix(); got != "jetstore/run_manifests" {
		t.Errorf("unset: %q", got)
	}
	t.Setenv(RunManifestPrefixVariable, "jetstore/manifests/")
	if got := JetStoreRunManifestPrefix(); got != "jetstore/manifests" {
		t.Errorf("set: %q", got)
	}
}
