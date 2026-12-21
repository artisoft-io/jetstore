package s3lifecycle

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestParseRulesAccepts(t *testing.T) {
	cases := []struct {
		value string
		want  map[string]int32
	}{
		{"", nil},
		{"  \n", nil},
		{"{}", map[string]int32{}},
		{`{"stage/process_name=": 15, "output/": 90}`, map[string]int32{"stage/process_name=": 15, "output/": 90}},
		{` { "a/" : 1 } `, map[string]int32{"a/": 1}},
		{`{"a/": 2147483647}`, map[string]int32{"a/": 2147483647}},
		// Verbatim: a prefix with no trailing slash is taken as written.
		{`{"data/in": 3}`, map[string]int32{"data/in": 3}},
	}
	for _, tc := range cases {
		got, err := ParseRules(tc.value)
		if err != nil {
			t.Errorf("ParseRules(%q) refused: %v", tc.value, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseRules(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestParseRulesRefuses(t *testing.T) {
	cases := []struct {
		value string
		want  []string // each must be in the error
	}{
		{`not json`, []string{"not valid JSON"}},
		{`[1, 2]`, []string{"not a JSON object"}},
		{`"a"`, []string{"not a JSON object"}},
		{`{"a/": 1`, []string{"not valid JSON"}},
		{`{"a/": 1} {"b/": 2}`, []string{"something follows"}},
		{`{"a/": 1.5}`, []string{`"a/" has 1.5`}},
		{`{"a/": 1.0}`, []string{`"a/" has 1.0`}},
		{`{"a/": 1e2}`, []string{`"a/" has 1e2`}},
		{`{"a/": "15"}`, []string{`the string "15"`}},
		{`{"a/": 0}`, []string{`"a/" has 0 days`}},
		{`{"a/": -3}`, []string{`"a/" has -3`}},
		{`{"a/": true}`, []string{`"a/" has true`}},
		{`{"a/": null}`, []string{`"a/" has null`}},
		{`{"a/": {"b": 1}}`, []string{`"a/" has an object`}},
		{`{"a/": [1]}`, []string{`"a/" has a list`}},
		{`{"a/": 2147483648}`, []string{"above 2147483647"}},
		{`{"": 1}`, []string{"a key is empty"}},
		{`{"/a/": 1}`, []string{`"/a/" starts with "/"`}},
		{`{" a/": 1}`, []string{`" a/" has leading or trailing whitespace`}},
		{`{"a/ ": 1}`, []string{`"a/ " has leading or trailing whitespace`}},
		{`{"a/": 1, "a/": 2}`, []string{`"a/" is given twice`}},
		{`{"` + strings.Repeat("k", 1025) + `": 1}`, []string{"1025 bytes"}},
		// Every fault is named, not only the first.
		{`{"/x": 1, "y/": 0, "z/": "q"}`, []string{`"/x"`, `"y/"`, `"z/"`}},
	}
	for _, tc := range cases {
		got, err := ParseRules(tc.value)
		if err == nil {
			t.Errorf("ParseRules(%q) = %v, want it refused", tc.value, got)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("ParseRules(%q): error %q does not mention %s", tc.value, err, w)
			}
		}
	}
}

func TestParseRulesRefusesMoreThanS3Takes(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := range MaxRules + 1 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"p%d/": 1`, i)
	}
	b.WriteString("}")
	if _, err := ParseRules(b.String()); err == nil || !strings.Contains(err.Error(), "limit of 1000") {
		t.Fatalf("1001 rules: err = %v, want the limit named", err)
	}
}

func TestCanonicalJSON(t *testing.T) {
	a, _ := ParseRules(`{ "output/": 90, "stage/": 15 }`)
	b, _ := ParseRules(`{"stage/":15,"output/":90}`)
	if CanonicalJSON(a) != CanonicalJSON(b) || CanonicalJSON(a) != `{"output/":90,"stage/":15}` {
		t.Fatalf("canonical forms %s and %s", CanonicalJSON(a), CanonicalJSON(b))
	}
}

func TestEntriesAndRule(t *testing.T) {
	got := Entries("jetstore-", map[string]int32{"stage/": 15, "output/": 90, "a/": 7})
	want := []Entry{{"jetstore-1", "a/", 7}, {"jetstore-2", "output/", 90}, {"jetstore-3", "stage/", 15}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Entries = %v, want %v", got, want)
	}
	r := Rule(want[2])
	if aws.ToString(r.ID) != "jetstore-3" || r.Status != types.ExpirationStatusEnabled ||
		aws.ToString(r.Filter.Prefix) != "stage/" || aws.ToInt32(r.Expiration.Days) != 15 ||
		aws.ToInt32(r.NoncurrentVersionExpiration.NoncurrentDays) != 1 ||
		aws.ToInt32(r.AbortIncompleteMultipartUpload.DaysAfterInitiation) != 7 ||
		r.Prefix != nil || r.Transitions != nil {
		t.Fatalf("Rule = %+v", r)
	}
}

func TestOwnsRule(t *testing.T) {
	cases := []struct {
		prefix, id string
		want       bool
	}{
		{"jetstore-", "jetstore-1", true},
		{"jetstore-", "jetstore-120", true},
		{"jetstore-", "jetstore-", false},
		{"jetstore-", "jetstore-1a", false},
		{"jetstore-", "client-rule", false},
		// A stack with a suffix does not own the unsuffixed stack's rules, nor the reverse.
		{"jetstore-", "jetstore-uat-1", false},
		{"jetstore-uat-", "jetstore-1", false},
		{"jetstore-uat-", "jetstore-uat-1", true},
		{"jetstore2-", "jetstore-1", false},
		{"", "1", false},
	}
	for _, tc := range cases {
		if got := OwnsRule(tc.prefix, types.LifecycleRule{ID: aws.String(tc.id)}); got != tc.want {
			t.Errorf("OwnsRule(%q, %q) = %v, want %v", tc.prefix, tc.id, got, tc.want)
		}
	}
	if OwnsRule("jetstore-", types.LifecycleRule{}) {
		t.Error("a rule with no ID is owned")
	}
}

// clientRule uses every field a rule can carry, so that a merge that rebuilt
// it rather than carrying it over would show.
func clientRule() types.LifecycleRule {
	return types.LifecycleRule{
		ID:     aws.String("client-archive"),
		Status: types.ExpirationStatusDisabled,
		Filter: &types.LifecycleRuleFilter{And: &types.LifecycleRuleAndOperator{
			Prefix:                aws.String("archive/"),
			Tags:                  []types.Tag{{Key: aws.String("keep"), Value: aws.String("no")}},
			ObjectSizeGreaterThan: aws.Int64(128),
			ObjectSizeLessThan:    aws.Int64(1 << 30),
		}},
		Expiration:                     &types.LifecycleExpiration{Days: aws.Int32(400)},
		Transitions:                    []types.Transition{{Days: aws.Int32(30), StorageClass: types.TransitionStorageClassGlacier}},
		NoncurrentVersionTransitions:   []types.NoncurrentVersionTransition{{NoncurrentDays: aws.Int32(10), NewerNoncurrentVersions: aws.Int32(2), StorageClass: types.TransitionStorageClassStandardIa}},
		NoncurrentVersionExpiration:    &types.NoncurrentVersionExpiration{NoncurrentDays: aws.Int32(60), NewerNoncurrentVersions: aws.Int32(3)},
		AbortIncompleteMultipartUpload: &types.AbortIncompleteMultipartUpload{DaysAfterInitiation: aws.Int32(2)},
	}
}

// legacyRule uses the deprecated top-level Prefix, which S3 still returns for an old rule.
func legacyRule() types.LifecycleRule {
	return types.LifecycleRule{
		ID:         aws.String("legacy"),
		Status:     types.ExpirationStatusEnabled,
		Prefix:     aws.String("logs/"),
		Expiration: &types.LifecycleExpiration{ExpiredObjectDeleteMarker: aws.Bool(true)},
	}
}

func ownRules(prefix string, value string) []types.LifecycleRule {
	rules, err := ParseRules(value)
	if err != nil {
		panic(err)
	}
	var out []types.LifecycleRule
	for _, e := range Entries(prefix, rules) {
		out = append(out, Rule(e))
	}
	return out
}

func ids(rules []types.LifecycleRule) []string {
	var out []string
	for _, r := range rules {
		out = append(out, aws.ToString(r.ID))
	}
	return out
}

func TestPlans(t *testing.T) {
	mine := ownRules("jetstore-", `{"stage/": 15, "output/": 90}`)
	mineChanged := ownRules("jetstore-", `{"stage/": 20}`)
	theirs := ownRules("jetstore-uat-", `{"uat/stage/": 5}`)

	cases := []struct {
		name    string
		plan    func() (Plan, error)
		action  Action
		want    []types.LifecycleRule
		wantErr string
	}{
		{"create on a bucket with no configuration",
			func() (Plan, error) { return PlanApply(nil, "jetstore-", mine) },
			Put, mine, ""},
		{"create keeps a client rule untouched, all its fields, and its place",
			func() (Plan, error) {
				return PlanApply([]types.LifecycleRule{clientRule(), legacyRule()}, "jetstore-", mine)
			},
			Put, append([]types.LifecycleRule{clientRule(), legacyRule()}, mine...), ""},
		{"create keeps another stack's rules",
			func() (Plan, error) { return PlanApply(theirs, "jetstore-", mine) },
			Put, append(theirs, mine...), ""},
		{"update replaces this stack's rules and only them",
			func() (Plan, error) {
				existing := append(append([]types.LifecycleRule{clientRule()}, mine...), theirs...)
				return PlanApply(existing, "jetstore-", mineChanged)
			},
			Put, append(append([]types.LifecycleRule{clientRule()}, theirs...), mineChanged...), ""},
		{"apply with no rules of its own on an empty bucket writes nothing",
			func() (Plan, error) { return PlanApply(nil, "jetstore-", nil) },
			Keep, nil, ""},
		{"apply with no rules of its own removes its last ones",
			func() (Plan, error) { return PlanApply(mine, "jetstore-", nil) },
			Delete, nil, ""},
		{"apply refuses a rule it does not own",
			func() (Plan, error) { return PlanApply(nil, "jetstore-", theirs) },
			Keep, nil, `"jetstore-uat-1" is not named by the prefix "jetstore-"`},
		{"apply refuses a configuration above S3's limit",
			func() (Plan, error) {
				var existing []types.LifecycleRule
				for i := range MaxRules - 1 {
					existing = append(existing, types.LifecycleRule{ID: aws.String(fmt.Sprintf("client-%d", i))})
				}
				// Its own rules already there are replaced, not counted twice.
				existing = append(existing, mine...)
				return PlanApply(existing, "jetstore-", mine)
			},
			Keep, nil, "1001 lifecycle rules, above S3's limit of 1000: it has 999 not written by this deployment, and this deployment sets 2"},
		{"delete leaves the client's rules and the other stack's",
			func() (Plan, error) {
				return PlanRemove(append(append([]types.LifecycleRule{clientRule()}, mine...), theirs...), "jetstore-"), nil
			},
			Put, append([]types.LifecycleRule{clientRule()}, theirs...), ""},
		{"delete of the last rules deletes the configuration",
			func() (Plan, error) { return PlanRemove(mine, "jetstore-"), nil },
			Delete, nil, ""},
		{"delete with none of its rules there writes nothing",
			func() (Plan, error) { return PlanRemove([]types.LifecycleRule{clientRule()}, "jetstore-"), nil },
			Keep, nil, ""},
		{"delete on a bucket with no configuration writes nothing",
			func() (Plan, error) { return PlanRemove(nil, "jetstore-"), nil },
			Keep, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.plan()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Action != tc.action {
				t.Fatalf("action %v, want %v", got.Action, tc.action)
			}
			if !reflect.DeepEqual(got.Rules, tc.want) {
				t.Fatalf("rules %v, want %v", ids(got.Rules), ids(tc.want))
			}
		})
	}
}

// The merge does not write into the configuration it was given.
func TestPlanApplyDoesNotAlterItsInput(t *testing.T) {
	existing := []types.LifecycleRule{clientRule(), legacyRule()}
	existing = append(existing, ownRules("jetstore-", `{"a/": 1}`)...)
	before := fmt.Sprintf("%+v", ids(existing))
	if _, err := PlanApply(existing[:2:3], "jetstore-", ownRules("jetstore-", `{"b/": 2}`)); err != nil {
		t.Fatal(err)
	}
	if after := fmt.Sprintf("%+v", ids(existing)); after != before {
		t.Fatalf("input changed from %s to %s", before, after)
	}
	if !reflect.DeepEqual(existing[0], clientRule()) {
		t.Fatal("the client rule was changed")
	}
}
