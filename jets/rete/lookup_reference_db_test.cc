#include <cstdlib>
#include <filesystem>
#include <string>

#include <sqlite3.h>
#include <unistd.h>

#include <gtest/gtest.h>

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/rete_meta_store_factory.h"
#include "../rete/lookup_sql_helper.h"

// A lookup table whose rows are in the reference database (lookup_tables.db_name =
// 'reference'): the engine reads it in place from the file JETS_REFERENCE_DB names,
// read-only and immutable, and not from lookup.db. The fixture is lookup_rand_test.cc's
// (test_data/lookup_helper_test_workspace.db): its procedure lookup, key 100 one row, key 200 two rows.

namespace jets::rete {
namespace {

struct Scratch {
  std::filesystem::path dir;
  Scratch(std::string const& name)
    // a space and a '#' in the directory: the reference database is opened by URI
    : dir(std::filesystem::temp_directory_path() / (name + " #" + std::to_string(getpid())))
  {
    std::filesystem::remove_all(dir);
    std::filesystem::create_directories(dir);
  }
  ~Scratch() { std::filesystem::remove_all(dir); }
};

// A copy of the fixture's workspace db with lookup_tables.db_name, as the compiler
// writes it since the reference database, set to db_name for every table.
std::filesystem::path workspace_db(Scratch const& s, char const* db_name)
{
  auto ws = s.dir / "workspace.db";
  std::filesystem::copy_file("test_data/lookup_helper_test_workspace.db", ws,
    std::filesystem::copy_options::overwrite_existing);
  sqlite3 * db = nullptr;
  EXPECT_EQ(sqlite3_open(ws.c_str(), &db), SQLITE_OK);
  std::string sql = "ALTER TABLE lookup_tables ADD COLUMN db_name TEXT;";
  if(db_name) sql += std::string("UPDATE lookup_tables SET db_name = '") + db_name + "';";
  EXPECT_EQ(sqlite3_exec(db, sql.c_str(), nullptr, nullptr, nullptr), SQLITE_OK);
  sqlite3_close(db);
  return ws;
}

struct EnvGuard {
  EnvGuard(char const* value) { setenv(kReferenceDbEnvVar, value, 1); }
  ~EnvGuard() { unsetenv(kReferenceDbEnvVar); }
};

int served_rows(ReteMetaStoreFactory & factory, std::string const& key)
{
  auto meta_store = factory.get_rete_meta_store("lookup_helper_test_workspace.jr");
  EXPECT_TRUE(meta_store);
  if(not meta_store) return -1;
  auto rdf_session = rdf::create_rdf_session(rdf::create_rdf_graph(factory.get_rmgr()));
  auto rete_session = create_rete_session(meta_store, rdf_session.get());
  rete_session->initialize();
  auto helper = meta_store->get_lookup_sql_helper();
  auto * rmgr = rdf_session->rmgr();
  rdf::RdfAstType multi;
  EXPECT_EQ(helper->multi_lookup(rete_session.get(), "acme:ProcedureLookup", key, &multi), 0);
  int rows = 0;
  auto itor = rdf_session->find(rmgr->create_resource("jets:acme:ProcedureLookup:" + key),
    rmgr->jets()->jets__lookup_multi_rows, rdf::make_any());
  for(; not itor.is_end(); itor.next()) rows++;
  return rows;
}

TEST(LookupReferenceDbTest, AReferenceTableIsReadFromTheReferenceDatabase)
{
  Scratch s("lookup_reference_db");
  auto ws = workspace_db(s, kReferenceDbName);
  auto ref = s.dir / "reference.db";
  std::filesystem::copy_file("test_data/lookup_helper_test_data.db", ref);
  // lookup.db does not exist: a table in the reference database never opens it
  auto lookup = s.dir / "lookup.db";
  EnvGuard env(ref.c_str());
  {
    ReteMetaStoreFactory factory;
    ASSERT_EQ(factory.load_database(ws.string(), lookup.string()), 0);
    EXPECT_EQ(served_rows(factory, "200"), 2);
    EXPECT_EQ(served_rows(factory, "100"), 1);
    EXPECT_EQ(served_rows(factory, "999"), 0);
  }
  EXPECT_FALSE(std::filesystem::exists(lookup)) << lookup << " was created";
  // nothing written beside the reference database: no journal, no lock file
  int files = 0;
  for(auto const& e: std::filesystem::directory_iterator(s.dir)) { (void)e; files++; }
  EXPECT_EQ(files, 2) << "files beside the reference database";
}

// The reference database's connections are read-only, and immutable
TEST(LookupReferenceDbTest, ReferenceConnectionsAreReadOnlyAndImmutable)
{
  Scratch s("lookup_reference_ro");
  auto ref = s.dir / "reference.db";
  std::filesystem::copy_file("test_data/lookup_helper_test_data.db", ref);
  auto location = reference_db_location(ref.string());
  EXPECT_EQ(location.display, ref.string());
  EXPECT_NE(location.path.find("immutable=1"), std::string::npos) << location.path;
  EXPECT_NE(location.path.find("%23"), std::string::npos) << "the '#' is not encoded: " << location.path;
  DBConnectionPool pool(location.path, location.flags);
  pool.initialize("SELECT count(*) FROM \"acme:ProcedureLookup\"", "");
  auto lc = pool.get_connection();
  ASSERT_NE(lc.db, nullptr);
  EXPECT_EQ(sqlite3_db_readonly(lc.db, "main"), 1);
  ASSERT_EQ(sqlite3_step(lc.stmt1), SQLITE_ROW);
  EXPECT_EQ(sqlite3_column_int(lc.stmt1, 0), 3);
  sqlite3_reset(lc.stmt1);
  pool.put_connection(lc);
}

// A table declared in the reference database whose file is absent is an error at
// load, and the file is not created
TEST(LookupReferenceDbTest, AMissingReferenceDatabaseIsAnErrorAndIsNotCreated)
{
  Scratch s("lookup_reference_missing");
  auto ws = workspace_db(s, kReferenceDbName);
  auto ref = s.dir / "reference.db";
  EnvGuard env(ref.c_str());
  {
    ReteMetaStoreFactory factory;
    EXPECT_NE(factory.load_database(ws.string(), "test_data/lookup_helper_test_data.db"), 0);
  }
  EXPECT_FALSE(std::filesystem::exists(ref)) << ref << " was created";
}

// A table in lookup.db (db_name NULL) is read from lookup.db, and the reference
// database is not opened, whatever JETS_REFERENCE_DB names
TEST(LookupReferenceDbTest, ALookupDbTableDoesNotOpenTheReferenceDatabase)
{
  Scratch s("lookup_reference_unused");
  auto ws = workspace_db(s, nullptr);
  auto ref = s.dir / "reference.db";
  EnvGuard env(ref.c_str());
  {
    ReteMetaStoreFactory factory;
    ASSERT_EQ(factory.load_database(ws.string(), "test_data/lookup_helper_test_data.db"), 0);
    EXPECT_EQ(served_rows(factory, "200"), 2);
  }
  EXPECT_FALSE(std::filesystem::exists(ref)) << ref << " was created";
}

// Any other database name is an error naming the table
TEST(LookupReferenceDbTest, AnUnknownDatabaseIsAnError)
{
  Scratch s("lookup_reference_unknown");
  auto ws = workspace_db(s, "elsewhere");
  ReteMetaStoreFactory factory;
  EXPECT_NE(factory.load_database(ws.string(), "test_data/lookup_helper_test_data.db"), 0);
}

TEST(LookupReferenceDbTest, ThePathIsTheVariableElseTheImages)
{
  unsetenv(kReferenceDbEnvVar);
  EXPECT_EQ(reference_db_path(), "/jets_reference/reference.db");
  EnvGuard env("/tmp/elsewhere/reference.db");
  EXPECT_EQ(reference_db_path(), "/tmp/elsewhere/reference.db");
  EXPECT_EQ(immutable_db_uri("/a b/50%?#.db"), "file:/a b/50%25%3f%23.db?mode=ro&immutable=1");
}

}   // namespace
}   // namespace jets::rete
