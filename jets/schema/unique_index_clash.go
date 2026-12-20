package schema

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// UniqueIndexClash is a unique index that a migration would create on an
// existing table, and the groups of the table's rows that hold the same
// value of it, which make the CREATE UNIQUE INDEX fail.
type UniqueIndexClash struct {
	Table       string // schema.table
	Index       IndexDefinition
	Expressions string // what the index is on, as written between its parentheses
	// Groups holds, for each value of Expressions that more than one row
	// holds, those rows' values of the columns the index reads, joined with
	// ", ": `Client_A, client_a` for an index on lower(client).
	Groups []string
	// FindQuery is the query that lists the clashing rows.
	FindQuery string
}

func (c UniqueIndexClash) String() string {
	return fmt.Sprintf("%d value(s) of (%s) of %s are held by more than one row, so unique index %s is not created: %s",
		len(c.Groups), c.Expressions, c.Table, c.Index.IndexName, strings.Join(quoteEach(c.Groups), "; "))
}

func quoteEach(groups []string) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = "[" + g + "]"
	}
	return out
}

// uniqueIndexHead matches a unique index definition up to the parenthesis
// that opens its expressions: `UNIQUE INDEX name ON table (` or `... USING
// method (`.
var uniqueIndexHead = regexp.MustCompile(`(?is)^\s*UNIQUE\s+INDEX\s+("[^"]+"|\S+)\s+ON\s+\S+\s*(?:USING\s+\w+\s*)?\(`)

// indexPredicate matches what may follow an index's expressions, a WHERE
// predicate.
var indexPredicate = regexp.MustCompile(`(?is)^WHERE\s+(.+)$`)

// parseUniqueIndex is a unique index definition's expressions, split at their
// top-level commas, and its WHERE predicate, if any. ok is false for a
// definition that is not a unique index, or that carries another clause after
// its expressions (INCLUDE, NULLS NOT DISTINCT, WITH, ...): not one a
// migration can count.
func parseUniqueIndex(def string) (exprs []string, all, predicate string, ok bool) {
	loc := uniqueIndexHead.FindStringIndex(def)
	if loc == nil {
		return nil, "", "", false
	}
	depth, start, end := 1, loc[1], -1
	var inQuote byte
	for i := start; i < len(def) && end < 0; i++ {
		ch := def[i]
		switch {
		case inQuote != 0:
			if ch == inQuote {
				inQuote = 0
			}
		case ch == '\'' || ch == '"':
			inQuote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
			if depth == 0 {
				end = i
			}
		case ch == ',' && depth == 1:
			exprs = append(exprs, strings.TrimSpace(def[start:i]))
			start = i + 1
		}
	}
	if end < 0 {
		return nil, "", "", false
	}
	exprs = append(exprs, strings.TrimSpace(def[start:end]))
	all = strings.TrimSpace(def[loc[1]:end])
	rest := strings.TrimSpace(def[end+1:])
	if rest != "" {
		m := indexPredicate.FindStringSubmatch(rest)
		if m == nil {
			return nil, "", "", false
		}
		predicate = strings.TrimSpace(m[1])
	}
	return exprs, all, predicate, true
}

// NewUniqueIndexClashes is, for each unique index of the definition that the
// existing table does not have yet, the groups of rows that hold the same
// value of it, when there are some. A table that does not exist, or is
// deleted, has none; so has an index the migration cannot count
// (parseUniqueIndex).
//
// UpdateTable creates such an index in the statement that brings the table
// to its definition, so a clash fails that statement and leaves the table as
// it was; a migration of several tables calls this for every table first
// (MigrateSystemTables, jets/migratedb) and skips each index that rows clash
// on (SkipIndex). The rows counted are those whose every expression is not
// NULL, since a unique index does not compare a NULL.
func (tableDefinition *TableDefinition) NewUniqueIndexClashes(dbpool *pgxpool.Pool) ([]UniqueIndexClash, error) {
	if dbpool == nil {
		return nil, errors.New("error: dbpool required")
	}
	if tableDefinition.Deleted {
		return nil, nil
	}
	var unique []IndexDefinition
	for _, idx := range tableDefinition.Indexes {
		if !idx.Deleted && uniqueIndexDef.MatchString(idx.IndexDef) {
			unique = append(unique, idx)
		}
	}
	if len(unique) == 0 {
		return nil, nil
	}
	exists, err := DoesTableExists(dbpool, tableDefinition.SchemaName, tableDefinition.TableName)
	if err != nil || !exists {
		return nil, err
	}
	ctx := context.Background()
	table := pgx.Identifier{tableDefinition.SchemaName, tableDefinition.TableName}.Sanitize()
	var clashes []UniqueIndexClash
	for _, idx := range unique {
		var present bool
		err = dbpool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_indexes
			WHERE schemaname = $1 AND indexname = $2)`, tableDefinition.SchemaName, idx.IndexName).Scan(&present)
		if err != nil {
			return nil, fmt.Errorf("while looking for index %s of %s: %v", idx.IndexName, table, err)
		}
		if present {
			continue
		}
		exprs, all, predicate, ok := parseUniqueIndex(idx.IndexDef)
		if !ok {
			continue
		}
		where := make([]string, 0, len(exprs)+1)
		for _, e := range exprs {
			where = append(where, "("+e+") IS NOT NULL")
		}
		if predicate != "" {
			where = append(where, "("+predicate+")")
		}
		values := tableDefinition.indexColumnsText(all)
		groupQuery := fmt.Sprintf("SELECT string_agg(%s, ', ' ORDER BY %s COLLATE \"C\") FROM %s WHERE %s GROUP BY %s HAVING count(*) > 1",
			values, values, table, strings.Join(where, " AND "), all)
		rows, err := dbpool.Query(ctx, groupQuery)
		if err != nil {
			return nil, fmt.Errorf("while counting the rows of %s that clash on unique index %s: %v", table, idx.IndexName, err)
		}
		groups, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, fmt.Errorf("while counting the rows of %s that clash on unique index %s: %v", table, idx.IndexName, err)
		}
		if len(groups) == 0 {
			continue
		}
		slices.Sort(groups) // byte order, as within each group, for a message that reads the same everywhere
		clashes = append(clashes, UniqueIndexClash{
			Table:       tableDefinition.SchemaName + "." + tableDefinition.TableName,
			Index:       idx,
			Expressions: all,
			Groups:      groups,
			FindQuery: fmt.Sprintf("SELECT * FROM %s WHERE (%s) IN (SELECT %s FROM %s WHERE %s GROUP BY %s HAVING count(*) > 1)",
				table, all, all, table, strings.Join(where, " AND "), all),
		})
	}
	return clashes, nil
}

// indexColumnsText is the text of a row's values of the definition's columns
// that the index expressions name: `client::text` for lower(client), a row of
// them for several, and the whole row when none is named.
func (tableDefinition *TableDefinition) indexColumnsText(exprs string) string {
	var cols []string
	for _, col := range tableDefinition.Columns {
		if col.Deleted {
			continue
		}
		if regexp.MustCompile(`(?i)(^|[^\w"])"?` + regexp.QuoteMeta(col.ColumnName) + `"?($|[^\w"])`).MatchString(exprs) {
			cols = append(cols, pgx.Identifier{col.ColumnName}.Sanitize())
		}
	}
	switch len(cols) {
	case 0:
		return pgx.Identifier{tableDefinition.TableName}.Sanitize() + "::text"
	case 1:
		return cols[0] + "::text"
	default:
		return "ROW(" + strings.Join(cols, ", ") + ")::text"
	}
}
