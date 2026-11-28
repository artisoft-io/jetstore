package compute_pipes

import (
	"bytes"
	"fmt"
	"log"
	"reflect"
	"time"
)

// Group By operator. Group the input records into bundles, where each
// record of the bundle is a rule session.
//
// Consecutive records with the same group value are one bundle. The group value
// is either:
//   - for a domain_key, the record's domain key value (domainKey, see
//     domainKeyValue), made as the hash operator makes the domain key
//     (compute_domain_key), so records group together exactly when they have the
//     same domain key; or
//   - for group_by_name or group_by_pos, the values of those columns, compared
//     part by part (groupValuesEqual), in their own type and case.
//
// A nil value is a value: records whose value is nil are a bundle of their own.
type GroupByTransformationPipe struct {
	cpConfig      *ComputePipesConfig
	source        *InputChannel
	outputCh      *OutputChannel
	currentValue  []any
	hasCurrent    bool
	currentBundle []any
	groupByCount  int
	groupByPos    []int
	domainKey     *domainKeyValue
	spec          *TransformationSpec
	env           map[string]any
	doneCh        chan struct{}
}

// groupValueOf returns the record's group value as its parts: the domain key
// value, one part, or the values of the group_by columns, one part each.
func (ctx *GroupByTransformationPipe) groupValueOf(input *[]any) ([]any, error) {
	if ctx.domainKey != nil {
		v, err := ctx.domainKey.value(input)
		if err != nil {
			return nil, err
		}
		return []any{v}, nil
	}
	parts := make([]any, len(ctx.groupByPos))
	for i, pos := range ctx.groupByPos {
		parts[i] = (*input)[pos]
	}
	return parts, nil
}

// groupValuesEqual reports whether two group values are the same, part by part.
func groupValuesEqual(lhs, rhs []any) bool {
	if len(lhs) != len(rhs) {
		return false
	}
	for i := range lhs {
		if !groupPartEqual(lhs[i], rhs[i]) {
			return false
		}
	}
	return true
}

// groupPartEqual compares two values of a group key without panicking: nil equals
// nil only, a []byte compares by its bytes, a time.Time by its instant, and any
// other value equals a value of the same type and value (reflect.DeepEqual, so a
// value of a type == cannot compare is compared rather than panicking).
func groupPartEqual(lhs, rhs any) bool {
	switch lv := lhs.(type) {
	case nil:
		return rhs == nil
	case string:
		rv, ok := rhs.(string)
		return ok && lv == rv
	case []byte:
		rv, ok := rhs.([]byte)
		return ok && bytes.Equal(lv, rv)
	case time.Time:
		rv, ok := rhs.(time.Time)
		return ok && lv.Equal(rv)
	}
	return reflect.DeepEqual(lhs, rhs)
}

// Implementing interface PipeTransformationEvaluator
func (ctx *GroupByTransformationPipe) Apply(input *[]any) error {
	if input == nil {
		return fmt.Errorf("error: unexpected null input arg in GroupByTransformationPipe")
	}
	if ctx.groupByCount > 0 {
		// Group row by count
		if len(ctx.currentBundle) < ctx.groupByCount {
			ctx.currentBundle = append(ctx.currentBundle, *input)
			return nil
		}
		// Got value past end of bundle
		ctx.sendBundle()
		// Prepare the next bundle
		ctx.currentBundle = make([]any, 0, ctx.groupByCount)
		ctx.currentBundle = append(ctx.currentBundle, *input)
		return nil
	}
	// Group by value
	groupByValue, err := ctx.groupValueOf(input)
	if err != nil {
		return fmt.Errorf("while computing the group value in GroupByTransformationPipe: %v", err)
	}
	if ctx.spec.GroupByConfig.IsDebug {
		log.Printf("GroupByTransformationPipe input: groupByValue=%v, currentValue=%v", groupByValue, ctx.currentValue)
	}
	switch {
	case !ctx.hasCurrent:
		// First value of bundle
		ctx.currentValue = groupByValue
		ctx.hasCurrent = true
		ctx.currentBundle = append(ctx.currentBundle, *input)

	case !groupValuesEqual(ctx.currentValue, groupByValue):
		// Got value past end of bundle
		if ctx.spec.GroupByConfig.IsDebug {
			log.Printf("GroupByTransformationPipe output: sending bundle of size %d with currentValue=%v", len(ctx.currentBundle), ctx.currentValue)
		}
		ctx.sendBundle()
		ctx.currentValue = groupByValue
		// Prepare the next bundle
		ctx.currentBundle = make([]any, 0, len(ctx.currentBundle))
		ctx.currentBundle = append(ctx.currentBundle, *input)

	default:
		// Adding to the bundle
		ctx.currentBundle = append(ctx.currentBundle, *input)
	}
	return nil
}

