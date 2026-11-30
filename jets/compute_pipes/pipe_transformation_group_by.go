package compute_pipes

import (
	"fmt"
	"log"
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
//     part by part (groupValuesEqual), case kept, in the order sort_by sorts
//     them in (cmpKeyValue), a column past the end of a record reading as nil.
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
	// A column past the end of the record reads as nil, as sort_by reads it
	// (sortKeyAt), so the record groups with the records whose value is nil.
	// Until 2026-11-29 such a record stopped the step (index out of range).
	parts := make([]any, len(ctx.groupByPos))
	for i, pos := range ctx.groupByPos {
		parts[i] = sortKeyAt(input, pos)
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

// groupPartEqual reports whether two values of a group key are equal in the one
// order sort_by sorts records in and the merge on columns compares them in
// (cmpKeyValue), so that records a sort_by put together group together: nil
// equals nil only, numbers are equal when they are the same number whatever
// their Go type (int32 1 and int64 1), a []byte equals the string of the same
// bytes, a time.Time compares by its instant, and any other value equals a value
// of the same type with the same text. It cannot panic.
//
// Until 2026-11-29 two values were equal only when they had the same Go type
// (reflect.DeepEqual), so int32 1 and int64 1 were two groups, as were a []byte
// and the string of the same bytes, while sort_by put them together as equal.
func groupPartEqual(lhs, rhs any) bool {
	return cmpKeyValue(lhs, rhs) == 0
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
