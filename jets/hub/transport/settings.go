package transport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The deployment settings. The CDK passes each to the apiserver only when the
// deployment sets it, and builds nothing for the hub when none is set; an unset
// setting, or an empty one, is off. Both sides read them through the functions
// below, so the synth refuses what the apiserver would refuse.
const (
	// EnvHubEnabled, "true", makes the stack a hub.
	EnvHubEnabled = "JETS_HUB_ENABLED"
	// EnvHubSpokesJSON lists the spokes allowed to write to the hub's bucket.
	EnvHubSpokesJSON = "JETS_HUB_SPOKES_JSON"
	// EnvHubSilentAfterMin is the minutes without a batch after which a spoke is silent.
	EnvHubSilentAfterMin = "JETS_HUB_SILENT_AFTER_MIN"
	// EnvHubForwardKinds, on a hub that is a spoke, lists the record kinds it forwards to its parent.
	EnvHubForwardKinds = "JETS_HUB_FORWARD_KINDS"
	// EnvHubIngestIntervalMin is how often, in minutes, the hub's ingestion reads its spokes' batches.
	EnvHubIngestIntervalMin = "JETS_HUB_INGEST_INTERVAL_MIN"

	// EnvHubStackID is the stack's stack_id in its parent hub's fleet.
	EnvHubStackID = "JETS_HUB_STACK_ID"
	// EnvHubBucket is the parent hub's bucket.
	EnvHubBucket = "JETS_HUB_BUCKET"
	// EnvHubBucketRegion is the parent hub's bucket's region, when it is not the stack's.
	EnvHubBucketRegion = "JETS_HUB_BUCKET_REGION"
	// EnvHubPublishIntervalMin turns the publisher on, every so many minutes.
	EnvHubPublishIntervalMin = "JETS_HUB_PUBLISH_INTERVAL_MIN"
	// EnvHubPollIntervalMin turns the poll for requests on, every so many minutes.
	EnvHubPollIntervalMin = "JETS_HUB_POLL_INTERVAL_MIN"
	// EnvHubNoAcoData, "true", turns off small-count suppression. Unset suppresses.
	EnvHubNoAcoData = "JETS_HUB_NO_ACO_DATA"

	// EnvHubSelfBucket is the hub's own bucket, set by the CDK on a hub's
	// apiserver. It is not a deployment setting: the deployment does not name the
	// bucket, the stack creates it.
	EnvHubSelfBucket = "JETS_HUB_SELF_BUCKET"

	// EnvHubAlarmNames is the names of the stack's own CloudWatch alarms,
	// comma-separated, set by the CDK on a spoke's apiserver so the publisher
	// reports those alarms and no other stack's. It is not a deployment
	// setting, and so not in SpokeSettingNames: the stack names its alarms
	// (with JETS_STACK_SUFFIX appended), and an account may hold several
	// stacks' alarms, which nothing but their names tells apart.
	EnvHubAlarmNames = "JETS_HUB_ALARM_NAMES"

	// EnvHubSelfAccount is the stack's own AWS account, set by the CDK on a
	// spoke's apiserver: the first segment of every key the spoke writes or
	// reads (Address). It is not a deployment setting, and so not in
	// SpokeSettingNames: the stack's account is the account it is deployed to.
	// The CDK sets it rather than the apiserver asking STS, so a spoke's keys do
	// not depend on a call that may fail at start.
	EnvHubSelfAccount = "JETS_HUB_SELF_ACCOUNT"

	// EnvHubMetricSuffix is the stack's suffix (JETS_STACK_SUFFIX), set by the
	// CDK on a hub's apiserver when the stack has one, so its ingestion writes
	// the metrics its own alarms watch and no other hub stack's in the account
	// (HubMetricName). It is not a deployment setting.
	EnvHubMetricSuffix = "JETS_HUB_METRIC_SUFFIX"
)

