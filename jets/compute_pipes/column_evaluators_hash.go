package compute_pipes

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"log"
	"math/rand"
	"os"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/google/uuid"
)

// TransformationColumnSpec Type hash
// This construct is split in two parts:
//   - HashEvaluator: performing the hash based on input records (this is re-used in partition_writer)
//   - hashColumnEval: performing the TransformationColumn operation, delegating to HashEvaluator
type hashColumnEval struct {
	hashEvaluator *HashEvaluator
	outputPos     int
}

func (ctx *hashColumnEval) Update(currentValue *[]any, input *[]any) error {
	var hashedValue any
	var err error
	if currentValue == nil || input == nil {
		return fmt.Errorf("error hashColumnEval.update cannot have nil currentValue or input")
	}

	if ctx.outputPos < len(*currentValue) {
		hashedValue, err = ctx.hashEvaluator.ComputeHash(*input)
		if err == nil {
			(*currentValue)[ctx.outputPos] = hashedValue
		}
	} else {
		err = fmt.Errorf("error: EvalHash called with invalid write key position of %d for len of %d", ctx.outputPos, len(*currentValue))
	}
	return err
}
func (ctx *hashColumnEval) Done(currentValue *[]any) error {
	return nil
}

// setRowIssueSink: a record too short to have a key column is reported to sink
// (see column_evaluators_row_issues.go).
func (ctx *hashColumnEval) setRowIssueSink(sink rowIssueSink) {
	if ctx.hashEvaluator != nil {
		ctx.hashEvaluator.rowIssues = sink
	}
}

// The Hash operator example (dw_rawfilename is string):
//
//		Case hash function:
//	 =========================================
//			{
//				"name": "jets_partition",
//				"type": "hash",
//				"hash_expr": {
//					"expr": "dw_rawfilename",
//					"composite_expr": ["partion", "dw_rawfilename"],
//					"nbr_jets_partitions": 3,
//					"alternate_composite_expr": ["name", "gender", "format_date(dob)"],
//				}
//
// jets_partition will be of type uint64
//
//		Case compute domain key:
//	 =========================================
//			{
//				"name": "Claim:domain_key",
//				"type": "hash",
//				"hash_expr": {
//					"domain_key": "Claim",
//					"compute_domain_key": true
//				}
//
// Claim:domain_key will be of type string
func (ctx *BuilderContext) BuildHashTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.HashExpr == nil {
		return nil, fmt.Errorf("error: Type 'hash' must have field 'hash_expr' != nil")
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	hashEvaluator, err := ctx.NewHashEvaluator(source, spec.HashExpr)

	return &hashColumnEval{
		hashEvaluator: hashEvaluator,
		outputPos:     outputPos,
	}, err
}

// Hashing Algo supported
type HashingAlgoEnum int

const (
	HashingAlgo_None HashingAlgoEnum = iota
	HashingAlgo_SHA1
	HashingAlgo_MD5
)

func (e HashingAlgoEnum) String() string {
	return [...]string{"none", "sha1", "md5"}[e]
}

// HashEvaluator is a type to compute a hash key based on an input record.
// The hashing algo can be sha1, md5 or none. This is used to compute domain key ONLY.
// For regular hash-based partitioning, the hashing algo is always FNV-1a 64bit, and the hash key is always uint64.
type HashEvaluator struct {
	inputPos          int
	compositeInputKey []PreprocessingFunction
	partitions        uint64
	altInputKey       []PreprocessingFunction
	computeDomainKey  bool
	hashingAlgo       HashingAlgoEnum
	delimit           string
	// The columns the keys read, to name a column a record is too short to have:
	// the expr column, and the columns of compositeInputKey and altInputKey.
	exprColumn       keyColumn
	compositeColumns []keyColumn
	altColumns       []keyColumn
	// rowIssues receives a record too short to have a key column; nil reports
	// nothing (see column_evaluators_row_issues.go).
	rowIssues rowIssueSink
	// debugCount int
}

func (ctx *HashEvaluator) String() string {
	var b strings.Builder
	b.WriteString("HashEvaluator(")
	if ctx.inputPos > -1 {
		fmt.Fprintf(&b, "inputPos=%d, ", ctx.inputPos)
	}
	if len(ctx.compositeInputKey) > 0 {
		b.WriteString("compositeInputKey=[")
		for i, pf := range ctx.compositeInputKey {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(pf.String())
		}
		b.WriteString("], ")
	}
	if ctx.computeDomainKey {
		b.WriteString("computeDomainKey=true, ")
		fmt.Fprintf(&b, "hashingAlgo=%s, ", ctx.hashingAlgo.String())
	}
	if ctx.partitions > 0 {
		fmt.Fprintf(&b, "partitions=%d, ", ctx.partitions)
	}
	if len(ctx.altInputKey) > 0 {
		b.WriteString("altInputKey=[")
		for i, pf := range ctx.altInputKey {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(pf.String())
		}
		b.WriteString("], ")
	}
	fmt.Fprintf(&b, "delimit='%s')", ctx.delimit)
	return b.String()
}

