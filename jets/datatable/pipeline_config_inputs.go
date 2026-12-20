package datatable

import (
	"context"
	"log"
	"net/http"

	"github.com/artisoft-io/jetstore/jets/crossclient"
	"github.com/jackc/pgx/v5/pgxpool"
)

// crossClientChecks are the statements that may leave a pipeline configuration
// reading a process input of another client: the pipeline configuration's
// insert and update, which name its inputs, and the process input's update,
// which may change its client.
var crossClientChecks = map[string]bool{
	"pipeline_config":        true,
	"update/pipeline_config": true,
	"update2/process_input":  true,
}

// refuseCrossClientInputs refuses a row of table, one of crossClientChecks,
// that would leave a pipeline configuration reading a process input of another
// client, naming the pipeline and the input (jets/crossclient): 400 with the
// refusal, or 500 when the check could not be made. Before December 2026 the
// row was written, and the pipeline then read the other client's files.
func refuseCrossClientInputs(pool *pgxpool.Pool, table string, row map[string]any) (int, error) {
	ctx := context.Background()
	var found []crossclient.Row
	var err error
	if table == "update2/process_input" {
		found, err = crossclient.CheckInput(ctx, pool, crossclient.Input{
			Key: row["key"], Client: row["client"], Org: row["org"], ObjectType: row["object_type"],
			TableName: row["table_name"], SourceType: row["source_type"],
		})
	} else {
		found, err = crossclient.CheckPipeline(ctx, pool, crossclient.Pipeline{
			Key: row["key"], Client: row["client"], ProcessName: row["process_name"],
			Main: row["main_process_input_key"], Merged: row["merged_process_input_keys"],
			Injected: row["injected_process_input_keys"],
		})
	}
	if err != nil {
		log.Printf("InsertRows: %s: %v", table, err)
		return http.StatusInternalServerError, err
	}
	if refusal := crossclient.Refusal(found); refusal != nil {
		log.Printf("InsertRows: %s refused: %v", table, refusal)
		return http.StatusBadRequest, refusal
	}
	return http.StatusOK, nil
}