func (ctx *GroupByTransformationPipe) Done() error {
	// Send the last bundle
	ctx.sendBundle()
	return nil
}

func (ctx *GroupByTransformationPipe) Finally() {}

func (ctx *GroupByTransformationPipe) sendBundle() {
	// Send the bundle out
	if len(ctx.currentBundle) > 0 {
		select {
		case ctx.outputCh.Channel <- ctx.currentBundle:
		case <-ctx.doneCh:
			log.Println("GroupByTransform interrupted")
		}
	}
}

// Builder function for GroupByTransformationPipe
func (ctx *BuilderContext) NewGroupByTransformationPipe(source *InputChannel, outputCh *OutputChannel, spec *TransformationSpec) (*GroupByTransformationPipe, error) {
	if spec == nil || spec.GroupByConfig == nil {
		return nil, fmt.Errorf("error: GroupBy Pipe Transformation spec is missing regex, lookup, and/or keywords definition")
	}
	// Validate the config: must have NewRecord set to true
	spec.NewRecord = true
	config := spec.GroupByConfig
	groupByCount := config.GroupByCount
	var groupByPos []int
	var domainKey *domainKeyValue

	// Check if group by domain_key
	if len(config.DomainKey) > 0 {
		dk := source.DomainKeySpec
		if dk == nil {
			return nil, fmt.Errorf("error: group_by operator is configured with domain key but no domain key spec available")
		}
		info, ok := dk.DomainKeys[config.DomainKey]
		if !ok {
			return nil, fmt.Errorf("error: group_by operator is configured with domain key, but no domain key defined for %s", config.DomainKey)
		}
		if config.IsDebug {
			log.Printf("GroupByTransformationPipe using domain key '%s' with key expr: %v", config.DomainKey, info.KeyExpr)
		}
		if groupByCount == 0 {
			// Group on the domain key value, made as the hash operator makes the
			// domain key, whether its key_expr names columns or wraps them in
			// functions, so records that have the same domain key (and so
			// partition together) group together. (A non-zero group_by_count wins
			// over the domain key, as it wins over the rest.)
			var err error
			domainKey, err = newDomainKeyValue(source, info.KeyExpr)
			if err != nil {
				return nil, fmt.Errorf("error: group_by operator domain key '%s' (key_expr %v) on input %s: %v",
					config.DomainKey, info.KeyExpr, source.Name, err)
			}
		}
	}

	if groupByCount == 0 && domainKey == nil {
		groupByPos = config.GroupByPos
		l := len(config.GroupByName)
		if l > 0 {
			groupByPos = make([]int, 0, l)
			for _, name := range config.GroupByName {
				pos, ok := (*source.Columns)[name]
				if !ok {
					// An unchecked lookup here used to map an unknown name to
					// position 0, silently grouping by the wrong column.
					return nil, fmt.Errorf("error: group_by key '%s' is not an input column to %s", name, source.Name)
				}
				groupByPos = append(groupByPos, pos)
			}
		}
	}
	if groupByCount == 0 && domainKey == nil && len(groupByPos) == 0 {
		return nil, fmt.Errorf("error: group_by operator must specify one of: domain_key, group_by_name, group_by_pos, group_by_count")
	}
	if config.IsDebug {
		log.Printf("GroupByTransformationPipe config: group_by_count=%d, group_by_pos=%v (name=%v)", groupByCount, groupByPos, config.GroupByName)
	}

	return &GroupByTransformationPipe{
		cpConfig:      ctx.cpConfig,
		source:        source,
		outputCh:      outputCh,
		groupByCount:  groupByCount,
		groupByPos:    groupByPos,
		domainKey:     domainKey,
		currentBundle: make([]any, 0),
		spec:          spec,
		env:           ctx.env,
		doneCh:        ctx.done,
	}, nil
}
