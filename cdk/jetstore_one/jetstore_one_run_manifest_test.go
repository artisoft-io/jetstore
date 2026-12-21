package main

import (
	"testing"
)

// The run manifest prefix (GetS3RunManifestPrefix, stack/stack_model.go) reaches the two
// components that write a run manifest: StatusUpdateLambda, which runs the status update of
// every run on the stack, and the UI service, whose apiserver runs it for a run started
// locally and reads the manifest back for the Pipeline Status screen's Get Run Manifest.
func TestTheRealStacksRunManifestPrefix(t *testing.T) {
	for _, c := range []struct {
		name string
		set  map[string]string
		want string
	}{
		{"derived", map[string]string{"JETS_s3_INPUT_PREFIX": "jetstore/input"}, "jetstore/run_manifests"},
		{"set", map[string]string{"JETS_s3_INPUT_PREFIX": "jetstore/input", "JETS_s3_RUN_MANIFEST_PREFIX": "archive/manifests/"},
			"archive/manifests"},
	} {
		t.Run(c.name, func(t *testing.T) {
			resources, _ := synthRealStack(t, c.set)
			fn := logicalIdOf(t, resources, "StatusUpdateLambda", "AWS::Lambda::Function")
			vars := resources[fn]["Properties"].(map[string]any)["Environment"].(map[string]any)["Variables"].(map[string]any)
			if got := vars["JETS_s3_RUN_MANIFEST_PREFIX"]; got != c.want {
				t.Errorf("StatusUpdateLambda: JETS_s3_RUN_MANIFEST_PREFIX = %v, want %q", got, c.want)
			}
			if got := vars["JETS_s3_STAGE_PREFIX"]; got != "jetstore/stage" {
				t.Errorf("StatusUpdateLambda: JETS_s3_STAGE_PREFIX = %v, the stage is not the manifest's", got)
			}

			td := logicalIdOf(t, resources, "uiTaskDefinition", "AWS::ECS::TaskDefinition")
			var found []any
			for _, cd := range resources[td]["Properties"].(map[string]any)["ContainerDefinitions"].([]any) {
				for _, e := range cd.(map[string]any)["Environment"].([]any) {
					if kv := e.(map[string]any); kv["Name"] == "JETS_s3_RUN_MANIFEST_PREFIX" {
						found = append(found, kv["Value"])
					}
				}
			}
			if len(found) != 1 || found[0] != c.want {
				t.Errorf("the UI service: JETS_s3_RUN_MANIFEST_PREFIX = %v, want [%s]", found, c.want)
			}
		})
	}
}
