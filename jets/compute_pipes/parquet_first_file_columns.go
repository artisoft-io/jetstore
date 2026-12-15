package compute_pipes

import (
	"errors"
	"fmt"
	"io"
	"log"

	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet"
	"github.com/apache/arrow/go/v17/parquet/file"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
)

// The columns of the run's first parquet file of the main input, read by the
// sharding start when the main input declares none. Added 2026-12-14.
//
// The start hands them to every node (InputSourceSpec.FileHeader), as it hands
// the header of a csv or xlsx main input's first file, so that every node takes
// the same columns, in the same order, and refuses a file whose columns are
// not those (main_input_file_columns.go). Only the file's footer is read: the
// parquet reader reads the schema from the end of the file, through
// s3RangeReader, which fetches each range it is asked for.

// parquetFileColumns returns the columns of the parquet file read through r,
// key, as a node takes them from its first file (NewParquetSchemaInfo).
func parquetFileColumns(r parquet.ReaderAtSeeker, key string) ([]string, error) {
	pqFileReader, err := file.NewParquetReader(r)
	if err != nil {
		return nil, fmt.Errorf("while opening the parquet file reader for '%s': %v", key, err)
	}
	defer pqFileReader.Close()
	reader, err := pqarrow.NewFileReader(pqFileReader, pqarrow.ArrowReadProperties{}, memory.NewGoAllocator())
	if err != nil {
		return nil, fmt.Errorf("while opening the pqarrow file reader for '%s': %v", key, err)
	}
	schema, err := reader.Schema()
	if err != nil || schema == nil {
		return nil, fmt.Errorf("while getting the arrow schema of '%s': %v", key, err)
	}
	columns := NewParquetSchemaInfo(schema).Columns()
	if len(columns) == 0 {
		return nil, fmt.Errorf("error: the parquet file '%s', the main input's first, has no columns", key)
	}
	return columns, nil
}

// fetchParquetFirstFileColumns reads the columns of the main input's first
// parquet file, key, of size bytes, from its footer.
func fetchParquetFirstFileColumns(bucket, key string, size int64) ([]string, error) {
	if awsi.IsJetStoreBucket(bucket) {
		bucket = bucketName
	}
	columns, err := parquetFileColumns(&s3RangeReader{bucket: bucket, key: key, size: size}, key)
	if err != nil {
		return nil, err
	}
	log.Printf("The main input's first file %s has the parquet columns %v; every node reads them", key, columns)
	return columns, nil
}

// s3RangeReader reads an s3 object of a known size, one ranged download per
// ReadAt.
type s3RangeReader struct {
	bucket, key string
	size, pos   int64
}

func (r *s3RangeReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("s3RangeReader.ReadAt: negative offset")
	}
	if off >= r.size {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	end := min(off+int64(len(p)), r.size) - 1
	rng := fmt.Sprintf("bytes=%d-%d", off, end)
	w := manager.NewWriteAtBuffer(make([]byte, 0, end-off+1))
	if _, err := awsi.DownloadFromS3WithRetry(downloader, r.bucket, r.key, &rng, w); err != nil {
		return 0, err
	}
	n := copy(p, w.Bytes())
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *s3RangeReader) Seek(offset int64, whence int) (int64, error) {
	var pos int64
	switch whence {
	case io.SeekStart:
		pos = offset
	case io.SeekCurrent:
		pos = r.pos + offset
	case io.SeekEnd:
		pos = r.size + offset
	default:
		return 0, fmt.Errorf("s3RangeReader.Seek: invalid whence %d", whence)
	}
	if pos < 0 {
		return 0, errors.New("s3RangeReader.Seek: negative position")
	}
	r.pos = pos
	return pos, nil
}
