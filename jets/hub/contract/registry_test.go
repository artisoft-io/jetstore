package contract

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// leafTypes are the Go types a registered field may have without being walked
// into, each with the field types it may carry. A struct, map or interface
// type that is not here and is not a scope's type fails the walk, so a new
// nested struct cannot carry fields past the registry.
var leafTypes = map[reflect.Type][]FieldType{
	reflect.TypeOf(""):                    {FieldName, FieldToken, FieldEnum, FieldOpenEnum, FieldCommit, FieldStackID, FieldSender, FieldID, FieldRef},
	reflect.TypeOf(Kind("")):              {FieldEnum},
	reflect.TypeOf(int(0)):                {FieldInteger},
	reflect.TypeOf(int64(0)):              {FieldInteger},
	reflect.TypeOf(float64(0)):            {FieldNumber},
	reflect.TypeOf(time.Time{}):           {FieldTimestamp},
	reflect.TypeOf(Count{}):               {FieldCount},
	reflect.TypeOf(Value("")):             {FieldValue},
	reflect.TypeOf(Parameters{}):          {FieldParameters},
	reflect.TypeOf(ReleasedRows{}):        {FieldRows},
	reflect.TypeOf([]string{}):            {FieldStackIDs},
	reflect.TypeOf((*Record)(nil)).Elem(): {FieldRecord},
}

// TestEveryStructFieldIsRegistered is the rule that nothing crosses that the
// contract does not name. It walks every struct reachable from the record
// types and fails on a JSON field with no registry row, a registry row no
// struct carries, a struct the registry gives no scope, and a field whose Go
// type cannot hold its registered type. Adding a field to a struct, or a
// struct to a field, fails here until the registry names it and reviews it.
func TestEveryStructFieldIsRegistered(t *testing.T) {
	scopeOf := map[reflect.Type]string{}
	for scope, typ := range scopeTypes {
		if typ.Kind() != reflect.Struct {
			t.Fatalf("scope %s maps to %v, not a struct", scope, typ)
		}
		scopeOf[typ] = scope
	}
	for _, scope := range Scopes() {
		if _, ok := scopeTypes[scope]; !ok {
			t.Errorf("the registry has scope %s and no Go type carries it", scope)
		}
	}
	reached := map[string]bool{}
	var visit func(scope string)
	visit = func(scope string) {
		if reached[scope] {
			return
		}
		reached[scope] = true
		typ := scopeTypes[scope]
		seen := map[string]bool{}
		for i := 0; i < typ.NumField(); i++ {
			sf := typ.Field(i)
			if sf.Anonymous {
				t.Errorf("%s.%s is embedded: an embedded struct's fields would cross unnamed", typ.Name(), sf.Name)
				continue
			}
			if !sf.IsExported() {
				continue // encoding/json does not marshal it
			}
			name := jsonName(sf)
			if name == "" {
				t.Errorf("%s.%s has no json name: name it, and register it", typ.Name(), sf.Name)
				continue
			}
			if tag := sf.Tag.Get("json"); strings.Contains(tag, "omitempty") {
				t.Errorf("%s.%s is omitempty: every field is written, null when empty", typ.Name(), sf.Name)
			}
			seen[name] = true
			f, ok := lookup(scope, name)
			if !ok {
				t.Errorf("%s.%s (json %q) is not in the registry's scope %s: register it with its PHI review, or remove it",
					typ.Name(), sf.Name, name, scope)
				continue
			}
			ft := sf.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if allowed, ok := leafTypes[ft]; ok {
				if !contains(allowed, f.Type) {
					t.Errorf("%s.%s is %v, which cannot carry the registered type %s", typ.Name(), sf.Name, sf.Type, f.Type)
				}
				continue
			}
			if ft.Kind() == reflect.Slice {
				ft = ft.Elem()
				for ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
			}
			child, ok := scopeOf[ft]
			if !ok {
				t.Errorf("%s.%s is %v, a type the registry gives no scope: a struct, map or interface here would carry fields nothing reviewed",
					typ.Name(), sf.Name, sf.Type)
				continue
			}
			if f.Type != FieldList || f.Of != child {
				t.Errorf("%s.%s holds scope %s, and the registry says %s of %q", typ.Name(), sf.Name, child, f.Type, f.Of)
			}
			visit(child)
		}
		for _, f := range FieldsOf(scope) {
			if !seen[f.Name] {
				t.Errorf("the registry names %s.%s and %s carries no such field", scope, f.Name, typ.Name())
			}
		}
	}
	visit(ScopeBatch)
	// An envelope's record is an interface: its scopes are the kinds.
	for _, k := range Kinds() {
		rec := kindSpecs[k].newRecord()
		if rec.Kind() != k {
			t.Errorf("kind %s makes a record of kind %s", k, rec.Kind())
		}
		if got := scopeTypes[string(k)]; got != reflect.TypeOf(rec).Elem() {
			t.Errorf("kind %s decodes into %T and its scope's type is %v", k, rec, got)
		}
		visit(string(k))
	}
	for scope := range scopeTypes {
		if !reached[scope] {
			t.Errorf("scope %s is not reachable from a batch or a kind", scope)
		}
	}
}