var HashingSeed uuid.UUID
var HashingAlgo string = strings.ToLower(os.Getenv("JETS_DOMAIN_KEY_HASH_ALGO"))
var DomainKeyDelimit string = os.Getenv("JETS_DOMAIN_KEY_SEPARATOR")

func init() {
	var err error
	seed := os.Getenv("JETS_DOMAIN_KEY_HASH_SEED")
	if len(seed) > 0 {
		HashingSeed, err = uuid.Parse(seed)
		if err != nil {
			log.Panicf("while initializing HashingSeed (uuid) from JETS_DOMAIN_KEY_HASH_SEED: %v", err)
		}
	}
}

// Build the HashEvaluator, see BuildHashTCEvaluator
func (ctx *BuilderContext) NewHashEvaluator(source *InputChannel,
	spec *HashExpression) (*HashEvaluator, error) {

	var err error
	if spec == nil {
		return nil, fmt.Errorf("error: HashEvaluator must have HashExpr != nil")
	}
	spec = new(*spec) // its own copy: the expression it is given is left as it is
	exprLen := len(spec.Expr)
	compositeLen := len(spec.CompositeExpr)
	domainKeyLen := len(spec.DomainKey)

	// perform some validation
	switch {
	case exprLen > 0 && (compositeLen > 0 || domainKeyLen > 0):
		return nil, fmt.Errorf("error: HashExpression cannot have both Expr and CompositeExpr/DomainKey")
	case compositeLen > 0 && domainKeyLen > 0:
		return nil, fmt.Errorf("error: HashExpression cannot have both CompositeExpr and DomainKey")
	case exprLen == 0 && compositeLen == 0 && domainKeyLen == 0:
		return nil, fmt.Errorf("error: HashExpression must have one of Expr, CompositeExpr or DomainKey")
	}

	inputPos := -1
	var compositeInputKey []PreprocessingFunction
	var ok bool
	var domainKeyInfo *DomainKeyInfo
	hashingAlgo := HashingAlgo
	hashingEnum := HashingAlgo_None

	if exprLen > 0 {
		inputPos, ok = (*source.Columns)[spec.Expr]
		if !ok {
			// assuming it's using a pre-processing function (will fail later if not)
			inputPos = -1
			spec.CompositeExpr = []string{spec.Expr}
			compositeLen = 1
			exprLen = 0
		}
	}
	// IMPORTANT NOTE : source.DomainKeySpec can be nil if domainKeyLen == 0
	if spec.ComputeDomainKey {
		// When computing domain key, we don't want to have the partitioning logic applied on the hash key
		spec.NoPartitions = true
	}
	if compositeLen > 0 || domainKeyLen > 0 {
		var keys []string
		if domainKeyLen > 0 {
			dk := source.DomainKeySpec
			if dk == nil {
				return nil, fmt.Errorf(
					"error: hash operator is configured with domain key but no domain key spec available on source '%s'", source.Name)
			}
			domainKeyInfo, ok = dk.DomainKeys[spec.DomainKey]
			if ok {
				keys = domainKeyInfo.KeyExpr
			}
		} else {
			keys = spec.CompositeExpr
		}
		if len(keys) == 0 {
			return nil, fmt.Errorf("error: hash operator configured as domain key or composite key has no columns")
		}
		toUpper := true
		if spec.ComputeDomainKey {
			// With hashing override none (a domain_table, or the sources of a merge),
			// a one-part key is not upper-cased: see domainKeyToUpper.
			toUpper = domainKeyToUpper(source.DomainKeySpec, keys)
			if source.DomainKeySpec != nil && len(source.DomainKeySpec.HashingOverride) > 0 {
				hashingAlgo = source.DomainKeySpec.HashingOverride
			}
			switch hashingAlgo {
			case "sha1":
				hashingEnum = HashingAlgo_SHA1
			case "md5":
				hashingEnum = HashingAlgo_MD5
			case "none":
				hashingEnum = HashingAlgo_None
			default:
				return nil, fmt.Errorf(
					"error: unknown hashing algo '%s' for computing domain key, expecting sha1, md5 or none, check JETS_DOMAIN_KEY_HASH_ALGO",
					hashingAlgo)
			}
		}

		compositeInputKey, err = ParsePreprocessingExpressions(keys, toUpper, source.Columns)
		if err != nil {
			log.Printf("error while calling ParsePreprocessingExpressions for source %s with keys %v: %v\ncolumns are %v", source.Name, keys, err, source.Columns)
			return nil, fmt.Errorf("while calling ParsePreprocessingExpressions (input channel name %s): %v", source.Name, err)
		}
	}

	var partitions int
	if !spec.NoPartitions {
		if spec.NbrJetsPartitionsAny != nil {
			partitions = toInt(spec.NbrJetsPartitionsAny)
		} else {
			partitions = ctx.cpConfig.ClusterConfig.NbrPartitions(spec.MultiStepShardingMode)
			if spec.MaxNbrJetsPartitionsAny != nil {
				partitions = min(partitions, toInt(spec.MaxNbrJetsPartitionsAny))
			}
		}
	}
	var altInputKey []PreprocessingFunction
	if len(spec.AlternateCompositeExpr) > 0 {
		altInputKey, err = ParsePreprocessingExpressions(spec.AlternateCompositeExpr, true, source.Columns)
		if err != nil {
			return nil, fmt.Errorf("%v in source name %s", err, source.Name)
		}
	}
	// var debugCount int
	// if ctx.cpConfig.ClusterConfig.IsDebugMode {
	// 	debugCount = 100
	// }

	var exprColumn keyColumn
	if inputPos > -1 {
		exprColumn = keyColumn{name: spec.Expr, pos: inputPos}
	}
	return &HashEvaluator{
		inputPos:          inputPos,
		compositeInputKey: compositeInputKey,
		partitions:        uint64(partitions),
		altInputKey:       altInputKey,
		computeDomainKey:  spec.ComputeDomainKey,
		hashingAlgo:       hashingEnum,
		delimit:           DomainKeyDelimit,
		exprColumn:        exprColumn,
		compositeColumns:  keyColumnsOf(compositeInputKey, source.Columns),
		altColumns:        keyColumnsOf(altInputKey, source.Columns),
		// debugCount: debugCount,
	}, nil
}

