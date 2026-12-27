package compute_pipes

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/artisoft-io/jetstore/jets/errorcode"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Error totals by code. An operator stops writing process_errors rows at its
// max_error_count, so the rows of a code are a lower bound on its errors. The node
// counts every error it meets by its code, with the workspace's catalogue
// (jets/errorcode), and records the counts beside errors_count, in
// pipeline_execution_details.error_code_counts. Nothing here changes which rows
// are written, and a failure loses the counts, never the node.

// maxErrorCodesPerNode bounds the distinct codes a node counts, and so its memory
// and the size of error_code_counts. Codes come from the catalogue and from
// operator types, never from a message's text, so a node gets near it only with a
// very large catalogue. Past it the counts are marked partial.
const maxErrorCodesPerNode = 256

// catalogueReadTimeout bounds the read of the catalogue when the node is built.
const catalogueReadTimeout = 10 * time.Second

// errorCodeCounts counts a node's errors by code. It is shared by the node's
// operators and their pool workers: a code already seen takes no lock.
type errorCodeCounts struct {
	readOnce  sync.Once
	catalogue atomic.Pointer[errorcode.Catalogue]
	// partial is set when an error is left out of counts
	partial atomic.Bool
	counts  sync.Map // code string to *atomic.Int64
	mu      sync.Mutex
	nbr     int // the entries of counts, under mu
}

// readCatalogue reads the workspace's catalogue, once, for a node that has an
// operator that reports errors. It runs while the node is built, as the
// operators' other reads do: once records flow, every connection may be held by a
// table writer waiting for a record of the worker that would wait for one here.
func (c *errorCodeCounts) readCatalogue(dbpool *pgxpool.Pool) {
	if dbpool == nil {
		return
	}
	c.readOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), catalogueReadTimeout)
		defer cancel()
		var entries []errorcode.Entry
		rows, err := dbpool.Query(ctx, errorcode.SelectCatalogueSQL)
		if err == nil {
			entries, err = errorcode.ReadCatalogue(rows)
			rows.Close()
		}
		// Without the table every workspace message is uncatalogued, for the
		// readers of process_errors too
		if err != nil && !errorcode.IsMissingTable(err) {
			log.Printf("while reading %s, the errors of this node are not counted by code: %v",
				errorcode.TableName, err)
			return
		}
		c.catalogue.Store(errorcode.NewCatalogue(entries))
	})
}

// count counts one error by the code of its message.
func (c *errorCodeCounts) count(operatorType, message string) {
	catalogue := c.catalogue.Load()
	if catalogue == nil {
		c.partial.Store(true)
		return
	}
	code := catalogue.Match(operatorType, message).Code()
	if n, ok := c.counts.Load(code); ok {
		n.(*atomic.Int64).Add(1)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.counts.Load(code); ok {
		n.(*atomic.Int64).Add(1)
		return
	}
	if c.nbr == maxErrorCodesPerNode {
		c.partial.Store(true)
		return
	}
	n := &atomic.Int64{}
	n.Store(1)
	c.counts.Store(code, n)
	c.nbr++
}

// storedOperatorType is the operator type a process_errors row written to ch has:
// "" for a channel whose spec does not declare the column, whose rows have none and
// get their code without it.
func storedOperatorType(ch *OutputChannel, operatorType string) string {
	if ch != nil && ch.Columns != nil {
		if _, ok := (*ch.Columns)["operator_type"]; !ok {
			return ""
		}
	}
	return operatorType
}

// CodeTotals returns the node's errors by code; ok is false when the node met
// errors and could not give them their codes.
func (c *RowErrorCounts) CodeTotals() (t errorcode.Totals, ok bool) {
	if c == nil {
		return t, false
	}
	t.Errors = c.errors.Load()
	t.Partial = c.codes.partial.Load()
	if t.Errors == 0 {
		return t, true
	}
	catalogue := c.codes.catalogue.Load()
	if catalogue == nil {
		// Not counted by code, or errors of a site operator alone
		return t, false
	}
	t.Catalogue = catalogue.Fingerprint()
	t.Codes = map[string]int64{}
	var sum int64
	c.codes.counts.Range(func(code, n any) bool {
		v := n.(*atomic.Int64).Load()
		t.Codes[code.(string)] = v
		sum += v
		return true
	})
	// The sum differs too when an operator of a node that failed is still counting
	t.Partial = t.Partial || sum != t.Errors
	return t, true
}

// RecordErrorCodeCounts writes the node's errors by code to its
// pipeline_execution_details row, key. A node that met none says so, whether or
// not it has an operator that reports errors: NULL means not counted. It is a
// statement of its own, so a database without the column loses only these counts.
// It adds no row to pipeline_execution_details or to process_errors.
func RecordErrorCodeCounts(ctx context.Context, db spanExecer, key int, counts *RowErrorCounts) error {
	totals, ok := counts.CodeTotals()
	if !ok {
		return nil
	}
	doc, err := json.Marshal(totals)
	if err == nil {
		_, err = db.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details
		SET error_code_counts = $1::jsonb WHERE key = $2`, string(doc), key)
	}
	if err != nil {
		return fmt.Errorf("while recording the errors by code on pipeline_execution_details %d: %v", key, err)
	}
	return nil
}