func contains[T comparable](s []T, v T) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// The registry's own rules: one row per name and scope, a review for every
// field, and the marks used only where they mean something.
func TestTheRegistryIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	var releaser []string
	for _, f := range Fields() {
		key := f.Scope + "." + f.Name
		if seen[key] {
			t.Errorf("%s is registered twice", key)
		}
		seen[key] = true
		if strings.TrimSpace(f.Meaning) == "" || strings.TrimSpace(f.Review) == "" {
			t.Errorf("%s has no meaning or no PHI review", key)
		}
		for _, text := range []string{f.Meaning, f.Review} {
			if strings.ContainsAny(text, "|\n") {
				t.Errorf("%s: its text holds a '|' or a newline, which breaks the reference page's table", key)
			}
		}
		if (f.Type == FieldEnum || f.Type == FieldOpenEnum) != (len(f.Vocabulary) > 0) {
			t.Errorf("%s: a vocabulary belongs to an enum or an open enum, and each needs one", key)
		}
		if (f.Type == FieldList) != (f.Of != "") {
			t.Errorf("%s: Of belongs to a list, and a list needs one", key)
		}
		if f.Type == FieldList {
			if _, ok := scopeTypes[f.Of]; !ok {
				t.Errorf("%s is a list of %q, which is not a scope", key, f.Of)
			}
		}
		if f.Suppressed && f.Type != FieldCount && f.Type != FieldValue {
			t.Errorf("%s is suppressed and is a %s: only a count or a value is", key, f.Type)
		}
		if f.Type == FieldCount && !f.Suppressed {
			t.Errorf("%s is a count and is not suppressed", key)
		}
		if f.ReleaserDecision {
			releaser = append(releaser, key)
		}
		if (f.Type == FieldRows) != f.ReleaserDecision {
			t.Errorf("%s: rows, and only rows, are the releaser's decision", key)
		}
	}
	if strings.Join(releaser, ",") != ScopeResultStep+".rows" {
		t.Errorf("the releaser's decision is %v; the contract has exactly one such field, a result step's rows", releaser)
	}
	for _, k := range Kinds() {
		for _, id := range k.Identity() {
			if _, ok := lookup(string(k), id); !ok {
				t.Errorf("kind %s's identity names %s, which is not one of its fields", k, id)
			}
		}
	}
}

// Free text never crosses. The names below are the source columns the spec
// forbids, and the names a field holding prose would naturally take; none may
// be a field, in any scope. It is a tripwire beside the review, not instead
// of it.
func TestNoFieldIsNamedForFreeText(t *testing.T) {
	forbidden := []string{"failure_details", "error", "error_message", "message", "main_input_file_key",
		"file_key", "user_email", "email", "started_by", "released_by", "acting_user", "requested_by",
		"input_span_days", "input_core_span_days", "state_reason", "reason", "statement", "evidence",
		"supporting_evidence", "contradicting_evidence", "cause", "expected_basis", "anomaly_expected_basis",
		"subject_ref", "anomaly_subject_ref", "session_id", "input_session_id", "description", "detail",
		"details", "comment", "sql", "bound", "outputs", "history", "decision", "skipped_steps"}
	for _, f := range Fields() {
		if contains(forbidden, f.Name) {
			t.Errorf("%s.%s is a name for free text or a forbidden column", f.Scope, f.Name)
		}
	}
}

// The registry's copy cannot widen the contract.
func TestFieldsReturnsACopy(t *testing.T) {
	fs := Fields()
	fs[0].Name = "widened"
	fs = append(fs, Field{Scope: string(KindPipelineRun), Name: "failure_details", Type: FieldName})
	if _, ok := lookup(string(KindPipelineRun), "failure_details"); ok {
		t.Fatal("appending to Fields() registered a field")
	}
	if Fields()[0].Name == "widened" {
		t.Fatal("editing Fields() changed the registry")
	}
}
