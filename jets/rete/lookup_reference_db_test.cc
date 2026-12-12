#include <cstdlib>
#include <filesystem>
#include <string>
#include <vector>

#include <sqlite3.h>
#include <unistd.h>

#include <gtest/gtest.h>

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/rete_types_impl.h"
#include "../rete/rete_meta_store_factory.h"
#include "../rete/lookup_sql_helper.h"

// A lookup table whose rows are in the reference database (lookup_tables.db_name =
// 'reference'): the engine reads it in place from the file JETS_REFERENCE_DB names,
// read-only and immutable, and not from lookup.db.
//
// Two fixtures. test_data/lookup_reference_db_workspace.db is compiled from
// test_data/lookup_reference_db/ (see test_data/Readme.md): one reference table,
// ref:CodeNames, declared in a file three main rule files import; ref_reader.jr names
// it in a lookup, ref_free.jr reads no lookup table, ref_by_var.jr looks up a table
// named by a variable. test_data/lookup_reference_db_reference.db is its reference
// database (C1 and C2). The older tests use lookup_rand_test.cc's fixture
// (test_data/lookup_helper_test_workspace.db), whose main rule file has no rule.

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

// A copy of the rule-less fixture's workspace db with lookup_tables.db_name, as the
// compiler writes it since the reference database, set to db_name for every table.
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

constexpr char const* kRefWorkspace = "test_data/lookup_reference_db_workspace.db";
constexpr char const* kRefReader = "jet_rules/ref/ref_reader.jr";
constexpr char const* kRefFree = "jet_rules/ref/ref_free.jr";
constexpr char const* kRefByVar = "jet_rules/ref/ref_by_var.jr";

struct EnvGuard {
  EnvGuard(char const* value) { setenv(kReferenceDbEnvVar, value, 1); }
  ~EnvGuard() { unsetenv(kReferenceDbEnvVar); }
};

int served_rows(ReteMetaStoreFactory & factory, std::string const& main_rule,
  std::string const& table, std::string const& key)
{
  auto meta_store = factory.get_rete_meta_store(main_rule);
  EXPECT_TRUE(meta_store);
  if(not meta_store) return -1;
  auto rdf_session = rdf::create_rdf_session(rdf::create_rdf_graph(factory.get_rmgr()));
  auto rete_session = create_rete_session(meta_store, rdf_session.get());
  rete_session->initialize();
  auto helper = meta_store->get_lookup_sql_helper();
  auto * rmgr = rdf_session->rmgr();
  rdf::RdfAstType multi;
  EXPECT_EQ(helper->multi_lookup(rete_session.get(), table, key, &multi), 0);
  int rows = 0;
  auto itor = rdf_session->find(rmgr->create_resource("jets:" + table + ":" + key),
    rmgr->jets()->jets__lookup_multi_rows, rdf::make_any());
  for(; not itor.is_end(); itor.next()) rows++;
  return rows;
}

// Runs main_rule over one ref:Line per code (subject l<i>) and returns each line's
// ref:name, "" for none. The lines name ref:CodeNames as their ref:table, which
// ref_by_var.jr reads.
std::vector<std::string> names_of(ReteMetaStoreFactory & factory, std::string const& main_rule,
  std::vector<std::string> const& codes)
{
  std::vector<std::string> names;
  auto meta_store = factory.get_rete_meta_store(main_rule);
  EXPECT_TRUE(meta_store) << main_rule;
  if(not meta_store) return names;
  auto rdf_session = rdf::create_rdf_session(factory.get_meta_graph());
  auto rete_session = create_rete_session(meta_store, rdf_session.get());
  EXPECT_EQ(rete_session->initialize(), 0);
  auto * rmgr = rdf_session->rmgr();
  auto line = rmgr->create_resource("ref:Line");
  auto code = rmgr->create_resource("ref:code");
  auto table = rmgr->create_resource("ref:table");
  auto name = rmgr->create_resource("ref:name");
  for(size_t i=0; i<codes.size(); i++) {
    auto s = rmgr->create_resource("l" + std::to_string(i));
    rdf_session->insert(s, rmgr->jets()->rdf__type, line);
    rdf_session->insert(s, code, rmgr->create_literal(codes[i]));
    rdf_session->insert(s, table, rmgr->create_resource("ref:CodeNames"));
  }
  EXPECT_EQ(rete_session->execute_rules(), 0) << main_rule;
  for(size_t i=0; i<codes.size(); i++) {
    auto itor = rdf_session->find(rmgr->create_resource("l" + std::to_string(i)), name, rdf::make_any());
    std::string n;
    if(not itor.is_end()) {
      auto const* v = boost::get<rdf::LString>(itor.get_object());
      if(v) n = v->data;
    }
    names.push_back(n);
  }
  return names;
}

