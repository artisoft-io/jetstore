package compute_pipes

import (
	"bytes"
	"cmp"
	"fmt"
	"log"
	"slices"
	"strings"
)

// Merge operator. Merge the input records from multiple input channels into one output channel.
// The merge walks its sources side by side, so every source must arrive ordered
// as the merge compares its key (see mergeKeyEvaluator): with group_by_name or
// group_by_pos on every source, the columns part by part, in the one total order
// sort_by orders them in (cmpKeyValue: nil first, then numbers, then strings
// case kept, then date-times); with a domain_key on any source, the domain key
// value as text, unhashed, as a sort on that domain key orders it. A sort_by on
// the merge's columns, in the same order, is therefore what orders a source
// keyed on columns, and a sort on the domain key one keyed on a domain key.
type MergeTransformationPipe struct {
	cpConfig           *ComputePipesConfig
	mainSource         *InputChannel
	mainKey            *mergeKeyEvaluator
	mergeSources       []*InputChannel
	mergeKeys          []*mergeKeyEvaluator
	outputCh           *OutputChannel
	currentValue       []any
	currentBundle      []any
	mergeCurrentValues []*MergeCurrentValue
	spec               *TransformationSpec
	env                map[string]any
	doneCh             chan struct{}
	mainMergeDoneCh    *chan struct{}
}

// MergeCurrentValue is a merge source's pending row, read past the main key, and
// its key (nil when there is none).
type MergeCurrentValue struct {
	value      []any
	pendingRow []any
}

// Implementing interface PipeTransformationEvaluator
func (ctx *MergeTransformationPipe) Apply(input *[]any) error {
	if input == nil {
		return fmt.Errorf("error: unexpected null input arg in MergeTransformationPipe")
	}
	// Compute the main key
	mainKey, err := ctx.mainKey.keyOf(input)
	if err != nil {
		return fmt.Errorf("while computing main merge key in MergeTransformationPipe: %v", err)
	}
	if ctx.spec.MergeConfig.IsDebug {
		log.Printf("mainKey=%v, currentValue=%v", mainKey, ctx.currentValue)
	}

	switch {

	case ctx.currentValue == nil || cmpMergeKeys(ctx.currentValue, mainKey) != 0:
		// Got value past end of bundle
		ctx.sendBundle()
		// Start new bundle
		ctx.currentValue = mainKey
		ctx.currentBundle = make([]any, 0, len(ctx.currentBundle))
		ctx.currentBundle = append(ctx.currentBundle, *input)
		if ctx.spec.MergeConfig.IsDebug {
			log.Printf("Starting newBundle with mainKey=%v", mainKey)
		}

		// Add from merge sources
	nextMergeSource:
		for i, mergeSource := range ctx.mergeSources {
			currentValue := ctx.mergeCurrentValues[i]
			if ctx.spec.MergeConfig.IsDebug {
				log.Printf("-- Merge Source %d: merge key currentValue=%v", i, currentValue.value)
			}

			// Check if have a pending value from previous iteration
			if currentValue.value != nil {
				c := cmpMergeKeys(currentValue.value, mainKey)
				if c > 0 {
					// Pending value is past the main key, so no matching row in merge source
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, pending mergeKey=%v > mainKey=%v (waiting pending)", mergeSource.Name, currentValue.value, mainKey)
					}
					continue nextMergeSource
				}
				if c == 0 {
					// Matching row found in merge source
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, mergeKey=%v == %v (adding pending)", mergeSource.Name, currentValue.value, mainKey)
					}
					// Consume the pending row
					ctx.currentBundle = append(ctx.currentBundle, currentValue.pendingRow)
				}
				// The pending row is consumed or, before the main key, has no main row
				currentValue.value = nil
				currentValue.pendingRow = nil
			}
			// Advance merge source until we find a matching row or pass the main key
			for {
				mergeInput := ctx.readRecord(mergeSource)
				if mergeInput == nil {
					// End of merge source
					continue nextMergeSource
				}
				mergeKey, err := ctx.mergeKeys[i].keyOf(mergeInput)
				if err != nil {
					return fmt.Errorf("while computing merge key in MergeTransformationPipe: %v", err)
				}
				if ctx.spec.MergeConfig.IsDebug {
					log.Printf("mergeSource=%s, mergeKey=%v", mergeSource.Name, mergeKey)
				}
				switch c := cmpMergeKeys(mergeKey, mainKey); {
				case c < 0:
					// Advance merge source
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, mergeKey=%v < %v (skipping)", mergeSource.Name, mergeKey, mainKey)
					}

				case c == 0:
					// Matching row found in merge source
					ctx.currentBundle = append(ctx.currentBundle, *mergeInput)
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, mergeKey=%v == %v (adding)", mergeSource.Name, mergeKey, mainKey)
					}

				default:
					// Passed main key, store pending row
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, mergeKey=%v > %v (storing pending)", mergeSource.Name, mergeKey, mainKey)
					}
					currentValue.value = mergeKey
					currentValue.pendingRow = *mergeInput
					continue nextMergeSource
				}
			}
		}

	default:
		// Same bundle
		ctx.currentBundle = append(ctx.currentBundle, *input)
	}

	return nil

}
func (ctx *MergeTransformationPipe) Done() error {
	if ctx.spec.MergeConfig.IsDebug {
		log.Println("MergeTransformationPipe DONE")
	}
	// Send the last bundle
	ctx.sendBundle()
	// Close the merge input channel in case they have extra data
	ctx.MainMergeDone()
	return nil
}