// HubSettingNames are the hub's deployment settings, in the order of the spec.
func HubSettingNames() []string {
	return []string{EnvHubEnabled, EnvHubSpokesJSON, EnvHubSilentAfterMin, EnvHubForwardKinds,
		EnvHubIngestIntervalMin}
}

// SpokeSettingNames are the spoke's deployment settings, in the order of the spec.
func SpokeSettingNames() []string {
	return []string{EnvHubStackID, EnvHubBucket, EnvHubBucketRegion,
		EnvHubPublishIntervalMin, EnvHubPollIntervalMin, EnvHubNoAcoData}
}

// DefaultSilentAfter is how long a spoke may go without a batch before the hub
// counts it silent, when JETS_HUB_SILENT_AFTER_MIN is unset.
const DefaultSilentAfter = 180 * time.Minute

// DefaultIngestInterval is how often the hub's ingestion runs when
// JETS_HUB_INGEST_INTERVAL_MIN is unset.
const DefaultIngestInterval = 5 * time.Minute

// MaxIngestIntervalMin bounds JETS_HUB_INGEST_INTERVAL_MIN. The hub's alarms
// read the largest count the ingestion wrote in a period of this many minutes
// (HubAlarmPeriodMin), and missing data is not breaching, so a cycle longer
// than the period would leave periods with no count and let an alarm return to
// OK while its cause stands.
const MaxIngestIntervalMin = 15

// maxIntervalMin bounds every other setting in minutes: a week.
const maxIntervalMin = 7 * 24 * 60

// SpokeSettings are a spoke's settings.
type SpokeSettings struct {
	// StackID is this stack's stack_id in its parent's fleet.
	StackID string
	// Bucket is the parent hub's bucket.
	Bucket string
	// BucketRegion is the bucket's region; empty means the stack's own.
	BucketRegion string
	// PublishInterval is how often the publisher runs; zero means it does not.
	PublishInterval time.Duration
	// PollInterval is how often the spoke polls for requests; zero means it does not.
	PollInterval time.Duration
	// NoAcoData turns off small-count suppression. False, the default, suppresses.
	NoAcoData bool
	// Account is the stack's own AWS account, JETS_HUB_SELF_ACCOUNT, which the
	// CDK sets on the apiserver; empty at synth, when the CDK reads the settings.
	Account string
}

// Address is where the spoke's objects are in its parent's bucket. It needs
// JETS_HUB_SELF_ACCOUNT, which the stack's template sets on a spoke's apiserver.
func (s SpokeSettings) Address() (Address, error) {
	if s.Account == "" {
		return Address{}, fmt.Errorf("%s is not set; the stack's template sets it on a spoke's apiserver", EnvHubSelfAccount)
	}
	a := Address{Account: s.Account, StackID: s.StackID}
	return a, a.Validate()
}

// Region is the bucket's region: BucketRegion, or ownRegion when it is empty.
func (s SpokeSettings) Region(ownRegion string) string {
	if s.BucketRegion != "" {
		return s.BucketRegion
	}
	return ownRegion
}

// Spoke is one entry of JETS_HUB_SPOKES_JSON.
type Spoke struct {
	StackID string `json:"stack_id"`
	// Account is the spoke's AWS account, which the bucket policy grants.
	Account string `json:"account"`
	// Group seeds the spoke's group in the hub's registry; it may be empty.
	Group string `json:"group"`
}

// Address is where the spoke's objects are in the hub's bucket.
func (s Spoke) Address() Address { return Address{Account: s.Account, StackID: s.StackID} }

// HubSettings are a hub's settings.
type HubSettings struct {
	// Spokes are the spokes allowed to write, at least one.
	Spokes []Spoke
	// SilentAfter is how long a spoke may go without a batch before it is silent.
	SilentAfter time.Duration
	// ForwardKinds, on a hub that is a spoke, are the record kinds it forwards to
	// its parent; nil forwards every kind.
	ForwardKinds []string
	// IngestInterval is how often the ingestion reads the spokes' batches.
	IngestInterval time.Duration
}

