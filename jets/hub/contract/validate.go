package contract

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// RefusalClass says which rule a refused object broke. It is all a refusal
// records (jetsapi.hub_ingest_refusal.refusal_class): never the content.
type RefusalClass string

const (
	// RefusedMalformed: not JSON, or JSON of the wrong shape.
	RefusedMalformed RefusalClass = "malformed"
	// RefusedUnsupportedVersion: a contract version this decoder does not speak.
	RefusedUnsupportedVersion RefusalClass = "unsupported_version"
	// RefusedUnknownKind: a kind outside the vocabulary, or one not allowed
	// where it was found (a control kind in a batch, a kind other than the one
	// expected in a single object).
	RefusedUnknownKind RefusalClass = "unknown_kind"
	// RefusedUnknownField: a field the contract does not name.
	RefusedUnknownField RefusalClass = "unknown_field"
	// RefusedMissingField: a field of the contract absent, or a required one null.
	RefusedMissingField RefusalClass = "missing_field"
	// RefusedInvalidValue: a value of the wrong shape for its field.
	RefusedInvalidValue RefusalClass = "invalid_value"
	// RefusedInvalidPath: an origin, path and sender that do not agree, or a
	// path that repeats a stack_id.
	RefusedInvalidPath RefusalClass = "invalid_path"
	// RefusedEmptyBatch: a batch with no envelope.
	RefusedEmptyBatch RefusalClass = "empty_batch"
)

// RefusalClasses is every class this package refuses with. The ingestion may
// record classes of its own beside them, for what only it can see, such as a
// sender that is not the stack_id of the prefix it wrote under.
func RefusalClasses() []RefusalClass {
	return []RefusalClass{RefusedMalformed, RefusedUnsupportedVersion, RefusedUnknownKind,
		RefusedUnknownField, RefusedMissingField, RefusedInvalidValue, RefusedInvalidPath,
		RefusedEmptyBatch}
}

// Error is a refusal by the encoder or the decoder. Its message names the
// class and, for a field the contract names, the field: never a value, and
// never the name of a field the contract does not name, since that name came
// from the refused object.
type Error struct {
	Class RefusalClass
	// Scope and Field locate the refusal, when it is at a registered field.
	Scope string
	Field string
}

func (e *Error) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("hub contract: %s at %s.%s", e.Class, e.Scope, e.Field)
	}
	if e.Scope != "" {
		return fmt.Sprintf("hub contract: %s in %s", e.Class, e.Scope)
	}
	return fmt.Sprintf("hub contract: %s", e.Class)
}

func refuse(class RefusalClass, scope, field string) error {
	return &Error{Class: class, Scope: scope, Field: field}
}