func (ctx *MergeTransformationPipe) Finally() {}

func (ctx *MergeTransformationPipe) sendBundle() {
	// Send the bundle out
	if len(ctx.currentBundle) > 0 {
		if ctx.spec.MergeConfig.IsDebug {
			log.Printf("MergeTransformationPipe sendBundle: currentValue=%v, bundle size=%d", ctx.currentValue, len(ctx.currentBundle))
		}
		select {
		case ctx.outputCh.Channel <- ctx.currentBundle:
		case <-ctx.doneCh:
			log.Println("MergeTransformationPipe interrupted")
		}
	}
}

func (ctx *MergeTransformationPipe) MainMergeDone() {
	// Avoid closing a closed channel
	if ctx.mainMergeDoneCh == nil {
		log.Println("MergeTransformationPipe.MainMergeDone: main merge done channel is nil, cannot close")
		return
	}
	log.Println("MergeTransformationPipe.MainMergeDone: all done")
	select {
	case <-*ctx.mainMergeDoneCh:
		log.Println("MergeTransformationPipe.MainMergeDone: main merge done channel already closed")
	default:
		close(*ctx.mainMergeDoneCh)
	}
}

func (ctx *MergeTransformationPipe) readRecord(mergeSource *InputChannel) *[]any {
	mergeInput, ok := <-mergeSource.Channel
	if !ok {
		return nil
	}
	return &mergeInput
}

// Builder function for MergeTransformationPipe
func (ctx *BuilderContext) NewMergeTransformationPipe(
	source *InputChannel,
	outCh *OutputChannel,
	spec *TransformationSpec) (PipeTransformationEvaluator, error) {

	if spec.MergeConfig == nil {
		return nil, fmt.Errorf("error: MergeTransformationPipe requires MainHashExpr")
	}
	if spec.MergeConfig.IsDebug {
		log.Println("**!@@ ** Creating MergeTransformationPipe")
	}
	// The merge operator must be the first transformation operator since it needs multiple input sources
	inputChannel := ctx.cpConfig.PipesConfig[0].InputChannel
	mergeSources := make([]*InputChannel, 0, len(inputChannel.MergeChannels))
	for _, inputChannelConfig := range inputChannel.MergeChannels {
		mergeSource, err := ctx.channelRegistry.GetInputChannel(inputChannelConfig.Name, inputChannelConfig.HasGroupedRows)
		if err != nil {
			return nil, fmt.Errorf("while getting MergeTransformationPipe merge source channel %s: %v",
				inputChannelConfig.Name, err)
		}
		mergeSources = append(mergeSources, mergeSource)
	}
	return ctx.MakeMergeTransformationPipe(source, mergeSources, outCh, spec)
}

