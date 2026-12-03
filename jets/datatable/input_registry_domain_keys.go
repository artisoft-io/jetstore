package datatable

// The repair of file registrations whose domain keys are not their source
// configuration's.
//
// RegisterFileKeys writes one input_registry row per domain key the file's
// source_config names when the file arrives, and nothing revisits the rows
// afterwards. A file that arrives before its source configuration's domain keys
// are set, or changed, keeps the keys it arrived under: a pipeline whose main
// input is keyed by the new domain key does not list it, and one keyed by the
// old key still does. The view jetsapi.input_registry_domain_key_check
// (jets_init_db.sql) lists those registrations. The Source Configuration flow,
// after a save, and the Load Client Config flow, after a load, show it and offer
// this repair.
//
// For each registration listed, in one transaction:
//   - a row is added for each configured domain key it lacks, a copy of one of
//     its live rows with the missing key as its object_type;
//   - the row of a domain key its source_config no longer names is deleted,
//     unless a pipeline run read it (pipeline_execution_history, live or
//     archived, names it as its main or a merged input). Such a row is kept, as
//     the record of what the run read, and named in the result.
//
// No pipeline is started: registration starts the automated pipelines of a file
// as it arrives, and a repaired file's pipelines are started from the UI.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RepairDomainKeysTable is the insert_rows target the flows post the repair to.
const RepairDomainKeysTable = "repair/input_registry_domain_keys"

// DomainKeyRepair is what RepairInputRegistryDomainKeys did.
type DomainKeyRepair struct {
	// Registrations is the number of registrations listed by the check.
	Registrations int `json:"registrations"`
	// Added and Deleted count input_registry rows.
	Added   int `json:"added"`
	Deleted int `json:"deleted"`
	// Kept names the rows of dropped domain keys that a run read, as
	// "table_name, session session_id, domain key object_type".
	Kept []string `json:"kept"`
}

// Message is the repair's outcome in a sentence, for the flow's notification.
func (r *DomainKeyRepair) Message() string {
	if r.Registrations == 0 {
		return "No file registration needed a repair."
	}
	msg := fmt.Sprintf("Repaired %d file registration(s): %d domain key row(s) added, %d deleted.",
		r.Registrations, r.Added, r.Deleted)
	if len(r.Kept) > 0 {
		msg += fmt.Sprintf(" %d row(s) of domain keys no longer configured were kept, because a pipeline run read them: %s.",
			len(r.Kept), strings.Join(r.Kept, "; "))
	}
	return msg
}

// domainKeyCheckRow is one row of jetsapi.input_registry_domain_key_check.
type domainKeyCheckRow struct {
	key                             int
	client, org, tableName, session string
	registered, configured          []string
}

// splitKeys reads a comma-separated list of the check view.
func splitKeys(csv string) []string {
	if csv == "" {
		return nil
	}
	return strings.Split(csv, ",")
}

// RepairInputRegistryDomainKeys brings the file registrations listed by
// jetsapi.input_registry_domain_key_check into line with their source
// configuration, those of tableName, or all of them when tableName is empty.
// userEmail is written on the rows it adds.
func RepairInputRegistryDomainKeys(ctx context.Context, dbpool *pgxpool.Pool, tableName, userEmail string) (*DomainKeyRepair, error) {
	tx, err := dbpool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("while starting the domain key repair: %w", err)
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT key, client, org, table_name, session_id, registered_domain_keys, configured_domain_keys
		FROM jetsapi.input_registry_domain_key_check
		WHERE $1 = '' OR table_name = $1
		ORDER BY table_name, session_id`, tableName)
	if err != nil {
		return nil, fmt.Errorf("while reading jetsapi.input_registry_domain_key_check: %w", err)
	}
	var listed []domainKeyCheckRow
	for rows.Next() {
		var r domainKeyCheckRow
		var registered, configured string
		if err = rows.Scan(&r.key, &r.client, &r.org, &r.tableName, &r.session, &registered, &configured); err != nil {
			rows.Close()
			return nil, fmt.Errorf("while reading jetsapi.input_registry_domain_key_check: %w", err)
		}
		r.registered, r.configured = splitKeys(registered), splitKeys(configured)
		listed = append(listed, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("while reading jetsapi.input_registry_domain_key_check: %w", err)
	}

	result := &DomainKeyRepair{Registrations: len(listed), Kept: []string{}}
	for _, r := range listed {
		for _, domainKey := range r.configured {
			if slices.Contains(r.registered, domainKey) {
				continue
			}
			tag, err := tx.Exec(ctx, `
				INSERT INTO jetsapi.input_registry
				  (client, org, object_type, file_key, source_period_key, table_name, source_type,
				   schema_provider_json, request_id, session_id, user_email)
				SELECT client, org, $2, file_key, source_period_key, table_name, source_type,
				   schema_provider_json, request_id, session_id, $3
				FROM jetsapi.input_registry WHERE key = $1
				ON CONFLICT ON CONSTRAINT input_registry_unique_cstraintv3 DO NOTHING`,
				r.key, domainKey, userEmail)
			if err != nil {
				return nil, fmt.Errorf("while adding domain key %s to %s, session %s: %w", domainKey, r.tableName, r.session, err)
			}
			result.Added += int(tag.RowsAffected())
		}
		for _, domainKey := range r.registered {
			if slices.Contains(r.configured, domainKey) {
				continue
			}
			tag, err := tx.Exec(ctx, `
				DELETE FROM jetsapi.input_registry ir
				WHERE ir.client = $1 AND ir.org = $2 AND ir.table_name = $3 AND ir.session_id = $4
				  AND ir.object_type = $5 AND ir.deleted_at IS NULL
				  AND NOT EXISTS (
				    SELECT 1 FROM jetsapi.pipeline_execution_history pe
				    WHERE pe.main_input_registry_key = ir.key OR ir.key = ANY(pe.merged_input_registry_keys))`,
				r.client, r.org, r.tableName, r.session, domainKey)
			if err != nil {
				return nil, fmt.Errorf("while removing domain key %s from %s, session %s: %w", domainKey, r.tableName, r.session, err)
			}
			if tag.RowsAffected() == 0 {
				result.Kept = append(result.Kept, fmt.Sprintf("%s, session %s, domain key %s", r.tableName, r.session, domainKey))
			}
			result.Deleted += int(tag.RowsAffected())
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("while committing the domain key repair: %w", err)
	}
	log.Printf("RepairInputRegistryDomainKeys (table %q, by %s): %s", tableName, userEmail, result.Message())
	return result, nil
}

// repairDomainKeysAction is InsertRows' arm for RepairDomainKeysTable: one row,
// whose table_name, when present, limits the repair to one source configuration.
func (ctx *DataTableContext) repairDomainKeysAction(dataTableAction *DataTableAction, userEmail string,
	results *map[string]any) (int, error) {
	if len(dataTableAction.Data) != 1 {
		return http.StatusBadRequest, fmt.Errorf("error: %s takes one row, got %d", RepairDomainKeysTable, len(dataTableAction.Data))
	}
	tableName := ""
	if v, ok := dataTableAction.Data[0]["table_name"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return http.StatusBadRequest, fmt.Errorf("error: %s: table_name must be text", RepairDomainKeysTable)
		}
		tableName = s
	}
	repair, err := RepairInputRegistryDomainKeys(context.Background(), ctx.Dbpool, tableName, userEmail)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	(*results)["repair"] = repair
	(*results)["message"] = repair.Message()
	return http.StatusOK, nil
}
