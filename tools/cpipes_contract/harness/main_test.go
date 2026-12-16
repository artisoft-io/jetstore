package main

import (
	"strings"
	"testing"
)

// The runner answers as the start does, so a jetrules step with no
// jetrules_config.process_name is refused (validateJetrulesProcessNames), and a
// step that names its rules is not refused for a workspace the harness does not
// have.

const rulesDoc = `{
  "cluster_config": {},
  "channels": [{"name": "out", "class_name": "c:Out", "columns": ["a"]}],
  "conditional_pipes_config": [{"step_name": "rules", "pipes_config": [{
    "type": "fan_out",
    "input_channel": {"name": "input_row", "type": "input"},
    "apply": [{
      "type": "jetrules",
      "jetrules_config": {%s
        "output_channels": [{"name": "rules_out", "channel_spec_name": "out"}]
      }
    }]
  }]}]
}`

func TestRunCaseJetrulesProcessName(t *testing.T) {
	cases := []struct {
		name, field string
		ok          bool
	}{
		{"named", `"process_name": "SOME_RULES",`, true},
		{"named by env var", `"process_name": "$NBR_PARTITIONS",`, true},
		{"removed", ``, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := runCase(caseIn{ID: c.name, Config: []byte(strings.Replace(rulesDoc, "%s", c.field, 1))})
			if out.OK != c.ok {
				t.Fatalf("ok = %v, want %v (stage %s: %s)", out.OK, c.ok, out.Stage, out.Error)
			}
			if !c.ok && !strings.Contains(out.Error, "no jetrules_config.process_name") {
				t.Errorf("refused for %q, want the missing process_name", out.Error)
			}
		})
	}
}
