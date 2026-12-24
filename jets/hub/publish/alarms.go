package publish

import (
	"context"
	"fmt"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// Alarm is one of the stack's alarms as the publisher sends it: its name, its
// state and when that state began. Its state reason is not here, so it cannot be
// sent.
type Alarm struct {
	Name      string
	State     string
	ChangedAt time.Time
}

// AlarmSource reads the stack's alarms.
type AlarmSource interface {
	Alarms(ctx context.Context) ([]Alarm, error)
}

// DescribeAlarmsAPI is the part of the CloudWatch client CloudWatchAlarms calls.
type DescribeAlarmsAPI interface {
	DescribeAlarms(ctx context.Context, in *cloudwatch.DescribeAlarmsInput, opts ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error)
}

// CloudWatchAlarms reads the stack's alarms by name with cloudwatch:DescribeAlarms,
// which the CDK grants a spoke's task role (build_hub.go, buildSpokeSide). An
// account may hold several stacks' alarms, and their names (with the stack's
// suffix, JETS_STACK_SUFFIX) are all that tells them apart, so it asks for the
// stack's own names (JETS_HUB_ALARM_NAMES) and nothing else.
type CloudWatchAlarms struct {
	API   DescribeAlarmsAPI
	Names []string
}

// describeAlarmsMaxNames is DescribeAlarms' limit on AlarmNames.
const describeAlarmsMaxNames = 100

// NewCloudWatchAlarms returns a CloudWatchAlarms in the stack's own region
// (awsi.JetStoreRegion), with the process's credentials.
func NewCloudWatchAlarms(ctx context.Context, names []string) (*CloudWatchAlarms, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(awsi.JetStoreRegion()))
	if err != nil {
		return nil, fmt.Errorf("while loading aws configuration: %v", err)
	}
	return &CloudWatchAlarms{API: cloudwatch.NewFromConfig(cfg), Names: names}, nil
}

// Alarms implements AlarmSource: the metric and composite alarms of Names that
// exist, each with its state and when the state began.
func (c *CloudWatchAlarms) Alarms(ctx context.Context) ([]Alarm, error) {
	var out []Alarm
	for start := 0; start < len(c.Names); start += describeAlarmsMaxNames {
		names := c.Names[start:min(start+describeAlarmsMaxNames, len(c.Names))]
		var token *string
		for {
			res, err := c.API.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{
				AlarmNames: names,
				AlarmTypes: []cwtypes.AlarmType{cwtypes.AlarmTypeMetricAlarm, cwtypes.AlarmTypeCompositeAlarm},
				NextToken:  token,
			})
			if err != nil {
				return nil, err
			}
			for _, a := range res.MetricAlarms {
				out = append(out, alarmOf(a.AlarmName, a.StateValue, a.StateUpdatedTimestamp))
			}
			for _, a := range res.CompositeAlarms {
				out = append(out, alarmOf(a.AlarmName, a.StateValue, a.StateUpdatedTimestamp))
			}
			if res.NextToken == nil || *res.NextToken == "" {
				break
			}
			token = res.NextToken
		}
	}
	return out, nil
}

func alarmOf(name *string, state cwtypes.StateValue, at *time.Time) Alarm {
	return Alarm{Name: aws.ToString(name), State: string(state), ChangedAt: aws.ToTime(at).UTC()}
}
