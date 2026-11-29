package compute_pipes

import (
	"fmt"
	"log"
	"slices"
	"strings"
)

// sort operator.Sort the input records according to a composite key
//
// The key is either the columns of sort_by, compared column by column in one
// total order (sortBy, see cmpKeyValue), or, for a domain_key, the record's
// domain key value (domainKey, see domainKeyValue), computed once per record and
// compared as a string, whatever the domain key's key_expr. The domain key value
// is what the hash operator makes the domain key from (compute_domain_key), what
// group_by groups a domain key on and what merge compares a domain key as, so a
// sort on a domain key puts the records of one domain key together in the order
// merge walks them in.
type SortTransformationPipe struct {
	cpConfig     *ComputePipesConfig
	source       *InputChannel
	outputCh     *OutputChannel
	sortBy       []int
	domainKey    *domainKeyValue
	inputRecords []*[]any
	keyedRecords []keyedRecord
	spec         *TransformationSpec
	env          map[string]any
	doneCh       chan struct{}
}

// keyedRecord is a record with its domain key value, when the sort is on one.
type keyedRecord struct {
	key    string
	record *[]any
}

// Implementing interface PipeTransformationEvaluator
func (ctx *SortTransformationPipe) Apply(input *[]any) error {
	if input == nil {
		return fmt.Errorf("error: unexpected null input arg in SortTransformationPipe")
	}
	if ctx.domainKey != nil {
		key, err := ctx.domainKey.value(input)
		if err != nil {
			return fmt.Errorf("while computing the domain key value in SortTransformationPipe: %v", err)
		}
		ctx.keyedRecords = append(ctx.keyedRecords, keyedRecord{key: key, record: input})
		return nil
	}
	ctx.inputRecords = append(ctx.inputRecords, input)
	return nil
}

func (ctx *SortTransformationPipe) Done() error {
	if ctx.domainKey != nil {
		return ctx.doneByDomainKeyValue()
	}
	// Sort the input records and send them, column by column in cmpKeyValue's
	// order, the order a merge on the same columns compares them in. It is a
	// total order on every value a record can hold, a column past the end of a
	// record reading as nil, so records with equal keys come out together, in
	// the order they arrived in (the sort is stable, as the sort on a domain key
	// is). Until 2026-11-29 the sort was not stable, so records with equal keys
	// came out in an order that depended on the sort's own working.
	//
	// Until 2026-11-28 the columns were compared with CmpRecord (a comparison
	// removed on 2026-11-29), which then called
	// nil equal to any value and values of the types it did not handle ([]byte,
	// bool, int32, float32, ...) equal to each other, and a record shorter than
	// a sort column equal to any record: not an order, so the records came out
	// in an order a merge or a group_by after the sort could not rely on.
	// Strings, int and int64 (together or apart), float64 and date-time values
	// sort exactly as they did.
	slices.SortStableFunc(ctx.inputRecords, func(lhs, rhs *[]any) int {
		for _, pos := range ctx.sortBy {
			c := cmpKeyValue(sortKeyAt(lhs, pos), sortKeyAt(rhs, pos))
			switch c {
			case 0:
				continue
			default:
				return c
			}
		}
		return 0
	})

	if ctx.spec.SortConfig != nil && ctx.spec.SortConfig.IsDebug {
		log.Printf("SortTransformationPipe: sorted %d records", len(ctx.inputRecords))
		for i, rec := range ctx.inputRecords {
			// Print the record sort keys only
			var keyValues []any
			for _, pos := range ctx.sortBy {
				if pos < len(*rec) {
					keyValues = append(keyValues, (*rec)[pos])
				} else {
					keyValues = append(keyValues, nil)
				}
			}
			log.Printf("  Record %d: sort keys=%v @ %v", i, keyValues, ctx.sortBy)
		}
	}

	// Send out the records
	for _, inputRecord := range ctx.inputRecords {
		select {
		case ctx.outputCh.Channel <- *inputRecord:
		case <-ctx.doneCh:
			log.Println("SortTransform interrupted")
		}
	}
	return nil
}

