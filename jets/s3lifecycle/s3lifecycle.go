// Package s3lifecycle turns JETS_S3_LIFECYCLE_JSON into the expiration rules a
// deployment sets on the JetStore bucket, and merges them into a bucket's
// lifecycle configuration without touching a rule the deployment did not write.
//
// It is used twice: by the stack at synth, which refuses a value that does not
// parse (ParseRules) and, for a bucket the stack creates, writes the rules into
// the bucket's own LifecycleRules; and by the custom resource Lambda that sets
// the rules of an imported bucket at deploy time (cdk/jetstore_one/lambdas/s3_lifecycle),
// which reads the bucket's configuration, applies PlanApply or PlanRemove, and
// writes the result. Nothing here calls AWS.
//
// A rule belongs to a deployment when its ID is the deployment's rule prefix
// followed by digits only (OwnsRule). PutBucketLifecycleConfiguration replaces
// the whole configuration, so every other rule of the bucket is carried over
// as it was read.
package s3lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// MaxRules is S3's limit on the rules of one bucket's lifecycle configuration.
const MaxRules = 1000

// maxPrefixBytes is S3's limit on an object key, and so on a prefix that can match one.
const maxPrefixBytes = 1024

// NoncurrentDays is how long a version made noncurrent by a rule's expiration
// is kept, on a versioned bucket.
const NoncurrentDays = 1

// AbortIncompleteMultipartUploadDays is when the parts of an upload under a
// rule's prefix that was never completed are removed.
const AbortIncompleteMultipartUploadDays = 7

// Entry is one expiration rule: the objects under Prefix expire Days after
// their creation.
type Entry struct {
	ID     string
	Prefix string
	Days   int32
}

// ParseRules reads the value of JETS_S3_LIFECYCLE_JSON: a JSON object from an
// object-key prefix to an expiration in whole days, such as
// {"stage/": 15, "output/": 90}. Empty, or only whitespace, is no rules and no
// error. It refuses, naming every fault it finds:
//   - anything but one JSON object of numbers;
//   - a key that is empty, starts with "/", has leading or trailing whitespace,
//     or is longer than an S3 key;
//   - the same key twice;
//   - a value that is not a positive whole number of days (a fraction, an
//     exponent, a string, zero or a negative number), or one above 2147483647;
//   - more than MaxRules entries.
//
// Keys are taken verbatim: "data/in" also matches "data/input/", so a folder's
// prefix should end in "/".
func ParseRules(value string) (map[string]int32, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(value))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("not valid JSON: %v", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object: write {\"<key prefix>\": <days>, ...}")
	}
	rules := make(map[string]int32)
	var faults []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("not valid JSON: %v", err)
		}
		key := tok.(string) // an object's key is always a string token
		tok, err = dec.Token()
		if err != nil {
			return nil, fmt.Errorf("not valid JSON: %v", err)
		}
		if _, ok := tok.(json.Delim); ok {
			// Skip the nested value so the rest of the object is still read.
			if err := skipNested(dec); err != nil {
				return nil, fmt.Errorf("not valid JSON: %v", err)
			}
		}
		if fault := keyFault(key); fault != "" {
			faults = append(faults, fault)
			continue
		}
		if _, seen := rules[key]; seen {
			faults = append(faults, fmt.Sprintf("the key %q is given twice", key))
			continue
		}
		days, fault := daysOf(key, tok)
		if fault != "" {
			faults = append(faults, fault)
			continue
		}
		rules[key] = days
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, fmt.Errorf("not valid JSON: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("not valid JSON: something follows the object")
	}
	if len(faults) > 0 {
		return nil, errors.New(strings.Join(faults, "; "))
	}
	if len(rules) > MaxRules {
		return nil, fmt.Errorf("%d rules, above S3's limit of %d for a bucket", len(rules), MaxRules)
	}
	return rules, nil
}

// skipNested reads the rest of an object or a list whose opening delimiter was just read.
func skipNested(dec *json.Decoder) error {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '{' || d == '[' {
				depth++
			} else {
				depth--
			}
		}
	}
	return nil
}

func keyFault(key string) string {
	switch {
	case key == "":
		return "a key is empty: a rule over the whole bucket is not taken"
	case strings.TrimSpace(key) != key:
		return fmt.Sprintf("the key %q has leading or trailing whitespace", key)
	case strings.HasPrefix(key, "/"):
		return fmt.Sprintf("the key %q starts with \"/\": an S3 key prefix does not", key)
	case len(key) > maxPrefixBytes:
		return fmt.Sprintf("a key of %d bytes is longer than an S3 key can be (%d)", len(key), maxPrefixBytes)
	}
	return ""
}

var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

func daysOf(key string, tok json.Token) (int32, string) {
	n, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Sprintf("the key %q has %s, not a whole number of days", key, describe(tok))
	}
	if !wholeNumber.MatchString(n.String()) {
		return 0, fmt.Sprintf("the key %q has %s, not a positive whole number of days", key, n.String())
	}
	days, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil || days > math.MaxInt32 {
		return 0, fmt.Sprintf("the key %q has %s days, above %d", key, n.String(), math.MaxInt32)
	}
	if days < 1 {
		return 0, fmt.Sprintf("the key %q has %s days: a rule expires objects after 1 day or more", key, n.String())
	}
	return int32(days), ""
}

