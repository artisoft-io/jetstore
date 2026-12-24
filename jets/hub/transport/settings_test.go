package transport

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// env is a getenv over a map, so a case states every setting it sets.
func env(m map[string]string) func(string) string {
	return func(name string) string { return m[name] }
}

// Every setting unset is off on both sides, which is every stack that has never
// heard of the hub.
func TestUnsetIsOff(t *testing.T) {
	for _, name := range append(HubSettingNames(), SpokeSettingNames()...) {
		t.Setenv(name, "placeholder")
		os.Unsetenv(name)
	}
	if _, ok, err := HubSettingsFromEnv(); ok || err != nil {
		t.Errorf("HubSettingsFromEnv with nothing set gave ok=%v, %v; want off", ok, err)
	}
	if _, ok, err := SpokeSettingsFromEnv(); ok || err != nil {
		t.Errorf("SpokeSettingsFromEnv with nothing set gave ok=%v, %v; want off", ok, err)
	}
	// Set and empty is unset: the CDK has always passed unset variables as empty strings.
	for _, name := range append(HubSettingNames(), SpokeSettingNames()...) {
		t.Setenv(name, "")
	}
	if _, ok, err := HubSettingsFromEnv(); ok || err != nil {
		t.Errorf("HubSettingsFromEnv with everything empty gave ok=%v, %v; want off", ok, err)
	}
	if _, ok, err := SpokeSettingsFromEnv(); ok || err != nil {
		t.Errorf("SpokeSettingsFromEnv with everything empty gave ok=%v, %v; want off", ok, err)
	}
}

// The settings are read when the function is called, not when the package loads.
func TestSettingsAreReadWhenCalled(t *testing.T) {
	t.Setenv(EnvHubStackID, "")
	t.Setenv(EnvHubBucket, "")
	if _, ok, _ := SpokeSettingsFromEnv(); ok {
		t.Fatal("a spoke before the settings are set")
	}
	t.Setenv(EnvHubStackID, "spoke-1")
	t.Setenv(EnvHubBucket, "hub-bucket")
	if s, ok, err := SpokeSettingsFromEnv(); !ok || err != nil || s.StackID != "spoke-1" {
		t.Fatalf("after setting them, SpokeSettingsFromEnv gave %+v, %v, %v", s, ok, err)
	}
}

func TestSpokeSettings(t *testing.T) {
	s, ok, err := spokeSettingsFrom(env(map[string]string{
		EnvHubStackID: "spoke-1", EnvHubBucket: "hub-bucket.example", EnvHubBucketRegion: "us-west-2",
		EnvHubPublishIntervalMin: "15", EnvHubPollIntervalMin: "5", EnvHubNoAcoData: "TRUE",
	}))
	want := SpokeSettings{StackID: "spoke-1", Bucket: "hub-bucket.example", BucketRegion: "us-west-2",
		PublishInterval: 15 * time.Minute, PollInterval: 5 * time.Minute, NoAcoData: true}
	if err != nil || !ok || s != want {
		t.Fatalf("got %+v, %v, %v; want %+v", s, ok, err, want)
	}
	if r := s.Region("us-east-1"); r != "us-west-2" {
		t.Errorf("Region gave %s, want the bucket's", r)
	}

	s, ok, err = spokeSettingsFrom(env(map[string]string{EnvHubStackID: "spoke-1", EnvHubBucket: "hub-bucket"}))
	if err != nil || !ok || s.PublishInterval != 0 || s.PollInterval != 0 || s.NoAcoData || s.Region("us-east-1") != "us-east-1" {
		t.Errorf("the two required settings alone gave %+v, %v, %v; want both loops off, suppression on, the stack's region", s, ok, err)
	}
}