// doneByDomainKeyValue sorts on the domain key value and sends the records.
// The order is the string order of that value, the order in which the merge
// operator compares a domain key (it reads the same value, unhashed), and records
// with the same value keep their arrival order.
func (ctx *SortTransformationPipe) doneByDomainKeyValue() error {
	slices.SortStableFunc(ctx.keyedRecords, func(lhs, rhs keyedRecord) int {
		return strings.Compare(lhs.key, rhs.key)
	})
	if ctx.spec.SortConfig != nil && ctx.spec.SortConfig.IsDebug {
		log.Printf("SortTransformationPipe: sorted %d records on domain key '%s'",
			len(ctx.keyedRecords), ctx.spec.SortConfig.DomainKey)
		for i, kr := range ctx.keyedRecords {
			log.Printf("  Record %d: domain key value=%q", i, kr.key)
		}
	}
	for _, kr := range ctx.keyedRecords {
		select {
		case ctx.outputCh.Channel <- *kr.record:
		case <-ctx.doneCh:
			log.Println("SortTransform interrupted")
		}
	}
	return nil
}

func (ctx *SortTransformationPipe) Finally() {}

func (ctx *BuilderContext) NewSortTransformationPipe(source *InputChannel, outputCh *OutputChannel, spec *TransformationSpec) (*SortTransformationPipe, error) {
	if spec == nil || spec.SortConfig == nil {
		return nil, fmt.Errorf("error: Sort Pipe Transformation spec is missing sort_config settings")
	}
	config := spec.SortConfig

	// Check if sort on a domain_key
	if len(config.DomainKey) > 0 {
		dk := source.DomainKeySpec
		if dk == nil {
			return nil, fmt.Errorf("error: sort operator is configured with domain key but no domain key spec available")
		}
		info, ok := dk.DomainKeys[config.DomainKey]
		if !ok {
			return nil, fmt.Errorf("error: sort operator is configured with domain key, but no domain key defined for %s", config.DomainKey)
		}
		// Sort on the domain key value, made as the hash operator makes it, whether
		// the key_expr names columns or wraps them in functions. Until 2026-11-28
		// a key_expr of columns only was sorted column by column, case kept, which
		// for a key that is upper-cased (hashed, or of several parts) did not put
		// the records of one domain key together, and for several parts or a
		// value that is not a string did not sort in merge's text order.
		dkv, err := newDomainKeyValue(source, info.KeyExpr)
		if err != nil {
			return nil, fmt.Errorf("error: sort operator domain key '%s' (key_expr %v) on input %s: %v",
				config.DomainKey, info.KeyExpr, source.Name, err)
		}
		if config.IsDebug {
			log.Printf("SortTransformationPipe: sort by domain key '%s' value of %v", config.DomainKey, info.KeyExpr)
		}
		return &SortTransformationPipe{
			cpConfig:     ctx.cpConfig,
			keyedRecords: make([]keyedRecord, 0, 2048),
			source:       source,
			outputCh:     outputCh,
			domainKey:    dkv,
			spec:         spec,
			env:          ctx.env,
			doneCh:       ctx.done,
		}, nil
	}

	sortBy := make([]int, 0, len(config.SortByColumn))
	for _, c := range config.SortByColumn {
		pos, ok := (*source.Columns)[c]
		if !ok {
			return nil, fmt.Errorf("error: sort key '%s' is not an input column to %s", c, source.Name)
		}
		sortBy = append(sortBy, pos)
	}
	if len(sortBy) == 0 {
		// Guarded at config level too (ValidatePipeSpecConfig); sorting by nothing
		// is never intended.
		return nil, fmt.Errorf(
			"error: sort operator has no sort key: set sort_config.domain_key or sort_config.sort_by")
	}
	if config.IsDebug {
		log.Printf("SortTransformationPipe: sort by columns %v at positions %v", config.SortByColumn, sortBy)
	}

	return &SortTransformationPipe{
		cpConfig:     ctx.cpConfig,
		inputRecords: make([]*[]any, 0, 2048),
		source:       source,
		outputCh:     outputCh,
		sortBy:       sortBy,
		spec:         spec,
		env:          ctx.env,
		doneCh:       ctx.done,
	}, nil
}