func describe(tok json.Token) string {
	switch v := tok.(type) {
	case string:
		return fmt.Sprintf("the string %q", v)
	case bool:
		return fmt.Sprintf("%v", v)
	case nil:
		return "null"
	case json.Delim:
		if v == '{' {
			return "an object"
		}
		return "a list"
	}
	return fmt.Sprintf("%v", tok)
}

// CanonicalJSON is the rules as JSON with the keys sorted and no whitespace, so
// that two spellings of one value give the custom resource the same property,
// and a redeployment with the value unchanged updates nothing.
func CanonicalJSON(rules map[string]int32) string {
	b, err := json.Marshal(rules) // encoding/json sorts a map's keys
	if err != nil {
		panic(err) // a map of string to int32 always marshals
	}
	return string(b)
}

// Entries are the rules in a stable order, the prefixes sorted, each with its
// ID: rulePrefix followed by its position, from 1.
func Entries(rulePrefix string, rules map[string]int32) []Entry {
	prefixes := make([]string, 0, len(rules))
	for p := range rules {
		prefixes = append(prefixes, p)
	}
	slices.Sort(prefixes)
	out := make([]Entry, 0, len(prefixes))
	for i, p := range prefixes {
		out = append(out, Entry{ID: fmt.Sprintf("%s%d", rulePrefix, i+1), Prefix: p, Days: rules[p]})
	}
	return out
}

// Rule is the S3 lifecycle rule of an entry: enabled, filtered by the prefix,
// expiring current versions after the entry's days and noncurrent versions
// after NoncurrentDays, and aborting incomplete multipart uploads after
// AbortIncompleteMultipartUploadDays.
func Rule(e Entry) types.LifecycleRule {
	return types.LifecycleRule{
		ID:                             aws.String(e.ID),
		Status:                         types.ExpirationStatusEnabled,
		Filter:                         &types.LifecycleRuleFilter{Prefix: aws.String(e.Prefix)},
		Expiration:                     &types.LifecycleExpiration{Days: aws.Int32(e.Days)},
		NoncurrentVersionExpiration:    &types.NoncurrentVersionExpiration{NoncurrentDays: aws.Int32(NoncurrentDays)},
		AbortIncompleteMultipartUpload: &types.AbortIncompleteMultipartUpload{DaysAfterInitiation: aws.Int32(AbortIncompleteMultipartUploadDays)},
	}
}

// OwnsRule says whether the rule was written by the deployment whose rule
// prefix is rulePrefix: its ID is the prefix followed by one or more digits and
// nothing else. Digits only, so that a stack whose prefix is a prefix of
// another's ("jetstore-" and "jetstore-uat-") does not take the other's rules.
func OwnsRule(rulePrefix string, rule types.LifecycleRule) bool {
	if rule.ID == nil || rulePrefix == "" {
		return false
	}
	rest, found := strings.CutPrefix(*rule.ID, rulePrefix)
	return found && wholeNumber.MatchString(rest)
}

// Action is what a plan does to the bucket's lifecycle configuration.
type Action int

const (
	// Keep leaves the configuration as it is: there is nothing to write.
	Keep Action = iota
	// Put writes Plan.Rules as the bucket's whole configuration.
	Put
	// Delete removes the bucket's configuration: no rule is left.
	Delete
)

func (a Action) String() string {
	switch a {
	case Keep:
		return "keep"
	case Put:
		return "put"
	case Delete:
		return "delete"
	}
	return fmt.Sprintf("Action(%d)", int(a))
}

// Plan is the configuration to write.
type Plan struct {
	Action Action
	Rules  []types.LifecycleRule
}

// others are the rules of existing that rulePrefix does not own, in their order.
func others(existing []types.LifecycleRule, rulePrefix string) (kept []types.LifecycleRule, removed int) {
	for _, r := range existing {
		if OwnsRule(rulePrefix, r) {
			removed++
			continue
		}
		kept = append(kept, r)
	}
	return kept, removed
}

// PlanApply is the configuration after a Create or an Update: every rule of
// existing that rulePrefix does not own, unchanged and in its order, then own.
// It refuses a configuration of more than MaxRules rules, which S3 would refuse,
// naming how many the bucket holds of its own.
func PlanApply(existing []types.LifecycleRule, rulePrefix string, own []types.LifecycleRule) (Plan, error) {
	for _, r := range own {
		if !OwnsRule(rulePrefix, r) {
			return Plan{}, fmt.Errorf("rule %q is not named by the prefix %q", aws.ToString(r.ID), rulePrefix)
		}
	}
	kept, _ := others(existing, rulePrefix)
	if n := len(kept) + len(own); n > MaxRules {
		return Plan{}, fmt.Errorf(
			"the bucket would hold %d lifecycle rules, above S3's limit of %d: it has %d not written by this deployment, and this deployment sets %d",
			n, MaxRules, len(kept), len(own))
	}
	merged := append(slices.Clone(kept), own...)
	if len(merged) == 0 {
		if len(existing) == 0 {
			return Plan{Action: Keep}, nil
		}
		return Plan{Action: Delete}, nil
	}
	return Plan{Action: Put, Rules: merged}, nil
}

// PlanRemove is the configuration after a Delete: the rules of existing that
// rulePrefix does not own, unchanged and in their order. When it owns none, the
// plan keeps the configuration; when no rule is left, it deletes it.
func PlanRemove(existing []types.LifecycleRule, rulePrefix string) Plan {
	kept, removed := others(existing, rulePrefix)
	switch {
	case removed == 0:
		return Plan{Action: Keep}
	case len(kept) == 0:
		return Plan{Action: Delete}
	}
	return Plan{Action: Put, Rules: kept}
}
