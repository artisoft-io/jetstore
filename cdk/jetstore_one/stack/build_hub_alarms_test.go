package stack

import (
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	awselb "github.com/aws/aws-cdk-go/awscdk/v2/awselasticloadbalancingv2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsrds"
	"github.com/aws/jsii-runtime-go"
)

// A spoke's apiserver gets the name of every alarm the stack creates, suffix included,
// so the publisher reports this stack's alarms and no other's: the stack below has every
// alarm the app adds (AddJetStoreAlarms, AddElbAlarms on the UI's load balancer,
// AddRdsAlarms, AddLambdaErrorAlarms and the hub's own), and each alarm's name is in
// JETS_HUB_ALARM_NAMES. A stack that is not a spoke gets no list.
func TestStackAlarmNamesNameEveryAlarm(t *testing.T) {
	for _, suffix := range []string{"", "Two"} {
		clearHubSettings(t)
		t.Setenv(transport.EnvHubEnabled, "true")
		t.Setenv(transport.EnvHubSpokesJSON, twoSpokes)
		t.Setenv(transport.EnvHubStackID, "mid-hub")
		t.Setenv(transport.EnvHubBucket, spokeBucket)
		stack, jsComp := newAlarmTestStack(t)
		jsComp.EcsTaskRole = awsiam.NewRole(stack, jsii.String("taskRole"), &awsiam.RoleProps{
			AssumedBy: awsiam.NewServicePrincipal(jsii.String("ecs-tasks.amazonaws.com"), nil),
		})
		props := &JetstoreOneStackProps{StackSuffix: suffix, CpuUtilizationAlarmThreshold: jsii.Number(80),
			DbMinCapacity: jsii.Number(0.5), DbMaxCapacity: jsii.Number(8)}
		vpc := awsec2.NewVpc(stack, jsii.String("Vpc"), nil)
		elb := awselb.NewApplicationLoadBalancer(stack, jsii.String("UiElb"), &awselb.ApplicationLoadBalancerProps{Vpc: vpc})
		rds := awsrds.NewDatabaseCluster(stack, jsii.String("pgCluster"), &awsrds.DatabaseClusterProps{
			Engine: awsrds.DatabaseClusterEngine_AuroraPostgres(&awsrds.AuroraPostgresClusterEngineProps{
				Version: awsrds.AuroraPostgresEngineVersion_VER_16_4(),
			}),
			Writer: awsrds.ClusterInstance_ServerlessV2(jsii.String("ClusterInstance"), nil),
			Vpc:    vpc,
		})
		jsComp.BuildHub(stack, stack, props, nil)
		AddElbAlarms(stack, "UiElb", elb, nil, props)
		AddJetStoreAlarms(stack, nil, props)
		jsComp.AddLambdaErrorAlarms(stack, nil, props)
		AddRdsAlarms(stack, rds, nil, props)

		listed := jsComp.HubUiEnvironment[transport.EnvHubAlarmNames]
		if listed == nil {
			t.Fatalf("suffix %q: no %s on the apiserver", suffix, transport.EnvHubAlarmNames)
		}
		names := strings.Split(*listed, ",")
		found := assertions.Template_FromStack(stack, nil).FindResources(jsii.String("AWS::CloudWatch::Alarm"), nil)
		if len(*found) < 10 {
			t.Fatalf("suffix %q: the stack has %d alarms, want every kind of them", suffix, len(*found))
		}
		for id, r := range *found {
			name, _ := (*r)["Properties"].(map[string]any)["AlarmName"].(string)
			if !slices.Contains(names, name) {
				t.Errorf("suffix %q: alarm %s, named %q, is not in %s (%v)", suffix, id, name, transport.EnvHubAlarmNames, names)
			}
			if !strings.HasSuffix(name, suffix) {
				t.Errorf("suffix %q: alarm %q does not end with the suffix", suffix, name)
			}
		}
	}

	clearHubSettings(t)
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, twoSpokes)
	stack, jsComp := newHubTestStack(t)
	jsComp.BuildHub(stack, stack, &JetstoreOneStackProps{}, nil)
	if _, ok := jsComp.HubUiEnvironment[transport.EnvHubAlarmNames]; ok {
		t.Errorf("a hub that is not a spoke got %s", transport.EnvHubAlarmNames)
	}
}
