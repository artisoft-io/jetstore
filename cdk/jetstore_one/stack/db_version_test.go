package stack

import (
	"encoding/json"
	"reflect"
	"testing"

	awscdk "github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsec2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsrds"
	"github.com/aws/aws-cdk-go/awscdk/v2/awss3"
	jsii "github.com/aws/jsii-runtime-go"
)

func TestResolveDbVersion(t *testing.T) {
	cases := []struct {
		name, requested, current, want string
		kept                           bool
	}{
		{"unset, new cluster: the default", "", "", "15.10", false},
		{"new cluster: as requested", "15.17", "", "15.17", false},
		{"cluster upgraded past the request: the cluster's", "15.10", "15.17", "15.17", true},
		{"minor compared as a number, not a string", "15.9", "15.10", "15.10", true},
		{"unset, cluster upgraded: the cluster's", "", "15.15", "15.15", true},
		{"request above the cluster: an upgrade", "15.17", "15.15", "15.17", false},
		{"request a new major: an upgrade", "16.4", "15.17", "16.4", false},
		{"cluster on a higher major: the cluster's", "15.17", "16.4", "16.4", true},
		{"equal", "15.15", "15.15", "15.15", false},
	}
	for _, c := range cases {
		got, msg, err := ResolveDbVersion(c.requested, c.current)
		if err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
			continue
		}
		if got.String() != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
		if (msg != "") != c.kept {
			t.Errorf("%s: message %q, expecting one: %v", c.name, msg, c.kept)
		}
	}
}

func TestResolveDbVersionRefusesWhatIsNotAVersion(t *testing.T) {
	for _, requested := range []string{"15", "15.x", "v15.10", "15.10.1", "latest"} {
		if _, _, err := ResolveDbVersion(requested, ""); err == nil {
			t.Errorf("JETS_DB_VERSION %q: expecting an error", requested)
		}
	}
	if _, _, err := ResolveDbVersion("15.10", "15.10.mysql_aurora.3"); err == nil {
		t.Errorf("an unreadable cluster version: expecting an error")
	}
}

func TestValidateMaintenanceWindow(t *testing.T) {
	for _, w := range []string{"sun:07:00-sun:07:30", "Sat:23:30-Sun:00:30", "mon:00:00-mon:01:00"} {
		if err := ValidateMaintenanceWindow(w); err != nil {
			t.Errorf("%q: unexpected error %v", w, err)
		}
	}
	for _, w := range []string{"", "sun:7:00-sun:07:30", "sun:24:00-mon:00:30", "sunday:07:00-sunday:07:30", "sun:07:00"} {
		if err := ValidateMaintenanceWindow(w); err == nil {
			t.Errorf("%q: expecting an error", w)
		}
	}
}

// clusterTemplate synthesises an Aurora cluster configured as NewJetstoreOneStack configures
// it, S3 buckets included, on the given engine version, and returns the stack's template.
func clusterTemplate(version awsrds.AuroraPostgresEngineVersion) map[string]any {
	app := awscdk.NewApp(nil)
	stack := awscdk.NewStack(app, jsii.String("TestStack"), nil)
	vpc := awsec2.NewVpc(stack, jsii.String("Vpc"), nil)
	bucket := awss3.NewBucket(stack, jsii.String("Bucket"), nil)
	awsrds.NewDatabaseCluster(stack, jsii.String("pgCluster"), &awsrds.DatabaseClusterProps{
		Engine: awsrds.DatabaseClusterEngine_AuroraPostgres(&awsrds.AuroraPostgresClusterEngineProps{
			Version: version,
		}),
		ClusterIdentifier: jsii.String(DbClusterName),
		Writer: awsrds.ClusterInstance_ServerlessV2(jsii.String("ClusterInstance"), &awsrds.ServerlessV2ClusterInstanceProps{
			AllowMajorVersionUpgrade: jsii.Bool(true),
			AutoMinorVersionUpgrade:  jsii.Bool(true),
		}),
		Parameters:      &map[string]*string{"rds.force_ssl": jsii.String("1")},
		Vpc:             vpc,
		S3ExportBuckets: &[]awss3.IBucket{bucket},
		S3ImportBuckets: &[]awss3.IBucket{bucket},
	})
	return *assertions.Template_FromStack(stack, nil).ToJSON()
}

// ofVersion is the engine version as NewJetstoreOneStack declares it.
func ofVersion(v string) awsrds.AuroraPostgresEngineVersion {
	dv, err := ParseDbVersion(v)
	if err != nil {
		panic(err)
	}
	return awsrds.AuroraPostgresEngineVersion_Of(jsii.String(dv.String()), jsii.String(dv.MajorString()),
		&awsrds.AuroraPostgresEngineFeatures{S3Import: jsii.Bool(true), S3Export: jsii.Bool(true)})
}

// TestEngineVersionOfMatchesTheConstant establishes that declaring the version with
// AuroraPostgresEngineVersion_Of, as the stack does since the switch on JETS_DB_VERSION was
// removed, synthesises the same template as the constant the switch chose, for each version
// it knew: a deployment that sets the same JETS_DB_VERSION changes nothing.
// It runs the CDK through jsii, so it needs node, and takes seconds rather than milliseconds.
func TestEngineVersionOfMatchesTheConstant(t *testing.T) {
	constants := map[string]awsrds.AuroraPostgresEngineVersion{
		"14.5":  awsrds.AuroraPostgresEngineVersion_VER_14_5(),
		"15.10": awsrds.AuroraPostgresEngineVersion_VER_15_10(),
		"15.15": awsrds.AuroraPostgresEngineVersion_VER_15_15(),
		"15.17": awsrds.AuroraPostgresEngineVersion_VER_15_17(),
	}
	for v, constant := range constants {
		want := clusterTemplate(constant)
		got := clusterTemplate(ofVersion(v))
		if !reflect.DeepEqual(want, got) {
			wj, _ := json.MarshalIndent(want, "", " ")
			gj, _ := json.MarshalIndent(got, "", " ")
			t.Errorf("%s: the templates differ\nconstant:\n%s\nOf:\n%s", v, wj, gj)
		}
	}
	// The control: a different version must give a different template, or the comparison
	// above compares nothing.
	if reflect.DeepEqual(clusterTemplate(constants["15.10"]), clusterTemplate(ofVersion("15.17"))) {
		t.Errorf("15.10 and 15.17 synthesise the same template: the test does not see the version")
	}
}
