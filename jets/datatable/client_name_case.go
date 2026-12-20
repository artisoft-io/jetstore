package datatable

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// lowerClientIndex is client_registry's unique index on lower(client)
// (jets_schema.json), since 2026-12-19.
const lowerClientIndex = "client_registry_lower_client_uidx"

// clientNameCaseClash is the refusal, with its status (400), of a new client
// whose name differs from an existing client's only in letter case, nil when
// there is none. A
// client's init script is found by its lower-cased name
// (process_config/<client>_workspace_init_db.sql), so the two would read, and
// a purge of one would name, the same script. The same name, in the same
// case, is not refused: Add Client then updates the client's details.
//
// The database refuses it too, by the unique index, once a migration has
// created it (it is not created while existing clients clash, see
// checkNewUniqueIndexes in jets/migratedb); this check refuses it first, with
// the existing name, and also where the index is not there yet.
func (ctx *DataTableContext) clientNameCaseClash(client any) (int, error) {
	name, ok := client.(string)
	if !ok || name == "" {
		return http.StatusOK, nil // an empty client is refused by its constraint (checkViolation)
	}
	var existing string
	err := ctx.Dbpool.QueryRow(context.Background(), `SELECT client FROM jetsapi.client_registry
		WHERE lower(client) = lower($1) AND client <> $1 ORDER BY client LIMIT 1`, name).Scan(&existing)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return http.StatusOK, nil
	case err != nil:
		return http.StatusInternalServerError, fmt.Errorf("while looking for a client named %s in another case: %v", name, err)
	}
	return http.StatusBadRequest, fmt.Errorf("client %s is refused: client %s exists, and client names must differ by more than "+
		"letter case, since a client's configuration script is found by its lower-cased name", name, existing)
}

// lowerClientViolation is the refusal of a client that the unique index on
// lower(client) refused, nil when err is not that.
func lowerClientViolation(client any, err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != lowerClientIndex {
		return nil
	}
	return fmt.Errorf("client %v is refused: a client of the same name in another letter case exists, and client "+
		"names must differ by more than letter case, since a client's configuration script is found by its "+
		"lower-cased name", client)
}