// SpokeSettingsFromEnv reads the spoke's settings now. ok is false when the stack
// is not a spoke: JETS_HUB_STACK_ID and JETS_HUB_BUCKET both unset, and then any
// other spoke setting is an error, as is either of the two without the other.
func SpokeSettingsFromEnv() (s SpokeSettings, ok bool, err error) {
	return spokeSettingsFrom(os.Getenv)
}

func spokeSettingsFrom(getenv func(string) string) (SpokeSettings, bool, error) {
	var s SpokeSettings
	s.StackID = getenv(EnvHubStackID)
	s.Bucket = getenv(EnvHubBucket)
	if s.StackID == "" && s.Bucket == "" {
		for _, name := range SpokeSettingNames() {
			if getenv(name) != "" {
				return SpokeSettings{}, false, fmt.Errorf("%s is set but the stack is not a spoke: set %s and %s too, or unset it",
					name, EnvHubStackID, EnvHubBucket)
			}
		}
		return SpokeSettings{}, false, nil
	}
	if s.StackID == "" {
		return SpokeSettings{}, false, fmt.Errorf("%s is set and %s is not: a spoke needs both", EnvHubBucket, EnvHubStackID)
	}
	if s.Bucket == "" {
		return SpokeSettings{}, false, fmt.Errorf("%s is set and %s is not: a spoke needs both", EnvHubStackID, EnvHubBucket)
	}
	if err := ValidateStackID(s.StackID); err != nil {
		return SpokeSettings{}, false, fmt.Errorf("%s: %v", EnvHubStackID, err)
	}
	if err := ValidateBucketName(s.Bucket); err != nil {
		return SpokeSettings{}, false, fmt.Errorf("%s: %v", EnvHubBucket, err)
	}
	s.BucketRegion = getenv(EnvHubBucketRegion)
	if s.BucketRegion != "" && !regionPattern.MatchString(s.BucketRegion) {
		return SpokeSettings{}, false, fmt.Errorf("%s=%q is not an AWS region", EnvHubBucketRegion, s.BucketRegion)
	}
	var err error
	if s.PublishInterval, err = minutesFrom(getenv, EnvHubPublishIntervalMin, 0); err != nil {
		return SpokeSettings{}, false, err
	}
	if s.PollInterval, err = minutesFrom(getenv, EnvHubPollIntervalMin, 0); err != nil {
		return SpokeSettings{}, false, err
	}
	if s.NoAcoData, err = boolFrom(getenv, EnvHubNoAcoData); err != nil {
		return SpokeSettings{}, false, err
	}
	if s.Account = getenv(EnvHubSelfAccount); s.Account != "" {
		if err := ValidateAccount(s.Account); err != nil {
			return SpokeSettings{}, false, fmt.Errorf("%s: %v", EnvHubSelfAccount, err)
		}
	}
	return s, true, nil
}

// HubSettingsFromEnv reads the hub's settings now. ok is false when the stack is
// not a hub: JETS_HUB_ENABLED unset or false, and then any other hub setting is
// an error. A hub needs a spokes list.
func HubSettingsFromEnv() (h HubSettings, ok bool, err error) {
	return hubSettingsFrom(os.Getenv)
}