var (
	tokenPattern  = regexp.MustCompile(`^[A-Za-z0-9._:+*$-]{1,128}$`)
	commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

func validName(s string) bool {
	if s == "" || len(s) > 128 || strings.ContainsAny(s, "/@=") {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// validateObject checks a decoded JSON object against scope: every key a
// field of scope, every field of scope present, and every value of its field's
// shape.
func validateObject(scope string, v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return refuse(RefusedMalformed, scope, "")
	}
	for key := range obj {
		if _, ok := lookup(scope, key); !ok {
			return refuse(RefusedUnknownField, scope, "")
		}
	}
	for _, f := range FieldsOf(scope) {
		val, present := obj[f.Name]
		if !present {
			return refuse(RefusedMissingField, scope, f.Name)
		}
		if val == nil {
			if f.Required {
				return refuse(RefusedMissingField, scope, f.Name)
			}
			continue
		}
		if f.Type == FieldRecord {
			// The record's scope is the envelope's kind, checked first by
			// validateEnvelope.
			kind, _ := obj["kind"].(string)
			if err := validateObject(kind, val); err != nil {
				return err
			}
			continue
		}
		if !validValueOf(f, val) {
			return refuse(RefusedInvalidValue, scope, f.Name)
		}
		if f.Type == FieldList {
			for _, item := range val.([]any) {
				if err := validateObject(f.Of, item); err != nil {
					return err
				}
			}
		}
	}
	if check, ok := crossChecks[scope]; ok {
		if field := check(obj); field != "" {
			return refuse(RefusedInvalidValue, scope, field)
		}
	}
	return nil
}

// validValueOf reports whether a non-null val has f's shape. A list's items
// are checked by validateObject.
func validValueOf(f Field, val any) bool {
	switch f.Type {
	case FieldName:
		s, ok := val.(string)
		return ok && validName(s)
	case FieldToken, FieldOpenEnum:
		// An open enum's vocabulary is checked at its origin only
		// (checkOriginVocabularies).
		s, ok := val.(string)
		return ok && tokenPattern.MatchString(s)
	case FieldEnum:
		s, ok := val.(string)
		return ok && slices.Contains(f.Vocabulary, s)
	case FieldCommit:
		s, ok := val.(string)
		return ok && commitPattern.MatchString(s)
	case FieldStackID:
		s, ok := val.(string)
		return ok && ValidStackID(s)
	case FieldSender:
		s, ok := val.(string)
		return ok && (s == "" || ValidStackID(s))
	case FieldStackIDs:
		items, ok := val.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			if s, ok := item.(string); !ok || !ValidStackID(s) {
				return false
			}
		}
		return true
	case FieldID:
		s, ok := val.(string)
		return ok && ValidID(s)
	case FieldRef:
		s, ok := val.(string)
		return ok && refPattern.MatchString(s)
	case FieldTimestamp:
		s, ok := val.(string)
		if !ok {
			return false
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		return err == nil && !t.IsZero()
	case FieldInteger:
		n, ok := val.(json.Number)
		if !ok {
			return false
		}
		_, err := strconv.ParseInt(string(n), 10, 64)
		return err == nil
	case FieldNumber:
		n, ok := val.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Float64()
		return err == nil
	case FieldCount:
		if s, ok := val.(string); ok {
			return s == SuppressedMarker
		}
		n, ok := val.(json.Number)
		if !ok {
			return false
		}
		i, err := strconv.ParseInt(string(n), 10, 64)
		return err == nil && i >= 0
	case FieldValue:
		s, ok := val.(string)
		return ok && validValue(s)
	case FieldParameters:
		obj, ok := val.(map[string]any)
		if !ok {
			return false
		}
		for name, p := range obj {
			if !tokenPattern.MatchString(name) || !scalarOrList(p) {
				return false
			}
		}
		return true
	case FieldRows:
		rows, ok := val.([]any)
		if !ok {
			return false
		}
		for _, row := range rows {
			obj, ok := row.(map[string]any)
			if !ok {
				return false
			}
			for _, cell := range obj {
				if !scalar(cell) {
					return false
				}
			}
		}
		return true
	case FieldList:
		_, ok := val.([]any)
		return ok
	}
	return false
}

func scalar(v any) bool {
	switch v.(type) {
	case nil, string, bool, json.Number:
		return true
	}
	return false
}

func scalarOrList(v any) bool {
	if items, ok := v.([]any); ok {
		for _, item := range items {
			if !scalar(item) {
				return false
			}
		}
		return true
	}
	return scalar(v)
}

// crossChecks are the rules between the fields of one scope. Each returns
// the field that breaks a rule, or "".
var crossChecks = map[string]func(map[string]any) string{
	string(KindDetection): func(o map[string]any) string {
		anomalyOnly := []string{"signal_type", "subject_type", "observed_value", "expected_min", "expected_max"}
		hypothesisOnly := []string{"cause_category", "locus", "confidence"}
		switch o["detection_kind"] {
		case DetectionAnomaly:
			if o["signal_type"] == nil {
				return "signal_type"
			}
			if o["subject_type"] == nil {
				return "subject_type"
			}
			for _, f := range hypothesisOnly {
				if o[f] != nil {
					return f
				}
			}
		case DetectionHypothesis:
			if o["locus"] == nil {
				return "locus"
			}
			if o["confidence"] == nil {
				return "confidence"
			}
			for _, f := range anomalyOnly {
				if o[f] != nil {
					return f
				}
			}
		}
		return ""
	},
	string(KindRequest): func(o map[string]any) string {
		if o["request_kind"] == RequestRunRunbook && o["runbook"] == nil {
			return "runbook"
		}
		return ""
	},
	string(KindAck): func(o map[string]any) string {
		switch o["outcome"] {
		case AckAccepted:
			if o["refusal_class"] != nil {
				return "refusal_class"
			}
		case AckRefused:
			if o["refusal_class"] == nil {
				return "refusal_class"
			}
			if o["run_key"] != nil {
				return "run_key"
			}
		}
		return ""
	},
}

// validateEnvelope checks a decoded envelope: its version and kind first, so
// that an envelope of another version is refused as such rather than for a
// field this version does not name, then every field, then its origin, path
// and sender together.
func validateEnvelope(v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return refuse(RefusedMalformed, ScopeEnvelope, "")
	}
	if n, ok := obj["contract_version"].(json.Number); !ok || string(n) != strconv.Itoa(ContractVersion) {
		return refuse(RefusedUnsupportedVersion, ScopeEnvelope, "contract_version")
	}
	if k, ok := obj["kind"].(string); !ok || !Kind(k).Known() {
		return refuse(RefusedUnknownKind, ScopeEnvelope, "kind")
	}
	if err := validateObject(ScopeEnvelope, obj); err != nil {
		return err
	}
	kind := Kind(obj["kind"].(string))
	origin := obj["origin"].(string)
	sender := obj["sender"].(string)
	var path []string
	for _, p := range obj["path"].([]any) {
		path = append(path, p.(string))
	}
	if err := checkPath(kind, origin, path, sender); err != nil {
		return err
	}
	return nil
}

// checkPath holds origin, path and sender together: no stack_id twice (a
// cycle), the sender the last hop, and a request neither forwarded nor sent
// by a stack.
func checkPath(kind Kind, origin string, path []string, sender string) error {
	seen := map[string]bool{origin: true}
	for _, p := range path {
		if seen[p] {
			return refuse(RefusedInvalidPath, ScopeEnvelope, "path")
		}
		seen[p] = true
	}
	if !kind.IsUp() {
		if len(path) != 0 || sender != "" {
			return refuse(RefusedInvalidPath, ScopeEnvelope, "sender")
		}
		return nil
	}
	if !kind.IsTelemetry() && len(path) != 0 {
		// A control record goes one hop.
		return refuse(RefusedInvalidPath, ScopeEnvelope, "path")
	}
	want := origin
	if len(path) > 0 {
		want = path[len(path)-1]
	}
	if sender != want {
		return refuse(RefusedInvalidPath, ScopeEnvelope, "sender")
	}
	return nil
}

// checkOriginVocabularies refuses an open enum's value outside its vocabulary
// in every envelope of tree (a batch, or one envelope, as scope says) that its
// origin is encoding: one whose path is empty. It runs at encoding only, after
// the shape check, so a spoke never sends a value its own code does not know,
// while a decoder, and a hub forwarding a record it received, take any token:
// a value added to a vocabulary on a newer release is read by an older hub,
// and forwarded by it, as it was written.
func checkOriginVocabularies(scope string, tree any) error {
	var envs []any
	switch scope {
	case ScopeBatch:
		envs, _ = tree.(map[string]any)["envelopes"].([]any)
	case ScopeEnvelope:
		envs = []any{tree}
	}
	for _, e := range envs {
		env, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if path, _ := env["path"].([]any); len(path) > 0 {
			continue
		}
		var refused *Field
		walk(ScopeEnvelope, env, func(f Field, obj map[string]any) {
			if refused != nil || f.Type != FieldOpenEnum {
				return
			}
			if s, ok := obj[f.Name].(string); ok && !slices.Contains(f.Vocabulary, s) {
				refused = &f
			}
		})
		if refused != nil {
			return refuse(RefusedInvalidValue, refused.Scope, refused.Name)
		}
	}
	return nil
}

// validateBatch checks a decoded batch: every envelope, each of a telemetry
// kind, all from one sender.
func validateBatch(v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return refuse(RefusedMalformed, ScopeBatch, "")
	}
	for key := range obj {
		if _, ok := lookup(ScopeBatch, key); !ok {
			return refuse(RefusedUnknownField, ScopeBatch, "")
		}
	}
	id, ok := obj["batch_id"].(string)
	if !ok || !ValidID(id) {
		return refuse(RefusedInvalidValue, ScopeBatch, "batch_id")
	}
	envs, ok := obj["envelopes"].([]any)
	if !ok {
		return refuse(RefusedMalformed, ScopeBatch, "envelopes")
	}
	if len(envs) == 0 {
		return refuse(RefusedEmptyBatch, ScopeBatch, "envelopes")
	}
	var sender string
	for i, e := range envs {
		if err := validateEnvelope(e); err != nil {
			return err
		}
		env := e.(map[string]any)
		if !Kind(env["kind"].(string)).IsTelemetry() {
			return refuse(RefusedUnknownKind, ScopeEnvelope, "kind")
		}
		s := env["sender"].(string)
		if i == 0 {
			sender = s
		} else if s != sender {
			return refuse(RefusedInvalidPath, ScopeEnvelope, "sender")
		}
	}
	return nil
}