func toInt(value any) int {
	n, err := utils.ToInt(value)
	if err != nil {
		log.Printf("Warning: Invalid nbr partitions value '%v', defaulting to 0", value)
		return 0
	}
	return n
}

func Hash(key []byte, partitions uint64) uint64 {
	h := fnv.New64a()
	h.Write(key)
	keyHash := h.Sum64()
	if partitions > 0 {
		keyHash = keyHash % partitions
	}
	return keyHash
}
func partition(key, partitions uint64) uint64 {
	if partitions > 0 {
		key = key % partitions
	}
	return key
}

func EvalHash(key any, partitions uint64) *uint64 {
	var hashedValue uint64
	if key == nil {
		if partitions > 0 {
			hashedValue = uint64(rand.Int63n(int64(partitions)))
		}
		return &hashedValue
	}
	switch vv := key.(type) {
	case string:
		hashedValue = Hash([]byte(vv), partitions)
	case int:
		hashedValue = partition(uint64(vv), partitions)
	case uint:
		hashedValue = partition(uint64(vv), partitions)
	case int32:
		hashedValue = partition(uint64(vv), partitions)
	case uint32:
		hashedValue = partition(uint64(vv), partitions)
	case int64:
		hashedValue = partition(uint64(vv), partitions)
	case uint64:
		hashedValue = partition(uint64(vv), partitions)
	case []byte:
		hashedValue = Hash(vv, partitions)
	case bool:
		if vv {
			hashedValue = uint64(1)
		} else {
			hashedValue = uint64(0)
		}
	case time.Time:
		hashedValue = partition(uint64(vv.Unix()), partitions)

	default:
		hashedValue = Hash(fmt.Appendf(nil, "%v", vv), partitions)
	}
	return &hashedValue
}

