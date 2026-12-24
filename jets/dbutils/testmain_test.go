package dbutils

import (
	"testing"

	"github.com/artisoft-io/jetstore/jets/dbtest"
)

// TestMain gives the package's database tests a database of their own on the
// server JETS_TEST_DSN names; see jets/dbtest. Without JETS_TEST_DSN they skip.
// The server must check passwords on TCP connections, as the postgres image
// does when POSTGRES_PASSWORD is set.
func TestMain(m *testing.M) { dbtest.Main(m) }
