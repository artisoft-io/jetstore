package datatable

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// clientNotEmptySuffix ends the name of the CHECK constraint that keeps an
// empty client out of a table whose client names a client (jets_schema.json):
// client_registry, client_org_registry, source_config, input_registry and
// pipeline_config, since 2026-12-13.
const clientNotEmptySuffix = "_client_not_empty"

// checkViolation is the refusal of a write to table that the database refused
// for a CHECK constraint, nil when err is not a check violation. A row with an
// empty client is refused as such, and any other check violation names its
// constraint. Before the constraints existed the row was written; the screens'
// forms require a client, so the rows refused are those written through the
// API or by a script.
func checkViolation(table string, err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" { // check_violation
		return nil
	}
	if strings.HasSuffix(pgErr.ConstraintName, clientNotEmptySuffix) {
		return fmt.Errorf("a row of %s must name a client: client is empty (constraint %s)", table, pgErr.ConstraintName)
	}
	return fmt.Errorf("a row of %s violates constraint %s: %s", table, pgErr.ConstraintName, pgErr.Message)
}