TEST(LookupReferenceDbTest, AReferenceTableIsReadFromTheReferenceDatabase)
{
  Scratch s("lookup_reference_db");
  auto ref = s.dir / "reference.db";
  std::filesystem::copy_file("test_data/lookup_reference_db_reference.db", ref);
  // lookup.db does not exist: a table in the reference database never opens it
  auto lookup = s.dir / "lookup.db";
  EnvGuard env(ref.c_str());
  {
    ReteMetaStoreFactory factory;
    ASSERT_EQ(factory.load_database(kRefWorkspace, lookup.string()), 0);
    EXPECT_EQ(names_of(factory, kRefReader, {"C1", "C2", "C9"}),
      (std::vector<std::string>{"First code", "Second code", ""}));
    EXPECT_EQ(served_rows(factory, kRefReader, "ref:CodeNames", "C2"), 1);
    EXPECT_EQ(served_rows(factory, kRefReader, "ref:CodeNames", "C9"), 0);
  }
  EXPECT_FALSE(std::filesystem::exists(lookup)) << lookup << " was created";
  // nothing written beside the reference database: no journal, no lock file
  int files = 0;
  for(auto const& e: std::filesystem::directory_iterator(s.dir)) { (void)e; files++; }
  EXPECT_EQ(files, 1) << "files beside the reference database";
}

// A rule set whose rules name no reference table loads and runs when the reference
// database is absent; one whose rules name one does not load, its status is the
// open's error, a session on it is refused, and the file is not created. Until
// 2026-12-08 the load of the whole workspace failed.
TEST(LookupReferenceDbTest, OnlyARuleSetReadingAReferenceTableNeedsTheFile)
{
  Scratch s("lookup_reference_missing");
  auto ref = s.dir / "reference.db";
  EnvGuard env(ref.c_str());
  {
    ReteMetaStoreFactory factory;
    ASSERT_EQ(factory.load_database(kRefWorkspace, (s.dir / "lookup.db").string()), 0);
    EXPECT_EQ(factory.main_rule_status(kRefFree), 0);
    EXPECT_EQ(names_of(factory, kRefFree, {"C1"}), (std::vector<std::string>{"C1"}));

    EXPECT_EQ(factory.main_rule_status(kRefReader), SQLITE_CANTOPEN);
    EXPECT_FALSE(factory.get_rete_meta_store(kRefReader));
    // a lookup naming its table by a variable may read any table, so it needs the file
    EXPECT_EQ(factory.main_rule_status(kRefByVar), SQLITE_CANTOPEN);
    EXPECT_FALSE(factory.get_rete_meta_store(kRefByVar));
    EXPECT_EQ(factory.main_rule_status("jet_rules/ref/no_such.jr"), -1);

    // the table is not open for the rule set that loaded
    auto meta_store = factory.get_rete_meta_store(kRefFree);
    auto rdf_session = rdf::create_rdf_session(rdf::create_rdf_graph(factory.get_rmgr()));
    auto rete_session = create_rete_session(meta_store, rdf_session.get());
    rete_session->initialize();
    rdf::RdfAstType out;
    EXPECT_NE(meta_store->get_lookup_sql_helper()->lookup(rete_session.get(), "ref:CodeNames", "C1", &out), 0);
  }
  EXPECT_FALSE(std::filesystem::exists(ref)) << ref << " was created";
}

// A lookup naming its table by a variable opens every reference table
TEST(LookupReferenceDbTest, AVariableTableNameOpensEveryReferenceTable)
{
  Scratch s("lookup_reference_by_var");
  auto ref = s.dir / "reference.db";
  std::filesystem::copy_file("test_data/lookup_reference_db_reference.db", ref);
  EnvGuard env(ref.c_str());
  ReteMetaStoreFactory factory;
  ASSERT_EQ(factory.load_database(kRefWorkspace, (s.dir / "lookup.db").string()), 0);
  EXPECT_EQ(factory.main_rule_status(kRefByVar), 0);
  EXPECT_EQ(names_of(factory, kRefByVar, {"C2", "C9"}), (std::vector<std::string>{"Second code", ""}));
}

