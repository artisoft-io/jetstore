package migratedb

// The warning for a unique index the migration does not create
// (uniqueIndexClashMessage): the generic advice, and the platform client named
// as the one to keep where client_registry's names clash with one of it.
// No database: the clash is built as NewUniqueIndexClashes returns it.

import (
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/schema"
)

func clientClash(table, exprs string, groups ...string) schema.UniqueIndexClash {
	return schema.UniqueIndexClash{
		Table:       table,
		Index:       schema.IndexDefinition{IndexName: lowerClientIndex},
		Expressions: exprs,
		Groups:      groups,
		FindQuery:   "SELECT 1",
	}
}

const (
	genericAdvice  = "then rename or delete all but one row of each; a later migration creates the index once none is left"
	platformAdvice = "then rename or delete all but one row of each, keeping the platform client, which " +
		"jets_init_db.sql writes at every base init and the platform's own configurations name: "
)

func TestUniqueIndexClashMessage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clash schema.UniqueIndexClash
		want  string // what follows the clash and its query
	}{
		{"two clients of the installation",
			clientClash("jetsapi.client_registry", "lower(client)", "Client_A, client_a"),
			genericAdvice},
		{"a client holding a platform client's name",
			clientClash("jetsapi.client_registry", "lower(client)", "Any, any"),
			platformAdvice + "keep Any and rename or delete any; a later migration creates the index once none is left"},
		{"both platform clients, in several cases, and another clash",
			clientClash("jetsapi.client_registry", "lower(client)", "ANY, Any, any", "Client_A, client_a", "JETSA, JetsA"),
			platformAdvice + "keep Any and rename or delete ANY, any; keep JetsA and rename or delete JETSA; " +
				"a later migration creates the index once none is left"},
		{"the platform client deleted, its name held in two other cases",
			clientClash("jetsapi.client_registry", "lower(client)", "JETSA, jetsa"),
			platformAdvice + "keep JetsA and rename or delete JETSA, jetsa; a later migration creates the index once none is left"},
		{"a name holding the separator is not a platform client's",
			clientClash("jetsapi.client_registry", "lower(client)", "Any, x, any, x"),
			genericAdvice},
		{"the same names in another table",
			clientClash("jetsapi.client_org_registry", "lower(client)", "Any, any"),
			genericAdvice},
		{"the same names under another index of client_registry",
			clientClash("jetsapi.client_registry", "lower(client), details", "Any, any"),
			genericAdvice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := uniqueIndexClashMessage(tc.clash)
			prefix := tc.clash.String() + ". Find them with SELECT 1, "
			if !strings.HasPrefix(got, prefix) || strings.TrimPrefix(got, prefix) != tc.want {
				t.Errorf("got\n  %s\nwant\n  %s%s", got, prefix, tc.want)
			}
		})
	}
}