func hubSettingsFrom(getenv func(string) string) (HubSettings, bool, error) {
	enabled, err := boolFrom(getenv, EnvHubEnabled)
	if err != nil {
		return HubSettings{}, false, err
	}
	if !enabled {
		for _, name := range HubSettingNames()[1:] {
			if getenv(name) != "" {
				return HubSettings{}, false, fmt.Errorf("%s is set but the stack is not a hub: set %s=true, or unset it", name, EnvHubEnabled)
			}
		}
		return HubSettings{}, false, nil
	}
	var h HubSettings
	raw := getenv(EnvHubSpokesJSON)
	if raw == "" {
		return HubSettings{}, false, fmt.Errorf("%s=true and %s is not set: a hub needs the list of its spokes", EnvHubEnabled, EnvHubSpokesJSON)
	}
	if h.Spokes, err = ParseSpokesJSON(raw); err != nil {
		return HubSettings{}, false, fmt.Errorf("%s: %v", EnvHubSpokesJSON, err)
	}
	// A hub that is a spoke of another hub must not list itself among its spokes:
	// a record's path would name it twice.
	if self := getenv(EnvHubStackID); self != "" {
		for _, s := range h.Spokes {
			if s.StackID == self {
				return HubSettings{}, false, fmt.Errorf("%s lists %q, which is this stack's own %s", EnvHubSpokesJSON, self, EnvHubStackID)
			}
		}
	}
	if h.SilentAfter, err = minutesFrom(getenv, EnvHubSilentAfterMin, DefaultSilentAfter); err != nil {
		return HubSettings{}, false, err
	}
	if h.IngestInterval, err = boundedMinutesFrom(getenv, EnvHubIngestIntervalMin, DefaultIngestInterval, MaxIngestIntervalMin); err != nil {
		return HubSettings{}, false, err
	}
	if v := getenv(EnvHubForwardKinds); v != "" {
		if getenv(EnvHubBucket) == "" {
			return HubSettings{}, false, fmt.Errorf("%s is set but this hub is not a spoke of another hub (%s is not set): it has nowhere to forward to",
				EnvHubForwardKinds, EnvHubBucket)
		}
		if h.ForwardKinds, err = ParseForwardKinds(v); err != nil {
			return HubSettings{}, false, fmt.Errorf("%s: %v", EnvHubForwardKinds, err)
		}
	}
	return h, true, nil
}

// accountPattern is an AWS account id.
var accountPattern = regexp.MustCompile(`^[0-9]{12}$`)

// regionPattern is the shape of an AWS region name, such as us-east-1 or us-gov-west-1.
var regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

