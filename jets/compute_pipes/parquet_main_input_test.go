package compute_pipes

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// parquetLoadCase is a node of a parquet sharding step reading its main input
// files, with StartComputePipes's part played by a goroutine that receives the
// first file's schema and takes the main input's row columns from it
// (inputRowColumnsOfSchema), as StartComputePipes does.
type parquetLoadCase struct {
	declared    []string
	domainClass string
	added       []string
	files       []string          // parquet files, copied: the loader removes what it reads
	runFirst    *parquetFirstFile // the run's first file's columns, from the sharding start
}

type parquetLoadResult struct {
	rows      [][]any
	irc       InputRowColumns
	ircErr    error
	loaderErr error
	columns   []string // the main input's columns once the read is done
	schema    []string // the columns of the schema handed to StartComputePipes
}

func loadParquetMainInput(t *testing.T, c parquetLoadCase) parquetLoadResult {
	t.Helper()
	cpCtx := ComputePipesContextTestBuilder{
		CpipesMode:           "sharding",
		Format:               "parquet",
		InputColumns:         c.declared,
		AddionalInputHeaders: c.added,
	}.build()
	cpCtx.NodeId = 1 // node 0 also saves the schema to s3
	cpCtx.Done = make(chan struct{})
	cpCtx.ChResults = &ChannelResults{LoadFromS3FilesResultCh: make(chan LoadFromS3FilesResult, 10)}
	cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.DomainClass = c.domainClass
	if c.runFirst != nil {
		cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.FileHeader = c.runFirst.columns
		cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.FileHeaderKey = c.runFirst.key
	}
	ic := &cpCtx.CpConfig.PipesConfig[0].InputChannel
	ic.Name, ic.BadRowsConfig = "input_row", nil
	cpCtx.FileNamesCh = []chan FileName{make(chan FileName, len(c.files))}
	for _, f := range c.files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), filepath.Base(f))
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		cpCtx.FileNamesCh[0] <- FileName{LocalFileName: path,
			InFileKeyInfo: FileKeyInfo{key: "in/" + filepath.Base(f), size: len(b)}}
	}
	close(cpCtx.FileNamesCh[0])

	var res parquetLoadResult
	inputSchemaCh := make(chan *ParquetSchemaInfo, 1)
	started := make(chan struct{})
	go func() {
		// StartComputePipes: the schema, then the columns from it
		defer close(started)
		if s := <-inputSchemaCh; s != nil {
			res.schema = s.Columns()
			res.irc, res.ircErr = cpCtx.inputRowColumnsOfSchema(s)
		}
	}()
	out := make(chan []any, 50)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for row := range out {
			res.rows = append(res.rows, row)
		}
	}()
	func() {
		defer func() {
			if r := recover(); r != nil {
				res.loaderErr = errPanic{r}
				close(out)
			}
		}()
		res.loaderErr = cpCtx.loadMainInput(out, ic, inputSchemaCh)
	}()
	close(inputSchemaCh)
	<-started
	<-drained
	close(cpCtx.ChResults.LoadFromS3FilesResultCh)
	for r := range cpCtx.ChResults.LoadFromS3FilesResultCh {
		if r.Err != nil && res.loaderErr == nil {
			res.loaderErr = r.Err
		}
	}
	res.columns = cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns
	return res
}

// A node reads its parquet files one after the other while StartComputePipes,
// on another goroutine, takes the main input's columns from the first file's
// schema. The columns are resolved by the read, once, before it hands the
// schema over, and StartComputePipes only reads them. Until 2026-12-13
// StartComputePipes wrote them from the schema while the read went on to its
// next file and read them there: a data race, which go test -race reports.
// The files repeat a field name, so the second file is also read under the
// unique names the first gave the run.
func TestTheParquetMainInputColumnsAreResolvedOnceBeforeTheSchemaIsHandedOver(t *testing.T) {
	fields := []string{"a", "b", "a"}
	res := loadParquetMainInput(t, parquetLoadCase{
		added: []string{"jets:key"},
		files: []string{
			repeatedFieldParquetFile(t, "part0001.parquet", fields, []string{"A1", "B1", "A2"}),
			repeatedFieldParquetFile(t, "part0002.parquet", fields, []string{"a1", "b1", "a2"}),
		},
	})
	if res.loaderErr != nil || res.ircErr != nil {
		t.Fatalf("the read: %v, the columns: %v", res.loaderErr, res.ircErr)
	}
	want := [][]any{{"A1", "B1", "A2", nil}, {"a1", "b1", "a2", nil}}
	if !reflect.DeepEqual(res.rows, want) {
		t.Errorf("rows %v, want %v", res.rows, want)
	}
	wantColumns := []string{"a", "b", "a_2", "jets:key"}
	if !reflect.DeepEqual(res.columns, wantColumns) || !reflect.DeepEqual(res.irc.MainInput, wantColumns) {
		t.Errorf("the main input's columns %v, StartComputePipes's %v; want %v", res.columns, res.irc.MainInput, wantColumns)
	}
	if want := []string{"a", "b", "a", "jets:key"}; !reflect.DeepEqual(res.irc.OriginalHeaders, want) {
		t.Errorf("the original headers %v, want %v", res.irc.OriginalHeaders, want)
	}
}

// A parquet main input with a domain class and no declared columns: the casts
// to the class's property types are built once the columns are known, from the
// first file's schema. Until 2026-12-13 they were built before the first file
// was read, from no columns, and the read indexed the empty list of casts on its
// first value: a panic.
func TestAParquetMainInputCastsItsColumnsWhenTheyComeFromTheFirstFile(t *testing.T) {
	withDataProperties(t, map[string]*rete.PropertyNode{
		"b": {Type: "int"},
	})
	res := loadParquetMainInput(t, parquetLoadCase{
		domainClass: "test:Class",
		files: []string{
			repeatedFieldParquetFile(t, "part0001.parquet", []string{"a", "b"}, []string{"A1", "12"}),
			repeatedFieldParquetFile(t, "part0002.parquet", []string{"a", "b"}, []string{"A2", "34"}),
		},
	})
	if res.loaderErr != nil || res.ircErr != nil {
		t.Fatalf("the read: %v, the columns: %v", res.loaderErr, res.ircErr)
	}
	want := [][]any{{"A1", 12}, {"A2", 34}}
	if !reflect.DeepEqual(res.rows, want) {
		t.Errorf("rows %#v, want %#v", res.rows, want)
	}
}
