package workspace_assets

import (
	"strings"
	"testing"
)

// The conflict message says what conflicts (the repository's copy, not an IDE
// override) and when -force is the answer, and that it discards the copy.
// Until release 4.1.26 it said to install once with -force for any
// difference.
func TestConflictErrorSaysWhenForceIsTheAnswer(t *testing.T) {
	err := &ConflictError{WorkspaceDir: "/ws", Conflicts: []Conflict{
		{Dir: "user_flows", Name: "a.uf.json", Reason: "a JetStore-installed file has been modified since it was installed"},
	}}
	msg := err.Error()
	for _, want := range []string{
		"user_flows/a.uf.json",
		"not a change saved in the\nworkspace IDE",
		"only when no difference listed\nabove is one to keep",
		"discards\nthe repository's copy",
		"does not touch an IDE override",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "If the difference is not yours") {
		t.Errorf("the message still gives -force for any difference:\n%s", msg)
	}
}