func (ctx *HashEvaluator) ComputeHash(input []any) (any, error) {
	var err error
	if input == nil {
		return nil, fmt.Errorf("error HashEvaluator.ComputeHash cannot have nil input")
	}
	if ctx.computeDomainKey {
		return ctx.ComputeDomainKey(input)
	}

	// Compute the hash of the value at inputPos, or of the composite key; when that
	// is null, or the composite key is empty, use the alternate (composite) key.
	// A column past the end of the record reads as a null, a row issue (see
	// column_evaluators_row_issues.go).
	var inputVal, hashedValue any
	var missing []keyColumn
	switch {
	case ctx.inputPos > -1:
		inputVal = sortKeyAt(&input, ctx.inputPos)
		if ctx.inputPos >= len(input) {
			missing = append(missing, ctx.exprColumn)
		}
	case len(ctx.compositeInputKey) > 0:
		missing = missingKeyColumns(input, ctx.compositeColumns, missing)
		var buf bytes.Buffer
		err = makeAlternateKey(&buf, &ctx.compositeInputKey, "", &input)
		if err != nil {
			return nil, fmt.Errorf("while making composite key for HashEvaluator.ComputeHash: %v", err)
		}
		// An empty composite key (every part wrote nothing) takes the alternate
		// key. Until 2026-11-29 it was kept as an empty value, which is not nil,
		// so the alternate key was never used behind a composite_expr. With no
		// alternate key, the empty key is hashed, as before.
		if buf.Len() > 0 || len(ctx.altInputKey) == 0 {
			inputVal = buf.Bytes()
		}
	}

	// If the input value is null and we have an alternate key, use the alternate key to compute the hash
	if inputVal == nil && len(ctx.altInputKey) > 0 {
		missing = missingKeyColumns(input, ctx.altColumns, missing)
		// Make the alternate key to hash
		var buf bytes.Buffer
		err = makeAlternateKey(&buf, &ctx.altInputKey, "", &input)
		if err != nil {
			return nil, err
		}
		inputVal = buf.Bytes()
	}
	reportShortRecord(ctx.rowIssues, "hash", input, missing)

	h := EvalHash(inputVal, ctx.partitions)
	if h != nil {
		hashedValue = *h
		// 	log.Printf("##### # EvalHash k: %v, nbr partitions: %d => %v\n", inputVal, ctx.partitions, hashedValue)
		// } else {
		// 	log.Printf("##### # EvalHash k: %v, nbr partitions: %d => NULL\n", inputVal, ctx.partitions)
	}
	// if ctx.debugCount > 0 {
	// 	log.Printf("HashEvaluator.ComputeHash debug %d: input=%v => hash=%v\n", ctx.debugCount, inputVal, hashedValue)
	// 	ctx.debugCount--
	// }
	return hashedValue, nil
}

func (ctx *HashEvaluator) ComputeDomainKey(input []any) (any, error) {
	var err error
	var data []byte
	if ctx.inputPos > -1 {
		if ctx.inputPos >= len(input) {
			// A column past the end of the record reads as a null, which writes an
			// empty domain key value, as a null part of a composite key does: a row
			// issue (see column_evaluators_row_issues.go). Until 2026-11-29 it
			// was an error.
			reportShortRecord(ctx.rowIssues, "hash", input, []keyColumn{ctx.exprColumn})
			if ctx.hashingAlgo == HashingAlgo_None {
				return "", nil
			}
			data = []byte{}
		} else {
			inputVal, ok := input[ctx.inputPos].(string)
			if !ok {
				return nil, fmt.Errorf("error: ComputeDomainKey expected string value at position %d but got %T: %v", ctx.inputPos, input[ctx.inputPos], input[ctx.inputPos])
			}
			if ctx.hashingAlgo == HashingAlgo_None {
				return inputVal, nil
			}
			data = []byte(inputVal)
		}
	} else {
		// Use the composite key. A column past the end of the record reads as a
		// null, a row issue.
		reportShortRecord(ctx.rowIssues, "hash", input, missingKeyColumns(input, ctx.compositeColumns, nil))
		var buf bytes.Buffer
		err = makeAlternateKey(&buf, &ctx.compositeInputKey, ctx.delimit, &input)
		if err != nil {
			return nil, err
		}
		if ctx.hashingAlgo == HashingAlgo_None {
			return buf.String(), nil
		}
		data = buf.Bytes()
	}

	switch ctx.hashingAlgo {
	case HashingAlgo_SHA1:
		return uuid.NewSHA1(HashingSeed, data).String(), nil
	case HashingAlgo_MD5:
		return uuid.NewMD5(HashingSeed, data).String(), nil
	default:
		// not expected to come here since we already check for HashingAlgo_None
		log.Printf("warning: ComputeDomainKey with unknown hashing algo '%s', returning unhashed composite key", ctx.hashingAlgo.String())
		return string(data), nil
	}
}

func makeAlternateKey(buf *bytes.Buffer, compositeKey *[]PreprocessingFunction, delimit string, input *[]any) error {
	var err error
	sz := len(delimit)
	for i, pf := range *compositeKey {
		if i > 0 && sz > 0 {
			buf.WriteString(delimit)
		}
		err = pf.ApplyPF(buf, input)
		if err != nil {
			return err
		}
	}
	return nil
}