// The path load_database is given is read instead of JETS_REFERENCE_DB's
TEST(LookupReferenceDbTest, TheLoadsPathOverridesTheVariable)
{
  Scratch s("lookup_reference_path");
  auto ref = s.dir / "given.db";
  std::filesystem::copy_file("test_data/lookup_reference_db_reference.db", ref);
  EnvGuard env((s.dir / "absent.db").c_str());
  ReteMetaStoreFactory factory;
  ASSERT_EQ(factory.load_database(kRefWorkspace, (s.dir / "lookup.db").string(), ref.string()), 0);
  EXPECT_EQ(factory.main_rule_status(kRefReader), 0);
  EXPECT_EQ(names_of(factory, kRefReader, {"C1"}), (std::vector<std::string>{"First code"}));
  EXPECT_FALSE(std::filesystem::exists(s.dir / "absent.db"));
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
    EXPECT_EQ(served_rows(factory, "lookup_helper_test_workspace.jr", "acme:ProcedureLookup", "200"), 2);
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

// The operators by name, as a rule's expression reaches them: create_binary_expr is a
// protected member of the factory (see expr_operator_factory_test.cc).
struct OperatorFactory : public ReteMetaStoreFactory {
  using ReteMetaStoreFactory::create_binary_expr;
};

// A row multi_lookup serves is a blank node, and exist, exist_not and size_of take it as
// their subject in a session's rule. Until 2026-12-10 exist_not on such a row threw
// "Invalid arguments for exist_not: (bn(...), ...)" and the session failed; exist and
// size_of threw the same way.
TEST(LookupReferenceDbTest, ExistAndExistNotTakeAServedRow)
{
  Scratch s("lookup_reference_exist");
  auto ref = s.dir / "reference.db";
  std::filesystem::copy_file("test_data/lookup_reference_db_reference.db", ref);
  EnvGuard env(ref.c_str());
  ReteMetaStoreFactory factory;
  ASSERT_EQ(factory.load_database(kRefWorkspace, (s.dir / "lookup.db").string()), 0);
  auto meta_store = factory.get_rete_meta_store(kRefReader);
  ASSERT_TRUE(meta_store);
  // a session on the meta graph, as a pipeline runs one: the rule's resources resolve in it
  auto rdf_session = rdf::create_rdf_session(factory.get_meta_graph());
  auto rete_session = create_rete_session(meta_store, rdf_session.get());
  ASSERT_EQ(rete_session->initialize(), 0);
  auto * rmgr = rdf_session->rmgr();
  rdf::RdfAstType multi;
  ASSERT_EQ(meta_store->get_lookup_sql_helper()->multi_lookup(rete_session.get(), "ref:CodeNames", "C2", &multi), 0);
  auto itor = rdf_session->find(rmgr->create_resource("jets:ref:CodeNames:C2"),
    rmgr->jets()->jets__lookup_multi_rows, rdf::make_any());
  ASSERT_FALSE(itor.is_end());
  rdf::RdfAstType const row = *itor.get_object();
  ASSERT_EQ(row.which(), rdf::rdf_blank_node_t);

  OperatorFactory ops;
  auto vertex = create_node_vertex(nullptr, 0, 0, false, 10, {}, "", {});
  auto beta_row = create_beta_row(vertex.get(), 0);
  auto eval = [&](char const* op, char const* property) {
    auto expr = ops.create_binary_expr(0, create_expr_cst(row), op,
      create_expr_cst(rdf::RdfAstType(rdf::NamedResource(property))));
    return expr->eval(rete_session.get(), beta_row.get());
  };
  // NAME is a column of the table; ref:name is a property the row does not have
  EXPECT_EQ(eval("exist", "NAME"), rdf::RdfAstType(rdf::LInt32(1)));
  EXPECT_EQ(eval("exist_not", "NAME"), rdf::RdfAstType(rdf::LInt32(0)));
  EXPECT_EQ(eval("exist", "ref:name"), rdf::RdfAstType(rdf::LInt32(0)));
  EXPECT_EQ(eval("exist_not", "ref:name"), rdf::RdfAstType(rdf::LInt32(1)));
  EXPECT_EQ(eval("size_of", "NAME"), rdf::RdfAstType(rdf::LInt32(1)));
  // and the aggregates read its values (2026-12-11): earlier that day max_of and min_of
  // of a served row were null, and before that they threw and the session failed
  auto const name = rdf_session->get_object(itor.get_object(), rmgr->create_resource("NAME"));
  ASSERT_NE(name, nullptr);
  EXPECT_EQ(eval("max_of", "NAME"), *name);
  EXPECT_EQ(eval("min_of", "NAME"), *name);
  EXPECT_EQ(eval("max_of", "ref:name").which(), rdf::rdf_null_t);   // no value: null
}

}   // namespace
}   // namespace jets::rete
