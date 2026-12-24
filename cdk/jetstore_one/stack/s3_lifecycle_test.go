package stack

import (
	"strings"
	"testing"
)

func TestLifecycleRulePrefix(t *testing.T) {
	for suffix, want := range map[string]string{"": "jetstore-", "Uat": "jetstoreUat-", "-dev": "jetstore-dev-"} {
		if got := (&JetstoreOneStackProps{StackSuffix: suffix}).LifecycleRulePrefix(); got != want {
			t.Errorf("suffix %q: prefix %q, want %q", suffix, got, want)
		}
	}
}

func TestS3LifecycleRulesFromEnv(t *testing.T) {
	for _, value := range []string{"", "  ", "{}", " { } "} {
		t.Setenv(S3LifecycleEnv, value)
		if rules, err := S3LifecycleRulesFromEnv(); err != nil || rules != nil {
			t.Errorf("%q: rules %v, err %v; want none", value, rules, err)
		}
		if CreatedBucketLifecycleRules("jetstore-", nil) != nil {
			t.Error("no rules give a bucket rules")
		}
	}
	t.Setenv(S3LifecycleEnv, `{"jetstore/stage/": 15}`)
	if rules, err := S3LifecycleRulesFromEnv(); err != nil || rules["jetstore/stage/"] != 15 || len(rules) != 1 {
		t.Errorf("rules %v, err %v", rules, err)
	}
	t.Setenv(S3LifecycleEnv, `{"jetstore/stage/": "15"}`)
	if _, err := S3LifecycleRulesFromEnv(); err == nil || !strings.HasPrefix(err.Error(), S3LifecycleEnv+": ") {
		t.Errorf("err %v, want one naming the variable", err)
	}
}