func (ctx *BuilderContext) MakeMergeTransformationPipe(
	mainSource *InputChannel,
	mergeSources []*InputChannel,
	outCh *OutputChannel,
	spec *TransformationSpec) (PipeTransformationEvaluator, error) {

	// Every source is keyed the same way, through its own copy of its domain keys
	// spec with hashing override none, so that the keys compared are the key
	// values as text and not their hashes. Until 2026-11-28 the main source was
	// keyed through its own spec unless main_group_by named a domain_key, so with
	// group_by_name or group_by_pos of several columns a main source whose spec
	// hashes compared hashes with the merge sources' text, and with no override
	// and no JETS_DOMAIN_KEY_HASH_ALGO the build failed on the empty algorithm.
	if len(spec.MergeConfig.MainGroupBy.DomainKey) > 0 && mainSource.DomainKeySpec == nil {
		return nil, fmt.Errorf("error: MergeTransformationPipe main source does not have DomainKeySpec")
	}
	mainKeySource := withHashingOverrideNone(mainSource)
	mainHashExpression, err := MakeHashExpressionFromGroupByConfig(mainSource, &spec.MergeConfig.MainGroupBy)
	if err != nil {
		return nil, fmt.Errorf("while creating main HashExpression for MergeTransformationPipe: %v", err)
	}
	if spec.MergeConfig.IsDebug {
		log.Printf("**MergeTransformationPipe: main HashExpression: %s", mainHashExpression.String())
	}

	// Keyed on columns unless a source is keyed on a domain_key (see MergeTransformationPipe).
	byColumns := mergeKeyedOnColumns(&spec.MergeConfig.MainGroupBy, spec.MergeConfig.MergeGroupBy, len(mergeSources))
	mainKey, err := ctx.newMergeKeyEvaluator(mainKeySource, mainHashExpression, byColumns)
	if err != nil {
		return nil, fmt.Errorf("while creating main HashEvaluator for MergeTransformationPipe: %v", err)
	}
	if spec.MergeConfig.IsDebug {
		log.Printf("**MergeTransformationPipe: main key: %s", mainKey.String())
	}

	l := len(mergeSources)
	mergeKeys := make([]*mergeKeyEvaluator, 0, l)
	for i, mergeSource := range mergeSources {
		var mergeKey *mergeKeyEvaluator
		if mergeSource.DomainKeySpec == nil {
			return nil, fmt.Errorf("error: MergeTransformationPipe merge source %d does not have DomainKeySpec", i)
		}
		mergeKeySource := withHashingOverrideNone(mergeSource)
		if len(spec.MergeConfig.MergeGroupBy) < l {
			mergeKey, err = ctx.newMergeKeyEvaluator(mergeKeySource, mainHashExpression, byColumns)
		} else {
			// A null entry is refused rather than read (it made the build panic until
			// 2026-11-29): it names no key, and taking main_group_by for it would make
			// one source of the list keyed otherwise than the list says.
			if spec.MergeConfig.MergeGroupBy[i] == nil {
				return nil, fmt.Errorf(
					"error: MergeTransformationPipe merge_group_by entry %d (merge source %s) is null: give it group_by_name, group_by_pos or domain_key",
					i, mergeSource.Name)
			}
			mergeHashExpression, err2 := MakeHashExpressionFromGroupByConfig(mergeSource, spec.MergeConfig.MergeGroupBy[i])
			if err2 != nil {
				return nil, fmt.Errorf("while creating merge HashExpression for MergeTransformationPipe: %v", err2)
			}
			mergeKey, err = ctx.newMergeKeyEvaluator(mergeKeySource, mergeHashExpression, byColumns)
		}
		if err != nil {
			return nil, fmt.Errorf("while creating merge HashEvaluator for MergeTransformationPipe: %v", err)
		}
		mergeKeys = append(mergeKeys, mergeKey)
		if spec.MergeConfig.IsDebug {
			log.Printf("**MergeTransformationPipe: merge source %d key: %s", i, mergeKey.String())
		}
	}

	mergeCurrentValues := make([]*MergeCurrentValue, len(mergeSources))
	for i := range mergeSources {
		mergeCurrentValues[i] = &MergeCurrentValue{}
	}
	mergePipe := &MergeTransformationPipe{
		cpConfig:           ctx.cpConfig,
		mainSource:         mainSource,
		mainKey:            mainKey,
		mergeSources:       mergeSources,
		mergeKeys:          mergeKeys,
		mergeCurrentValues: mergeCurrentValues,
		outputCh:           outCh,
		spec:               spec,
		env:                ctx.env,
		doneCh:             ctx.done,
		mainMergeDoneCh:    ctx.mainMergeDone,
	}
	return mergePipe, nil
}

