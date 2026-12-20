package publish

import (
	"slices"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// The contract's alarm_state.state vocabulary is CloudWatch's: the states
// alarmOf passes on as they are. It is a closed enum, so a state CloudWatch
// adds is a new contract version; this test says when that happens.
func TestTheAlarmStatesAreCloudWatchs(t *testing.T) {
	var vocab []string
	for _, f := range contract.FieldsOf(string(contract.KindAlarmState)) {
		if f.Name == "state" {
			vocab = f.Vocabulary
		}
	}
	var states []string
	for _, s := range cwtypes.StateValue("").Values() {
		states = append(states, string(s))
	}
	if !slices.Equal(slices.Sorted(slices.Values(vocab)), slices.Sorted(slices.Values(states))) {
		t.Errorf("alarm_state.state's vocabulary is %v, CloudWatch's states %v", vocab, states)
	}
}
