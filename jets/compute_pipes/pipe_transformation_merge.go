package compute_pipes

import (
	"fmt"
	"log"
	"slices"
)

// Merge operator. Merge the input records from multiple input channels into one output channel.
type MergeTransformationPipe struct {
	cpConfig            *ComputePipesConfig
	mainSource          *InputChannel
	mainHashEvaluator   *HashEvaluator
	mergeSources        []*InputChannel
	mergeHashEvaluators []*HashEvaluator
	outputCh            *OutputChannel
	currentValue        any
	currentBundle       []any
	mergeCurrentValues  []*MergeCurrentValue
	spec                *TransformationSpec
	env                 map[string]any
	doneCh              chan struct{}
	mainMergeDoneCh     *chan struct{}
}

type MergeCurrentValue struct {
	value      any
	valueTxt   string
	pendingRow []any
}

// Implementing interface PipeTransformationEvaluator
func (ctx *MergeTransformationPipe) Apply(input *[]any) error {
	if input == nil {
		return fmt.Errorf("error: unexpected null input arg in MergeTransformationPipe")
	}
	// Compute the main hash key
	mainKey, err := mergeKeyOf(ctx.mainHashEvaluator, input)
	if err != nil {
		return fmt.Errorf("while computing main merge key in MergeTransformationPipe: %v", err)
	}
	if ctx.spec.MergeConfig.IsDebug {
		log.Printf("mainKey=%v (%T), currentValue=%v", mainKey, mainKey, ctx.currentValue)
	}

	switch {

	case ctx.currentValue == nil || ctx.currentValue != mainKey:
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
		mainKeyTxt, ok := mainKey.(string)
		if !ok {
			return fmt.Errorf("error: MergeTransformationPipe mainKey is not a string: %v", mainKey)
		}
	nextMergeSource:
		for i, mergeSource := range ctx.mergeSources {
			currentValue := ctx.mergeCurrentValues[i]
			if ctx.spec.MergeConfig.IsDebug {
				log.Printf("-- Merge Source %d: merge key currentValue=%v", i, currentValue.value)
			}

			// Check if have a pending value from previous iteration
			if currentValue.value != nil {
				if currentValue.valueTxt > mainKeyTxt {
					// Pending value is past the main key, so no matching row in merge source
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, pending mergeKey=%v > mainKey=%v (waiting pending)", mergeSource.Name, currentValue.value, mainKey)
					}
					continue nextMergeSource
				}
				if currentValue.valueTxt == mainKeyTxt {
					// Matching row found in merge source
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, mergeKey=%v == %v (adding pending)", mergeSource.Name, currentValue.value, mainKey)
					}
					// Consume the pending row
					ctx.currentBundle = append(ctx.currentBundle, currentValue.pendingRow)
					currentValue.value = nil
					currentValue.valueTxt = ""
					currentValue.pendingRow = nil
				}
			}
			// Advance merge source until we find a matching row or pass the main key
			for {
				mergeInput := ctx.readRecord(mergeSource)
				if mergeInput == nil {
					// End of merge source
					continue nextMergeSource
				}
				mergeKey, err := mergeKeyOf(ctx.mergeHashEvaluators[i], mergeInput)
				if err != nil {
					return fmt.Errorf("while computing merge key in MergeTransformationPipe: %v", err)
				}
				if ctx.spec.MergeConfig.IsDebug {
					log.Printf("mergeSource=%s, mergeKey=%v", mergeSource.Name, mergeKey)
				}
				mergeKeyTxt, ok := mergeKey.(string)
				if !ok {
					return fmt.Errorf("error: MergeTransformationPipe mergeKey is not a string: %v", mergeKey)
				}
				switch {
				case mergeKeyTxt < mainKeyTxt:
					// Advance merge source
					if ctx.spec.MergeConfig.IsDebug {
						log.Printf("mergeSource=%s, mergeKey=%v < %v (skipping)", mergeSource.Name, mergeKey, mainKey)
					}

				case mergeKeyTxt == mainKeyTxt:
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
					currentValue.valueTxt = mergeKeyTxt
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

func mergeKeyOf(hashEval *HashEvaluator, input *[]any) (any, error) {
	return hashEval.ComputeHash(*input)
}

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

	// NewHashEvaluator may rewrite the expression it is given (a key that is not a
	// column becomes a composite key), so each evaluator gets its own copy.
	mainHashEvaluator, err := ctx.NewHashEvaluator(mainKeySource, copyHashExpression(mainHashExpression))
	if err != nil {
		return nil, fmt.Errorf("while creating main HashEvaluator for MergeTransformationPipe: %v", err)
	}
	if spec.MergeConfig.IsDebug {
		log.Printf("**MergeTransformationPipe: main HashEvaluator: %s", mainHashEvaluator.String())
	}

	l := len(mergeSources)
	mergeHashEvaluators := make([]*HashEvaluator, 0, l)
	for i, mergeSource := range mergeSources {
		var mergeHashEvaluator *HashEvaluator
		if mergeSource.DomainKeySpec == nil {
			return nil, fmt.Errorf("error: MergeTransformationPipe merge source %d does not have DomainKeySpec", i)
		}
		mergeKeySource := withHashingOverrideNone(mergeSource)
		if len(spec.MergeConfig.MergeGroupBy) < l {
			mergeHashEvaluator, err = ctx.NewHashEvaluator(mergeKeySource, copyHashExpression(mainHashExpression))
		} else {
			mergeHashExpression, err2 := MakeHashExpressionFromGroupByConfig(mergeSource, spec.MergeConfig.MergeGroupBy[i])
			if err2 != nil {
				return nil, fmt.Errorf("while creating merge HashExpression for MergeTransformationPipe: %v", err2)
			}
			mergeHashEvaluator, err = ctx.NewHashEvaluator(mergeKeySource, mergeHashExpression)
		}
		if err != nil {
			return nil, fmt.Errorf("while creating merge HashEvaluator for MergeTransformationPipe: %v", err)
		}
		mergeHashEvaluators = append(mergeHashEvaluators, mergeHashEvaluator)
		if spec.MergeConfig.IsDebug {
			log.Printf("**MergeTransformationPipe: merge source %d HashEvaluator: %s", i, mergeHashEvaluator.String())
		}
	}

	mergeCurrentValues := make([]*MergeCurrentValue, len(mergeSources))
	for i := range mergeSources {
		mergeCurrentValues[i] = &MergeCurrentValue{}
	}
	mergePipe := &MergeTransformationPipe{
		cpConfig:            ctx.cpConfig,
		mainSource:          mainSource,
		mainHashEvaluator:   mainHashEvaluator,
		mergeSources:        mergeSources,
		mergeHashEvaluators: mergeHashEvaluators,
		mergeCurrentValues:  mergeCurrentValues,
		outputCh:            outCh,
		spec:                spec,
		env:                 ctx.env,
		doneCh:              ctx.done,
		mainMergeDoneCh:     ctx.mainMergeDone,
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

// copyHashExpression returns a copy of expr that NewHashEvaluator may rewrite
// without changing expr.
func copyHashExpression(expr *HashExpression) *HashExpression {
	c := *expr
	c.CompositeExpr = slices.Clone(expr.CompositeExpr)
	c.AlternateCompositeExpr = slices.Clone(expr.AlternateCompositeExpr)
	return &c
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