// bucketPattern is a bucket name S3 accepts today: 3 to 63 lower-case letters,
// digits, dots and hyphens, starting and ending with a letter or a digit.
var bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// groupPattern is a spoke's group: letters, digits, spaces and _ . / -, at most
// 64 characters. It is shown on the fleet screen and is not free text.
var groupPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _./-]{0,63}$`)

// kindPattern is a record kind, as JETS_HUB_FORWARD_KINDS names one.
var kindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// ValidateBucketName refuses a name that is not a bucket name S3 accepts.
func ValidateBucketName(name string) error {
	if !bucketPattern.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("%q is not an S3 bucket name (3 to 63 lower-case letters, digits, dots and hyphens; no s3:// and no path)", name)
	}
	return nil
}

// MaxSpokes is the most spokes one hub takes, a decision rather than a limit
// AWS sets, to be revisited if a fleet needs more.
//
// What it keeps clear of is S3's bound on a bucket policy, 20 KB. The hub's
// bucket policy names every spoke's account as a principal of three statements
// (buildHubSide, cdk/jetstore_one/stack/build_hub.go), so it grows by about 99
// bytes a spoke: measured 2026-12-20 at 1,727 bytes for 2 spokes and 11,429 for
// 100, with the bucket's name at its longest, which puts S3's bound near 190
// spokes. At 150 the policy is 16,379 bytes, 4,101 short of the bound
// (TestHubBucketPolicyAtMaxSpokes holds both numbers), which leaves room for a
// statement added to the policy later without moving the cap.
//
// There are two ways past it. A fleet larger than 150 is a tree: a hub may be a
// spoke of another hub, so a second hub takes the spokes past 150, and the two
// report to a parent hub (or the second to the first). And where every spoke is
// in one AWS Organization, the three statements could name the organization
// (an aws:PrincipalOrgID condition) in place of the accounts, and the policy
// would no longer grow by spoke; that is a change to buildHubSide, not built.
const MaxSpokes = 150

// ParseSpokesJSON reads JETS_HUB_SPOKES_JSON: a JSON array of objects with
// stack_id, account and an optional group, and no other field. It refuses an
// empty list, a list of more than MaxSpokes, a malformed stack_id, account or
// group, and a stack_id or an account listed twice. An account is the principal
// the bucket policy grants, so two stacks in one account could not be told
// apart: each could write the other's prefix.
func ParseSpokesJSON(raw string) ([]Spoke, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var spokes []Spoke
	if err := dec.Decode(&spokes); err != nil {
		return nil, fmt.Errorf("not a JSON array of {\"stack_id\", \"account\", \"group\"}: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("not a JSON array of {\"stack_id\", \"account\", \"group\"}: text after the array")
	}
	if len(spokes) == 0 {
		return nil, errors.New("the list has no spoke")
	}
	if len(spokes) > MaxSpokes {
		return nil, fmt.Errorf("the list has %d spokes and a hub takes at most %d: give the others to a second hub, "+
			"and make the two spokes of a parent hub, or the second a spoke of this one, so the fleet is a tree",
			len(spokes), MaxSpokes)
	}
	stackIDs := map[string]bool{}
	accounts := map[string]bool{}
	for i, s := range spokes {
		if err := ValidateStackID(s.StackID); err != nil {
			return nil, fmt.Errorf("spoke %d: %v", i+1, err)
		}
		if !accountPattern.MatchString(s.Account) {
			return nil, fmt.Errorf("spoke %d (%s): account %q is not a 12-digit AWS account id", i+1, s.StackID, s.Account)
		}
		if s.Group != "" && !groupPattern.MatchString(s.Group) {
			return nil, fmt.Errorf("spoke %d (%s): group %q is not 1 to 64 letters, digits, spaces or _ . / - starting with a letter or a digit", i+1, s.StackID, s.Group)
		}
		if stackIDs[s.StackID] {
			return nil, fmt.Errorf("spoke %d: stack_id %q is listed twice", i+1, s.StackID)
		}
		if accounts[s.Account] {
			return nil, fmt.Errorf("spoke %d (%s): account %s is listed twice; one account is one principal, so two stacks in it could each write the other's prefix",
				i+1, s.StackID, s.Account)
		}
		stackIDs[s.StackID] = true
		accounts[s.Account] = true
	}
	return spokes, nil
}

// ParseForwardKinds reads JETS_HUB_FORWARD_KINDS: record kinds, comma-separated,
// each lower-case letters, digits and underscores. An empty item or a kind named
// twice is refused. Whether a kind is one the contract defines is the
// forwarder's check: this package does not import the contract.
func ParseForwardKinds(raw string) ([]string, error) {
	var kinds []string
	seen := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		k := strings.TrimSpace(item)
		if !kindPattern.MatchString(k) {
			return nil, fmt.Errorf("%q is not a record kind (lower-case letters, digits and underscores, starting with a letter)", k)
		}
		if seen[k] {
			return nil, fmt.Errorf("%q is listed twice", k)
		}
		seen[k] = true
		kinds = append(kinds, k)
	}
	return kinds, nil
}

// minutesFrom reads a setting in whole minutes, 1 to a week; unset gives def.
func minutesFrom(getenv func(string) string, name string, def time.Duration) (time.Duration, error) {
	return boundedMinutesFrom(getenv, name, def, maxIntervalMin)
}

// boundedMinutesFrom reads a setting in whole minutes, 1 to max; unset gives def.
func boundedMinutesFrom(getenv func(string) string, name string, def time.Duration, max int) (time.Duration, error) {
	v := getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > max {
		return 0, fmt.Errorf("%s=%q is not a whole number of minutes from 1 to %d", name, v, max)
	}
	return time.Duration(n) * time.Minute, nil
}

// boolFrom reads a setting that is true or false, in any case; unset is false.
// Anything else is refused, so a typo cannot pass for either.
func boolFrom(getenv func(string) string, name string) (bool, error) {
	switch v := getenv(name); strings.ToLower(v) {
	case "":
		return false, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("%s=%q is neither true nor false", name, v)
	}
}