// withHashingOverrideNone returns source as the merge computes its keys on it:
// the same channel with its own copy of the domain keys spec, whose hashing
// override is none, so the key is the domain key's text rather than its hash.
// A source with no domain keys spec gets a spec of its own with only that
// override (a key of columns needs no domain keys). The spec itself is not
// changed: every channel of the same channel spec holds it, and an operator
// built on one of them after the merge (a hash computing the domain key, a sort
// or a group_by on it) keeps the spec's own hashing override. Until 2026-11-28
// the merge set the override on the shared spec.
func withHashingOverrideNone(source *InputChannel) *InputChannel {
	keySource := *source
	var dk DomainKeysSpec
	if source.DomainKeySpec != nil {
		dk = *source.DomainKeySpec
	}
	dk.HashingOverride = "none"
	keySource.DomainKeySpec = &dk
	return &keySource
}

// mergeKeyedOnColumns reports whether no source is keyed on a domain_key.
func mergeKeyedOnColumns(main *GroupBySpec, perSource []*GroupBySpec, nbrSources int) bool {
	keyed := len(main.DomainKey) > 0
	for i := 0; len(perSource) >= nbrSources && i < nbrSources; i++ {
		keyed = keyed || (perSource[i] != nil && len(perSource[i].DomainKey) > 0)
	}
	return !keyed
}

// MakeHashExpressionFromGroupByConfig returns the hash expression the merge keys
// source on for config: its group_by_name columns, the columns at its
// group_by_pos positions, or its domain_key. It does not change config.
//
// A position is resolved to the column at that position in the channel's column
// list (columnNameAt). Until 2026-11-28 the names were written into
// config.GroupByName, and a position was resolved by iterating the column map,
// so where two names shared a position the name taken was arbitrary.
func MakeHashExpressionFromGroupByConfig(source *InputChannel, config *GroupBySpec) (*HashExpression, error) {
	var expr string
	var compositeExpr []string

	if config == nil {
		return nil, fmt.Errorf("error: MergeTransformationPipe group by is null: requires GroupByName, GroupByPos, or DomainKey")
	}
	if len(config.GroupByPos) > 0 && len(config.GroupByName) > 0 {
		return nil, fmt.Errorf("error: MergeTransformationPipe cannot have both GroupByPos and GroupByName")
	}
	names := config.GroupByName
	if len(config.GroupByPos) > 0 {
		// Convert positions to names
		names = make([]string, 0, len(config.GroupByPos))
		for _, pos := range config.GroupByPos {
			name, err := columnNameAt(source, pos)
			if err != nil {
				return nil, err
			}
			names = append(names, name)
		}
	}
	switch {
	case len(names) == 1:
		expr = names[0]
	case len(names) > 1:
		compositeExpr = slices.Clone(names)
	default:
		if len(config.DomainKey) == 0 {
			return nil, fmt.Errorf("error: MergeTransformationPipe requires GroupByName, GroupByPos, or DomainKey")
		}
	}
	var hashExpression = &HashExpression{
		Expr:             expr,
		CompositeExpr:    compositeExpr,
		DomainKey:        config.DomainKey,
		NoPartitions:     true,
		ComputeDomainKey: true, // to make sure the hashing is based on the raw value of the domain key column for correct merging, since the sources are ordered by column values
	}
	return hashExpression, nil
}

