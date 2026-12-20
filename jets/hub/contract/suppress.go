package contract

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
)

// NoACODataEnv turns small-count suppression off when it is "true". Unset, or
// any other value, means suppress.
const NoACODataEnv = "JETS_HUB_NO_ACO_DATA"

// Suppression is the small-count policy encoding applies. The zero value
// suppresses, so a caller that forgets to choose gets the safe one.
type Suppression struct {
	off bool
}

var (
	// SuppressSmallCounts replaces every count, and every integer value of a
	// suppressible field, from 1 to 10 with SuppressedMarker. 0 stays 0.
	SuppressSmallCounts = Suppression{}
	// NoSuppression sends counts as they are. Only a deployment that set
	// JETS_HUB_NO_ACO_DATA=true asks for it.
	NoSuppression = Suppression{off: true}
)

// SuppressionFromEnv is the policy the deployment chose: NoSuppression when
// JETS_HUB_NO_ACO_DATA is "true", SuppressSmallCounts otherwise. It reads the
// environment when called, not when the package loads, so the publisher calls
// it at each cycle.
func SuppressionFromEnv() Suppression {
	if strings.EqualFold(strings.TrimSpace(os.Getenv(NoACODataEnv)), "true") {
		return NoSuppression
	}
	return SuppressSmallCounts
}

// Suppresses reports whether the policy withholds small counts.
func (s Suppression) Suppresses() bool { return !s.off }

// apply rewrites the tree's suppressible fields in place. Suppressing twice
// changes nothing, so a hub that forwards with its own policy can only narrow
// what its spoke sent.
func (s Suppression) apply(scope string, tree any) {
	if s.off {
		return
	}
	walk(scope, tree, func(f Field, obj map[string]any) {
		if !f.Suppressed {
			return
		}
		if small(obj[f.Name]) {
			obj[f.Name] = SuppressedMarker
		}
	})
}

// small reports whether v is an integer from 1 to 10: a JSON number (a
// count) or a string of digits (a value). A decimal such as "1.0000" is a
// share, not a count, and is left alone.
func small(v any) bool {
	var digits string
	switch x := v.(type) {
	case json.Number:
		digits = string(x)
	case string:
		digits = x
	default:
		return false
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return err == nil && n >= 1 && n <= smallCountMax
}