func TestSpokeSettingsRefusals(t *testing.T) {
	base := func(extra map[string]string) map[string]string {
		m := map[string]string{EnvHubStackID: "spoke-1", EnvHubBucket: "hub-bucket"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for what, m := range map[string]map[string]string{
		"a bucket and no stack_id":   {EnvHubBucket: "hub-bucket"},
		"a stack_id and no bucket":   {EnvHubStackID: "spoke-1"},
		"an interval and no spoke":   {EnvHubPublishIntervalMin: "15"},
		"a region and no spoke":      {EnvHubBucketRegion: "us-west-2"},
		"no-aco and no spoke":        {EnvHubNoAcoData: "true"},
		"a malformed stack_id":       base(map[string]string{EnvHubStackID: "Spoke_1"}),
		"a bucket with a scheme":     base(map[string]string{EnvHubBucket: "s3://hub-bucket"}),
		"a bucket with a path":       base(map[string]string{EnvHubBucket: "hub-bucket/spokes"}),
		"a malformed region":         base(map[string]string{EnvHubBucketRegion: "west"}),
		"a zero interval":            base(map[string]string{EnvHubPublishIntervalMin: "0"}),
		"a negative interval":        base(map[string]string{EnvHubPollIntervalMin: "-5"}),
		"an interval with a unit":    base(map[string]string{EnvHubPollIntervalMin: "5m"}),
		"an interval over a week":    base(map[string]string{EnvHubPublishIntervalMin: "10081"}),
		"no-aco that is not a bool":  base(map[string]string{EnvHubNoAcoData: "yes"}),
		"no-aco that is a near-miss": base(map[string]string{EnvHubNoAcoData: "ture"}),
	} {
		if s, ok, err := spokeSettingsFrom(env(m)); err == nil {
			t.Errorf("%s: accepted, giving %+v, %v", what, s, ok)
		}
	}
}

func TestHubSettings(t *testing.T) {
	h, ok, err := hubSettingsFrom(env(map[string]string{
		EnvHubEnabled: "true",
		EnvHubSpokesJSON: `[{"stack_id": "spoke-1", "account": "111111111111", "group": "Line of business A"},
			{"stack_id": "spoke-2", "account": "222222222222"}]`,
	}))
	want := HubSettings{
		Spokes:         []Spoke{{"spoke-1", "111111111111", "Line of business A"}, {"spoke-2", "222222222222", ""}},
		SilentAfter:    DefaultSilentAfter,
		IngestInterval: DefaultIngestInterval,
	}
	if err != nil || !ok || !reflect.DeepEqual(h, want) {
		t.Fatalf("got %+v, %v, %v; want %+v", h, ok, err, want)
	}

	h, ok, err = hubSettingsFrom(env(map[string]string{
		EnvHubEnabled: "true", EnvHubSpokesJSON: `[{"stack_id": "spoke-1", "account": "111111111111"}]`,
		EnvHubSilentAfterMin: "60", EnvHubForwardKinds: "run_summary, alarm_state",
		EnvHubStackID: "mid-hub", EnvHubBucket: "parent-bucket",
	}))
	if err != nil || !ok || h.SilentAfter != time.Hour || !reflect.DeepEqual(h.ForwardKinds, []string{"run_summary", "alarm_state"}) {
		t.Errorf("a hub that is a spoke gave %+v, %v, %v", h, ok, err)
	}

	if _, ok, err := hubSettingsFrom(env(map[string]string{EnvHubEnabled: "false"})); ok || err != nil {
		t.Errorf("JETS_HUB_ENABLED=false gave ok=%v, %v; want off", ok, err)
	}
}

// The ingestion interval is 5 minutes when unset, and at most 15, the period of
// the hub's alarms.
func TestHubIngestInterval(t *testing.T) {
	one := `[{"stack_id": "spoke-1", "account": "111111111111"}]`
	for v, want := range map[string]time.Duration{"": 5 * time.Minute, "1": time.Minute, "15": 15 * time.Minute} {
		h, ok, err := hubSettingsFrom(env(map[string]string{EnvHubEnabled: "true", EnvHubSpokesJSON: one,
			EnvHubIngestIntervalMin: v}))
		if err != nil || !ok || h.IngestInterval != want {
			t.Errorf("%s=%q gave %v, %v, %v; want %v", EnvHubIngestIntervalMin, v, h.IngestInterval, ok, err, want)
		}
	}
	if !slices.Contains(HubSettingNames(), EnvHubIngestIntervalMin) {
		t.Errorf("HubSettingNames does not name %s, so the CDK would not pass it to the apiserver", EnvHubIngestIntervalMin)
	}
}

func TestHubSettingsRefusals(t *testing.T) {
	one := `[{"stack_id": "spoke-1", "account": "111111111111"}]`
	for what, m := range map[string]map[string]string{
		"a hub with no spokes list":             {EnvHubEnabled: "true"},
		"enabled that is not a bool":            {EnvHubEnabled: "yes", EnvHubSpokesJSON: one},
		"a spokes list and not a hub":           {EnvHubSpokesJSON: one},
		"silent-after and not a hub":            {EnvHubSilentAfterMin: "60"},
		"forward kinds and not a hub":           {EnvHubForwardKinds: "run_summary"},
		"forward kinds on a hub with no parent": {EnvHubEnabled: "true", EnvHubSpokesJSON: one, EnvHubForwardKinds: "run_summary"},
		"a malformed forward kind": {EnvHubEnabled: "true", EnvHubSpokesJSON: one, EnvHubForwardKinds: "Run-Summary",
			EnvHubStackID: "mid-hub", EnvHubBucket: "parent-bucket"},
		"an empty forward kind": {EnvHubEnabled: "true", EnvHubSpokesJSON: one, EnvHubForwardKinds: "run_summary,,alarm_state",
			EnvHubStackID: "mid-hub", EnvHubBucket: "parent-bucket"},
		"a forward kind twice": {EnvHubEnabled: "true", EnvHubSpokesJSON: one, EnvHubForwardKinds: "run_summary,run_summary",
			EnvHubStackID: "mid-hub", EnvHubBucket: "parent-bucket"},
		"a zero silent-after":           {EnvHubEnabled: "true", EnvHubSpokesJSON: one, EnvHubSilentAfterMin: "0"},
		"ingest interval and not a hub": {EnvHubIngestIntervalMin: "5"},
		"a zero ingest interval":        {EnvHubEnabled: "true", EnvHubSpokesJSON: one, EnvHubIngestIntervalMin: "0"},
		"an ingest interval past the alarms' period": {EnvHubEnabled: "true", EnvHubSpokesJSON: one,
			EnvHubIngestIntervalMin: "16"},
		"an ingest interval that is not a number": {EnvHubEnabled: "true", EnvHubSpokesJSON: one,
			EnvHubIngestIntervalMin: "5m"},
		"a hub listing itself": {EnvHubEnabled: "true", EnvHubSpokesJSON: one,
			EnvHubStackID: "spoke-1", EnvHubBucket: "parent-bucket"},
	} {
		if h, ok, err := hubSettingsFrom(env(m)); err == nil {
			t.Errorf("%s: accepted, giving %+v, %v", what, h, ok)
		}
	}
}

func TestParseSpokesJSONRefusals(t *testing.T) {
	for what, raw := range map[string]string{
		"not JSON":                `spoke-1:111111111111`,
		"an object, not an array": `{"stack_id": "spoke-1", "account": "111111111111"}`,
		"an empty list":           `[]`,
		"null":                    `null`,
		"an unknown field":        `[{"stack_id": "spoke-1", "account": "111111111111", "acount": "x"}]`,
		"text after the array":    `[{"stack_id": "spoke-1", "account": "111111111111"}] []`,
		"no stack_id":             `[{"account": "111111111111"}]`,
		"a malformed stack_id":    `[{"stack_id": "Spoke 1", "account": "111111111111"}]`,
		"no account":              `[{"stack_id": "spoke-1"}]`,
		"a short account":         `[{"stack_id": "spoke-1", "account": "11111111111"}]`,
		"an account as a number":  `[{"stack_id": "spoke-1", "account": 111111111111}]`,
		"an account with an arn":  `[{"stack_id": "spoke-1", "account": "arn:aws:iam::111111111111:root"}]`,
		"a group with free text":  `[{"stack_id": "spoke-1", "account": "111111111111", "group": "a <b> group"}]`,
		"a long group":            `[{"stack_id": "spoke-1", "account": "111111111111", "group": "` + strings.Repeat("g", 65) + `"}]`,
		"a stack_id listed twice": `[{"stack_id": "spoke-1", "account": "111111111111"}, {"stack_id": "spoke-1", "account": "222222222222"}]`,
		"an account listed twice": `[{"stack_id": "spoke-1", "account": "111111111111"}, {"stack_id": "spoke-2", "account": "111111111111"}]`,
	} {
		if got, err := ParseSpokesJSON(raw); err == nil {
			t.Errorf("%s: accepted, giving %+v", what, got)
		}
	}
}

// A hub takes MaxSpokes spokes, 150, and refuses one more with a message that says
// what to do instead.
func TestParseSpokesJSONTakesAtMostMaxSpokes(t *testing.T) {
	list := func(n int) string {
		var items []string
		for i := range n {
			items = append(items, fmt.Sprintf(`{"stack_id": "spoke-%d", "account": "%012d"}`, i+1, 100000000000+i))
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	if MaxSpokes != 150 {
		t.Errorf("MaxSpokes is %d; the cap is 150, and its comment and the CDK's measurement say why", MaxSpokes)
	}
	if got, err := ParseSpokesJSON(list(MaxSpokes)); err != nil || len(got) != MaxSpokes {
		t.Errorf("%d spokes: %d read, %v; want all of them", MaxSpokes, len(got), err)
	}
	_, err := ParseSpokesJSON(list(MaxSpokes + 1))
	if err == nil {
		t.Fatalf("%d spokes: accepted", MaxSpokes+1)
	}
	for _, want := range []string{"151 spokes", "at most 150", "second hub", "parent hub"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%d spokes: %q does not say %q", MaxSpokes+1, err, want)
		}
	}
	// The hub's settings refuse it too, which is what the synth and the apiserver read.
	_, ok, err := hubSettingsFrom(env(map[string]string{EnvHubEnabled: "true", EnvHubSpokesJSON: list(MaxSpokes + 1)}))
	if ok || err == nil || !strings.Contains(err.Error(), EnvHubSpokesJSON) {
		t.Errorf("hubSettingsFrom with %d spokes gave ok=%v, %v; want a refusal naming %s", MaxSpokes+1, ok, err, EnvHubSpokesJSON)
	}
}

func TestValidateBucketName(t *testing.T) {
	for _, ok := range []string{"abc", "hub-bucket", "hub.bucket.example", "a1-b2"} {
		if err := ValidateBucketName(ok); err != nil {
			t.Errorf("ValidateBucketName(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ab", "Hub", "-hub", "hub-", "hub..bucket", "hub_bucket", "s3://hub", "hub/x", strings.Repeat("a", 64)} {
		if err := ValidateBucketName(bad); err == nil {
			t.Errorf("ValidateBucketName(%q) accepted it", bad)
		}
	}
}

// A spoke's address is its stack_id and the account the CDK sets on its
// apiserver; with no account it has none, and a malformed one is refused.
func TestSpokeAddress(t *testing.T) {
	base := map[string]string{EnvHubStackID: "spoke-1", EnvHubBucket: "hub-bucket"}
	s, ok, err := spokeSettingsFrom(env(base))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := s.Address(); err == nil || !strings.Contains(err.Error(), EnvHubSelfAccount) {
		t.Errorf("a spoke with no account gave an address, or an error not naming %s: %v", EnvHubSelfAccount, err)
	}
	base[EnvHubSelfAccount] = "111111111111"
	s, _, err = spokeSettingsFrom(env(base))
	if a, aerr := s.Address(); err != nil || aerr != nil || a != (Address{Account: "111111111111", StackID: "spoke-1"}) {
		t.Errorf("the address is %+v, %v, %v", a, err, aerr)
	}
	base[EnvHubSelfAccount] = "1111"
	if _, _, err := spokeSettingsFrom(env(base)); err == nil || !strings.Contains(err.Error(), EnvHubSelfAccount) {
		t.Errorf("a malformed account gave %v, want an error naming %s", err, EnvHubSelfAccount)
	}
	// The account alone does not make a stack a spoke: it is not a deployment setting.
	if _, ok, err := spokeSettingsFrom(env(map[string]string{EnvHubSelfAccount: "111111111111"})); ok || err != nil {
		t.Errorf("the account alone gave ok=%v, %v; want off", ok, err)
	}
	if !slices.Contains(SpokeSettingNames(), EnvHubStackID) || slices.Contains(SpokeSettingNames(), EnvHubSelfAccount) {
		t.Errorf("%s is a deployment setting: %v", EnvHubSelfAccount, SpokeSettingNames())
	}
	if a := (Spoke{StackID: "spoke-2", Account: "222222222222", Group: "g"}).Address(); a != (Address{Account: "222222222222", StackID: "spoke-2"}) {
		t.Errorf("Spoke.Address gave %+v", a)
	}
}