// columnNameAt returns the name of the column at pos in source: the entry at pos
// of the channel's column list, when the channel has one, provided that name
// resolves to pos (a name listed twice resolves to its last position, so the
// column at an earlier one has no name to key on and is refused). A channel with
// no column list (built in code rather than from a channel spec) resolves pos
// from its column map, taking the first name in sort order when several share
// pos, so the result does not depend on the map's iteration order.
func columnNameAt(source *InputChannel, pos int) (string, error) {
	columns := *source.Columns
	if source.Config != nil && len(source.Config.Columns) > 0 {
		list := source.Config.Columns
		if pos < 0 || pos >= len(list) {
			return "", fmt.Errorf("error: MergeTransformationPipe GroupByPos %d out of range for source with %d columns",
				pos, len(list))
		}
		name := list[pos]
		if p, ok := columns[name]; !ok || p != pos {
			return "", fmt.Errorf(
				"error: MergeTransformationPipe GroupByPos %d: column '%s' of source %s is listed more than once, use group_by_name",
				pos, name, source.Name)
		}
		return name, nil
	}
	var names []string
	for name, p := range columns {
		if p == pos {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("error: MergeTransformationPipe GroupByPos %d out of range for source with %d columns",
			pos, len(columns))
	}
	slices.Sort(names)
	return names[0], nil
}

// mergeKeyEvaluator makes the key the merge compares a record of one source on,
// as its parts, compared by cmpMergeKeys. The key is either:
//   - with group_by_name or group_by_pos on every source (mergeKeyedOnColumns),
//     from parts, one part per column, the column's value, so the columns compare
//     part by part in their own type and case, as sort_by orders them (an entry
//     with a function, e.g. remove_mi(name), is its text, case kept); or
//   - with a domain_key on any source, from hash, the domain key value as text,
//     unhashed, as a sort on that domain key orders it (a source keyed on columns
//     then has its columns joined as a domain key value is, upper-cased when
//     there are several).
//
// Until 2026-11-28 a key of several columns was always their upper-cased joined
// text, while sort_by orders column by column, case kept, so a merge after a
// sort_by on those columns could miss matches at a case or part boundary.
type mergeKeyEvaluator struct {
	hash  *HashEvaluator
	parts []PreprocessingFunction
}

// newMergeKeyEvaluator returns the key of expr on source: by its columns, when
// byColumns, otherwise its value as text through a hash evaluator (source has
// hashing override none, see withHashingOverrideNone).
func (ctx *BuilderContext) newMergeKeyEvaluator(source *InputChannel, expr *HashExpression,
	byColumns bool) (*mergeKeyEvaluator, error) {
	if !byColumns {
		h, err := ctx.NewHashEvaluator(source, expr)
		if err != nil {
			return nil, err
		}
		return &mergeKeyEvaluator{hash: h}, nil
	}
	names := expr.CompositeExpr
	if len(expr.Expr) > 0 {
		names = []string{expr.Expr}
	}
	parts, err := ParsePreprocessingExpressions(names, false, source.Columns)
	if err != nil {
		return nil, fmt.Errorf("while calling ParsePreprocessingExpressions (input channel name %s): %v", source.Name, err)
	}
	return &mergeKeyEvaluator{parts: parts}, nil
}

func (k *mergeKeyEvaluator) String() string {
	if k.hash != nil {
		return k.hash.String()
	}
	var b strings.Builder
	b.WriteString("mergeKey(")
	for i, pf := range k.parts {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(pf.String())
	}
	b.WriteString(")")
	return b.String()
}

// keyOf returns the record's merge key.
func (k *mergeKeyEvaluator) keyOf(input *[]any) ([]any, error) {
	if k.hash != nil {
		v, err := k.hash.ComputeHash(*input)
		if err != nil {
			return nil, err
		}
		txt, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("error: MergeTransformationPipe key is not a string: %v", v)
		}
		return []any{txt}, nil
	}
	key := make([]any, len(k.parts))
	for i, pf := range k.parts {
		if col, ok := pf.(*DefaultPF); ok {
			key[i] = (*input)[col.inputPos]
			continue
		}
		var buf bytes.Buffer
		if err := pf.ApplyPF(&buf, input); err != nil {
			return nil, err
		}
		key[i] = buf.String()
	}
	return key, nil
}

// cmpMergeKeys compares two merge keys part by part, in the order sort_by orders
// records (cmpKeyValue: nil first, then numbers as numbers, then strings case
// kept, then date-times, then any other value by its text), so a merge after a
// sort_by on its columns walks them in the order they were sorted in. Until
// 2026-11-28 a part was compared with CmpRecord where it ordered values (strings,
// int, int64, float64, date-times) and as text otherwise, so int32 or float32
// parts compared as text ("10" before "9") while sort_by left them unordered, and
// a string part equalled a number with the same text ("10" and 10), which
// cmpKeyValue puts apart: a number comes before every string.
func cmpMergeKeys(lhs, rhs []any) int {
	for i := range min(len(lhs), len(rhs)) {
		if c := cmpKeyValue(lhs[i], rhs[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(lhs), len(rhs))
}
