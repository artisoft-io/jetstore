package main

import (
	"testing"

	"github.com/artisoft-io/jetstore/jets/dbtest"
)

// TestMain gives the package's database tests a database of their own on the
// server JETS_TEST_DSN names; see jets/dbtest. Without JETS_TEST_DSN they
// skip. Locally:
//
//	docker run -d --rm --name rotate-test-pg -e POSTGRES_PASSWORD=pw -p 5484:5432 postgres:16-alpine
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:5484/postgres \
//	  go test -count=1 ./cdk/jetstore_one/lambdas/rotate_secret/
//
// The server must check passwords on TCP connections, as the postgres image
// does when POSTGRES_PASSWORD is set: the tests are about which password logs
// in.
func TestMain(m *testing.M) { dbtest.Main(m) }
