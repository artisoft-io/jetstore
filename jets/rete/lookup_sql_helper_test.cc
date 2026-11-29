#include <cstddef>
#include <filesystem>
#include <iostream>
#include <string>
#include <memory>
#include <set>
#include <vector>

#include <sqlite3.h>
#include <unistd.h>

#include <gtest/gtest.h>

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/rete_meta_store_factory.h"
#include "../rete/lookup_sql_helper.h"
#include "../rete/expr_op_others.h"

namespace jets::rete {
namespace {
// What a lookup row of acme:ProcedureLookup carries: its four columns, and jets:row_id,
// which every lookup row has carried since 2026-10-11. LookupTest1 and LookupTest2
// predate it, so they failed on it, unseen: this file was left out of jets_test from
// 2023-06-09 to 2026-11-28.
std::set<std::string> const kRowPredicates = {
  "PROC_RID", "FROM_DATE", "EXCL", "EVENT_DURATION", "jets:row_id",
};

class LookupSqlHelperTest : public ::testing::Test {
 protected:
  LookupSqlHelperTest() : factory(), rdf_session(), rete_session() 
  {
    int res = factory.load_database("test_data/lookup_helper_test_workspace.db", "test_data/lookup_helper_test_data.db");
    EXPECT_EQ(res, 0);

    // Get the Rete Meta Store 
    meta_store = factory.get_rete_meta_store("lookup_helper_test_workspace.jr");  
    EXPECT_TRUE(meta_store);

    // Create the rdf_session and the rete_session and initialize them
    // Initialize the rete_session now that the rule base is ready
    this->rdf_session = rdf::create_rdf_session(rdf::create_rdf_graph(factory.get_rmgr()));
    this->rete_session = create_rete_session(meta_store, this->rdf_session.get());
    this->rete_session->initialize();

    // std::cout<<"Rete Session Initialize Completed!"<<std::endl;
  }

  ReteMetaStoreFactory factory;
  rdf::RDFSessionPtr rdf_session;
  ReteSessionPtr rete_session;
  ReteMetaStorePtr meta_store;
};

TEST_F(LookupSqlHelperTest, LookupTest1) {

  rdf::RdfAstType out;
  auto helper = meta_store->get_lookup_sql_helper();

  // Lookup
  EXPECT_EQ(helper->lookup(rete_session.get(), "acme:ProcedureLookup", "100", &out), 0);

  // std::cout<<"Lookup GOT: "<<rdf::get_name(&out)<<std::endl;

  // Verifying we pull stuff correctly from lookup table
  rdf::r_index s = rdf_session->rmgr()->create_resource("jets:acme:ProcedureLookup:100");
  std::set<std::string> predicates;
  auto itor = rdf_session->find(s, rdf::make_any(), rdf::make_any());
  while(not itor.is_end()) {
    auto predicate = rdf::get_name(itor.get_predicate());
    if(predicate == "PROC_RID") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("long"));
      EXPECT_EQ(boost::get<rdf::LInt64>(*itor.get_object()).data, 12345678901L);
    } else if(predicate == "FROM_DATE") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("date"));
    } else if(predicate == "EXCL") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("int"));
    } else if(predicate == "EVENT_DURATION") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("int"));
    } else if(predicate == "jets:row_id") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("int"));
    } else {
      FAIL() << "unexpected predicate " << predicate;
    }
    predicates.insert(predicate);
    itor.next();
  }
  EXPECT_EQ(predicates, kRowPredicates);
  EXPECT_EQ(helper->terminate(), 0);
}

TEST_F(LookupSqlHelperTest, LookupTest2) {

  rdf::RdfAstType out;
  auto helper = meta_store->get_lookup_sql_helper();

  // Lookup
  EXPECT_EQ(helper->lookup(rete_session.get(), "acme:ProcedureLookup", "100", &out), 0);

  // std::cout<<"Lookup GOT: "<<rdf::get_name(&out)<<std::endl;

  // Verifying we pull stuff correctly from lookup table
  rdf::r_index s = rdf_session->rmgr()->create_resource("jets:acme:ProcedureLookup:100");
  std::set<std::string> predicates;
  auto itor = rdf_session->find(s, rdf::make_any(), rdf::make_any());
  while(not itor.is_end()) {
    auto predicate = rdf::get_name(itor.get_predicate());
    if(predicate == "PROC_RID") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("long"));
      EXPECT_EQ(boost::get<rdf::LInt64>(*itor.get_object()).data, 12345678901L);
    } else if(predicate == "FROM_DATE") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("date"));
      EXPECT_EQ(boost::get<rdf::LDate>(*itor.get_object()).data, rdf::parse_date("01-04-2022"));
    } else if(predicate == "EXCL") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("int"));
      EXPECT_EQ(rdf::to_bool(*itor.get_object()), true);
    } else if(predicate == "EVENT_DURATION") {
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("int"));
      EXPECT_EQ(boost::get<rdf::LInt32>(*itor.get_object()).data, 100);
    } else if(predicate == "jets:row_id") {
      // the first row of lookup_helper_test_data.csv
      EXPECT_EQ(std::string(rdf::get_type_name(itor.get_object())), std::string("int"));
      EXPECT_EQ(boost::get<rdf::LInt32>(*itor.get_object()).data, 1);
    } else {
      FAIL() << "unexpected predicate " << predicate;
    }
    predicates.insert(predicate);
    itor.next();
  }
  EXPECT_EQ(predicates, kRowPredicates);
  EXPECT_EQ(helper->terminate(), 0);
}

// TEST_F(LookupSqlHelperTest, MultiLookupTest1) {

//   auto helper = meta_store->get_lookup_sql_helper();

//   rdf::RdfAstType out;

//   // Multi Lookup
//   EXPECT_EQ(helper->multi_lookup(rete_session.get(), "acme:ProcedureLookup", "200", &out), 0);

//   // std::cout<<"MULTI Lookup GOT: "<<rdf::get_name(&out)<<std::endl;

//   // Verifying we pull stuff correctly from lookup table
//   rdf::r_index s = rdf_session->rmgr()->create_resource("jets:acme:ProcedureLookup:200");
//   rdf::r_index p = rdf_session->rmgr()->create_resource("jets:lookup_multi_rows");
//   int row_count = 0;
//   auto itor = rdf_session->find(s, p, rdf::make_any());  
//   while(not itor.is_end()) {
//     auto jtor = rdf_session->find(itor.get_object(), rdf::make_any(), rdf::make_any());  
//     while(not jtor.is_end()) {
//       std::cout<<"   "<<jtor.as_triple()<<std::endl;
//       auto predicate = rdf::get_name(jtor.get_predicate());
//       if(predicate == "PROC_RID") {
//         EXPECT_EQ(std::string(rdf::get_type_name(jtor.get_object())), std::string("long"));
//         EXPECT_EQ(boost::get<rdf::LInt64>(*jtor.get_object()).data, 12345678901L);
//       } else if(predicate == "FROM_DATE") {
//         EXPECT_EQ(std::string(rdf::get_type_name(jtor.get_object())), std::string("date"));
//         EXPECT_EQ(boost::get<rdf::LDate>(*jtor.get_object()).data, rdf::parse_date("01-04-2022"));
//       } else if(predicate == "EXCL") {
//         EXPECT_EQ(std::string(rdf::get_type_name(jtor.get_object())), std::string("int"));
//       } else if(predicate == "EVENT_DURATION") {
//         EXPECT_EQ(std::string(rdf::get_type_name(jtor.get_object())), std::string("int"));
//         EXPECT_EQ(boost::get<rdf::LInt32>(*jtor.get_object()).data, 200);
//       } else {
//         FAIL();
//       }
//       ++row_count;
//       jtor.next();
//     }
//     itor.next();
//   }

//   EXPECT_EQ(row_count, 4*2);
//   EXPECT_EQ(helper->terminate(), 0);
// }

TEST_F(LookupSqlHelperTest, ToTypeOfTest1) {

  auto helper = meta_store->get_lookup_sql_helper();


  // Type Of Test
  EXPECT_EQ(helper->type_of(rete_session.get(), "claim_number"),         5);
  EXPECT_EQ(helper->type_of(rete_session.get(), "date_of_service"),      9);
  EXPECT_EQ(helper->type_of(rete_session.get(), "point_in_time"),        10);
  EXPECT_EQ(helper->type_of(rete_session.get(), "primary_diagnosis"),    8);
  EXPECT_EQ(helper->type_of(rete_session.get(), "secondary_diagnosis"),  8);
  EXPECT_EQ(helper->type_of(rete_session.get(), "count"),                3);
  EXPECT_EQ(helper->type_of(rete_session.get(), "size"),                 4);
  EXPECT_EQ(helper->type_of(rete_session.get(), "amount"),               7);
  EXPECT_EQ(helper->type_of(rete_session.get(), "timestamp"),            6);


  EXPECT_EQ(helper->terminate(), 0);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest2) {

  // to_type_of and cast_to, ToTypeOfVisitor (expr_op_others.h)

  // lhs is int 1 (value)
  rdf::RdfAstType lhs(rdf::LInt32(121));
  // rhs is type to cast to, text is 8
  rdf::RdfAstType rhs(rdf::LInt32(8));

  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  EXPECT_EQ(rdf::get_text(&out), "121");
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest3) {
  // lhs is value
  rdf::RdfAstType lhs;
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::LInt32(8));

  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  EXPECT_EQ(rdf::get_type(&out), 0);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest4) {
  // lhs is value
  rdf::RdfAstType lhs(rdf::LString("-123.45"));
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::LInt32(7)); // cast to double
  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  EXPECT_EQ(boost::get<rdf::LDouble>(out).data, -123.45);
  EXPECT_EQ(rdf::get_type(&out), 7);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest5) {
  // lhs is value
  rdf::RdfAstType lhs(rdf::LString("-123.45"));
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::LString("double")); // cast to double
  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  EXPECT_EQ(boost::get<rdf::LDouble>(out).data, -123.45);
  EXPECT_EQ(rdf::get_type(&out), 7);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest6) {
  // lhs is value
  rdf::RdfAstType lhs(rdf::LString("01/22/2022"));
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::LString("date")); 
  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  // std::cout<<"*** The Date is: "<<out<<std::endl;
  EXPECT_EQ(boost::get<rdf::LDate>(out).data, rdf::parse_date("01/22/2022"));
  EXPECT_EQ(rdf::get_type(&out), 9);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest61) {
  // lhs is value
  rdf::RdfAstType lhs(rdf::LString("01/22/2022"));
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::LInt32(9)); 
  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  // std::cout<<"*** The Date is: "<<out<<std::endl;
  EXPECT_EQ(boost::get<rdf::LDate>(out).data, rdf::parse_date("01/22/2022"));
  EXPECT_EQ(rdf::get_type(&out), 9);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest7) {
  // lhs is value
  rdf::RdfAstType lhs(rdf::LString("01/22/2022"));
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::NamedResource("date_of_service")); 
  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  // std::cout<<"*** The Date from Named Resource is: "<<out<<std::endl;
  EXPECT_EQ(boost::get<rdf::LDate>(out).data, rdf::parse_date("01/22/2022"));
  EXPECT_EQ(rdf::get_type(&out), 9);
}

TEST_F(LookupSqlHelperTest, ToTypeOfTest8) {
  // lhs is value
  rdf::RdfAstType lhs(rdf::LString("123"));
  // rhs is type to cast to, 
  rdf::RdfAstType rhs(rdf::NamedResource("count")); 
  rdf::RdfAstType out = boost::apply_visitor(ToTypeOfVisitor(this->rete_session.get(), nullptr), lhs, rhs);
  // std::cout<<"*** The count from Named Resource is: "<<out<<std::endl;
  EXPECT_EQ(boost::get<rdf::LInt32>(out).data, 123);
  EXPECT_EQ(rdf::get_type(&out), 3);
}

// to_type_of a data property of type date (2026-11-28): a datetime becomes its date, text
// that is not a date is null, and a property the workspace does not declare is no type,
// so null.
TEST_F(LookupSqlHelperTest, ToTypeOfADateProperty) {
  ToTypeOfVisitor to_type_of(this->rete_session.get(), nullptr);
  rdf::RdfAstType const property(rdf::NamedResource("date_of_service"));
  rdf::RdfAstType const dt(rdf::LDatetime(rdf::parse_datetime("2022-01-22T23:30:00")));
  rdf::RdfAstType out = boost::apply_visitor(to_type_of, dt, property);
  EXPECT_EQ(rdf::get_type(&out), rdf::rdf_literal_date_t);
  EXPECT_EQ(boost::get<rdf::LDate>(out).data, rdf::date(2022, 1, 22));

  rdf::RdfAstType const not_a_date(rdf::LString("not a date"));
  out = boost::apply_visitor(to_type_of, not_a_date, property);
  EXPECT_EQ(rdf::get_type(&out), rdf::rdf_null_t);

  rdf::RdfAstType const unknown(rdf::NamedResource("no_such_property"));
  out = boost::apply_visitor(to_type_of, dt, unknown);
  EXPECT_EQ(rdf::get_type(&out), rdf::rdf_null_t);
}

// type_of on a helper whose initialize failed or never ran: no type, -1, as a
// lookup on a table it cannot find is, where it dereferenced a null TypeOf until
// 2026-11-28. to_type_of reads -1 as no type, so null.
TEST(LookupSqlHelperNotInitialized, TypeOfIsNoType) {
  auto never = create_lookup_sql_helper("test_data/lookup_helper_test_workspace.db", "test_data/lookup_helper_test_data.db");
  EXPECT_EQ(never->type_of(nullptr, "date_of_service"), -1);
  rdf::RdfAstType out;
  EXPECT_EQ(never->lookup(nullptr, "acme:ProcedureLookup", "100", &out), -1);
  EXPECT_EQ(never->terminate(), 0);

  // a directory that does not exist, where no open, whatever its flags, creates the file
  auto failed = create_lookup_sql_helper("test_data/no_such_dir/workspace.db", "test_data/no_such_dir/lookup.db");
  auto rmgr = rdf::create_rmanager();
  EXPECT_NE(failed->initialize(rmgr.get()), 0);
  EXPECT_EQ(failed->type_of(nullptr, "date_of_service"), -1);
}

// A scratch copy of a fixture, named for this process, removed when it goes
struct ScratchCopy {
  ScratchCopy(std::string const& from, std::string const& name)
    : path(std::filesystem::temp_directory_path() /
        (name + "_" + std::to_string(getpid()) + ".db"))
  {
    std::filesystem::copy_file(from, path, std::filesystem::copy_options::overwrite_existing);
  }
  ~ScratchCopy() { std::filesystem::remove(path); }
  int exec(std::string const& sql) const
  {
    sqlite3 * db = nullptr;
    int err = sqlite3_open(path.c_str(), &db);
    if(err == SQLITE_OK) err = sqlite3_exec(db, sql.c_str(), nullptr, nullptr, nullptr);
    sqlite3_close(db);
    return err;
  }
  std::filesystem::path path;
};

// The object of (row, column), the column matched by name: the column resources
// belong to the meta store. Null when the row has no such column.
rdf::r_index column_of(rdf::RDFSession * rdf_session, rdf::r_index row, std::string const& column)
{
  for(auto itor = rdf_session->find(row, rdf::make_any(), rdf::make_any()); not itor.is_end(); itor.next()) {
    if(rdf::get_name(itor.get_predicate()) == column) return itor.get_object();
  }
  return nullptr;
}

// An integer lookup column gives a literal of its declared type, and null for a value
// outside that type's range, as a cast does (CastVisitor). A uint column gave an int
// literal and kept the low 32 bits of a larger value, as an int column did, and a
// negative value in a ulong column threw out of the lookup, which failed with -1.
TEST(LookupSqlHelperIntegerColumns, ALiteralOfTheColumnTypeOrNullOutOfRange) {
  // EVENT_DURATION is declared uint and PROC_RID ulong; EXCL stays bool, an int
  ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "lookup_uint_ws");
  ASSERT_EQ(ws.exec("UPDATE lookup_columns SET type = 'uint' WHERE name = 'EVENT_DURATION';"
    "UPDATE lookup_columns SET type = 'ulong' WHERE name = 'PROC_RID'"), SQLITE_OK);
  // key 100 is row 1, in range; key 200 is rows 2 and 3, out of range but row 3's EXCL
  ScratchCopy data("test_data/lookup_helper_test_data.db", "lookup_uint_data");
  ASSERT_EQ(data.exec(
    "UPDATE \"acme:ProcedureLookup\" SET \"EVENT_DURATION\" = 4000000000 WHERE _rowid_ = 1;"
    "UPDATE \"acme:ProcedureLookup\" SET \"EVENT_DURATION\" = -1, \"PROC_RID\" = -5, "
    "\"EXCL\" = 3000000000 WHERE _rowid_ = 2;"
    "UPDATE \"acme:ProcedureLookup\" SET \"EVENT_DURATION\" = 4294967296, "
    "\"PROC_RID\" = -9223372036854775807 - 1 WHERE _rowid_ = 3"), SQLITE_OK);

  ReteMetaStoreFactory factory;
  ASSERT_EQ(factory.load_database(ws.path.string(), data.path.string()), 0);
  auto meta_store = factory.get_rete_meta_store("lookup_helper_test_workspace.jr");
  ASSERT_TRUE(meta_store);
  auto rdf_session = rdf::create_rdf_session(rdf::create_rdf_graph(factory.get_rmgr()));
  auto rete_session = create_rete_session(meta_store, rdf_session.get());
  rete_session->initialize();
  auto helper = meta_store->get_lookup_sql_helper();
  auto * rmgr = rdf_session->rmgr();

  rdf::RdfAstType out;
  ASSERT_EQ(helper->lookup(rete_session.get(), "acme:ProcedureLookup", "100", &out), 0);
  auto row = rmgr->create_resource("jets:acme:ProcedureLookup:100");
  auto duration = column_of(rdf_session.get(), row, "EVENT_DURATION");
  ASSERT_TRUE(duration);
  ASSERT_EQ(duration->which(), rdf::rdf_literal_uint32_t);
  EXPECT_EQ(boost::get<rdf::LUInt32>(*duration).data, 4000000000u);
  auto rid = column_of(rdf_session.get(), row, "PROC_RID");
  ASSERT_TRUE(rid);
  ASSERT_EQ(rid->which(), rdf::rdf_literal_uint64_t);
  EXPECT_EQ(boost::get<rdf::LUInt64>(*rid).data, 12345678901u);
  auto excl = column_of(rdf_session.get(), row, "EXCL");
  ASSERT_TRUE(excl);
  ASSERT_EQ(excl->which(), rdf::rdf_literal_int32_t);
  EXPECT_EQ(boost::get<rdf::LInt32>(*excl).data, 1);

  // A column out of its type's range is null, and the lookup succeeds
  rdf::RdfAstType multi;
  ASSERT_EQ(helper->multi_lookup(rete_session.get(), "acme:ProcedureLookup", "200", &multi), 0);
  int rows = 0;
  auto itor = rdf_session->find(rmgr->create_resource("jets:acme:ProcedureLookup:200"),
    rmgr->jets()->jets__lookup_multi_rows, rdf::make_any());
  for(; not itor.is_end(); itor.next()) {
    auto mrow = itor.get_object();
    auto row_id = column_of(rdf_session.get(), mrow, "jets:row_id");
    ASSERT_TRUE(row_id);
    int n = boost::get<rdf::LInt32>(*row_id).data;
    SCOPED_TRACE("row " + std::to_string(n));
    rows++;
    auto d = column_of(rdf_session.get(), mrow, "EVENT_DURATION");
    ASSERT_TRUE(d);
    EXPECT_EQ(d->which(), rdf::rdf_null_t);
    auto r = column_of(rdf_session.get(), mrow, "PROC_RID");
    ASSERT_TRUE(r);
    EXPECT_EQ(r->which(), rdf::rdf_null_t);
    auto e = column_of(rdf_session.get(), mrow, "EXCL");
    ASSERT_TRUE(e);
    if(n == 2) {
      EXPECT_EQ(e->which(), rdf::rdf_null_t);
    } else {
      ASSERT_EQ(e->which(), rdf::rdf_literal_int32_t);
      EXPECT_EQ(boost::get<rdf::LInt32>(*e).data, 1);
    }
  }
  EXPECT_EQ(rows, 2);
  EXPECT_EQ(helper->terminate(), 0);
}

// A TypeOf that does not initialize fails the helper's initialize, and the helper keeps
// no TypeOf: its failure was ignored, so a TypeOf with no prepared statement was kept
// and type_of ran on it. A workspace db with no data_properties table is one such.
TEST(LookupSqlHelperInitialize, ATypeOfThatFailsFailsTheHelper) {
  ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "lookup_no_dp_ws");
  ASSERT_EQ(ws.exec("DROP TABLE data_properties"), SQLITE_OK);
  auto helper = create_lookup_sql_helper(ws.path.string(), "test_data/lookup_helper_test_data.db");
  auto rmgr = rdf::create_rmanager();
  EXPECT_NE(helper->initialize(rmgr.get()), 0);
  EXPECT_EQ(helper->type_of(nullptr, "date_of_service"), -1);
  EXPECT_EQ(helper->terminate(), 0);
}

// The workspace db is opened read-only, as the lookup db is: a missing file is an
// error and is not created. sqlite3_open's default flags created it empty, and the
// error came from the empty file's missing lookup_tables.
TEST(LookupSqlHelperInitialize, AMissingWorkspaceDbIsAnErrorAndIsNotCreated) {
  auto ws = std::filesystem::temp_directory_path() /
    ("lookup_missing_ws_" + std::to_string(getpid()) + ".db");
  std::filesystem::remove(ws);
  {
    auto helper = create_lookup_sql_helper(ws.string(), "test_data/lookup_helper_test_data.db");
    auto rmgr = rdf::create_rmanager();
    EXPECT_NE(helper->initialize(rmgr.get()), 0);
  }
  EXPECT_FALSE(std::filesystem::exists(ws)) << ws << " was created";
  std::filesystem::remove(ws);
}

// One helper on a workspace db whose lookup_tables fails while it is read: the first
// row is served, the second raises an SQL error (abs of the smallest integer overflows)
void run_one_failing_load(std::filesystem::path const& ws)
{
  auto helper = create_lookup_sql_helper(ws.string(), "test_data/lookup_helper_test_data.db");
  auto rmgr = rdf::create_rmanager();
  EXPECT_NE(helper->initialize(rmgr.get()), 0);
}

// load_lookup_table_info finalizes its statement when a row fails, as it does when the
// rows are done. It did not, and a statement left open keeps its connection from
// closing (sqlite3_close_v2 leaves it a zombie), so each such helper left the
// connection's memory behind. SQLite counts its own allocations, as in
// LookupDbOpenTest.AFactoryClosesWhatItOpened.
TEST(LookupSqlHelperInitialize, ALookupTablesErrorFinalizesItsStatement) {
  ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "lookup_lt_error_ws");
  ASSERT_EQ(ws.exec("ALTER TABLE lookup_tables RENAME TO lookup_tables_rows;"
    "INSERT INTO lookup_tables_rows (key, name, source_file_key) VALUES (1, 'second', 0);"
    "CREATE VIEW lookup_tables AS SELECT key, "
    "CASE WHEN key = 1 THEN abs(-9223372036854775807 - key) ELSE name END AS name "
    "FROM lookup_tables_rows ORDER BY key"), SQLITE_OK);
  run_one_failing_load(ws.path);   // SQLite's own first-use allocations
  sqlite3_int64 before = 0, peak = 0;
  // the last argument resets the high-water mark to the current use
  ASSERT_EQ(sqlite3_status64(SQLITE_STATUS_MEMORY_USED, &before, &peak, 1), SQLITE_OK);
  for(int i = 0; i < 3; i++) run_one_failing_load(ws.path);
  sqlite3_int64 after = 0;
  ASSERT_EQ(sqlite3_status64(SQLITE_STATUS_MEMORY_USED, &after, &peak, 0), SQLITE_OK);
  ASSERT_GT(peak, before) << "SQLite does not count its memory in this build";
  EXPECT_EQ(after, before) << "three helpers left " << (after - before) << " bytes of SQLite memory";
}


// run_count_statement finalizes its statement on every path. It did not when the step
// gave no row or failed, so the connection kept an open statement: sqlite3_close
// refuses such a connection, and sqlite3_close_v2 leaves it a zombie with its memory.
TEST(RunCountStatement, FinalizesItsStatementOnEveryPath) {
  sqlite3 * db = nullptr;
  ASSERT_EQ(sqlite3_open_v2(":memory:", &db, SQLITE_OPEN_READWRITE, nullptr), SQLITE_OK);
  EXPECT_EQ(run_count_statement(db, "SELECT 7"), 7);
  EXPECT_EQ(sqlite3_next_stmt(db, nullptr), nullptr) << "a row";
  EXPECT_EQ(run_count_statement(db, "SELECT 1 WHERE 0"), -1);
  EXPECT_EQ(sqlite3_next_stmt(db, nullptr), nullptr) << "no row";
  // abs of the smallest integer overflows: the step fails
  EXPECT_EQ(run_count_statement(db, "SELECT abs(-9223372036854775807 - 1)"), -1);
  EXPECT_EQ(sqlite3_next_stmt(db, nullptr), nullptr) << "a failed step";
  EXPECT_EQ(run_count_statement(db, "SELECT no_such_column"), -1);
  EXPECT_EQ(sqlite3_close(db), SQLITE_OK);
}

// The same through the helper: a lookup table whose __key__ bounds cannot be read
// fails the helper, and leaves none of SQLite's memory behind, as in
// LookupSqlHelperInitialize.ALookupTablesErrorFinalizesItsStatement.
TEST(LookupSqlHelperInitialize, ALookupKeyBoundErrorFinalizesItsStatement) {
  ScratchCopy data("test_data/lookup_helper_test_data.db", "lookup_bound_error_data");
  ASSERT_EQ(data.exec("ALTER TABLE \"acme:ProcedureLookup\" RENAME TO lookup_rows;"
    "CREATE VIEW \"acme:ProcedureLookup\" AS SELECT abs(-9223372036854775807 - 1 + 0 * __key__) AS __key__, "
    "\"jets:key\", \"EVENT_DURATION\", \"EXCL\", \"FROM_DATE\", \"PROC_RID\" FROM lookup_rows"), SQLITE_OK);
  auto one = [&data]() {
    auto helper = create_lookup_sql_helper("test_data/lookup_helper_test_workspace.db", data.path.string());
    auto rmgr = rdf::create_rmanager();
    EXPECT_NE(helper->initialize(rmgr.get()), 0);
  };
  one();   // SQLite's own first-use allocations
  sqlite3_int64 before = 0, peak = 0;
  ASSERT_EQ(sqlite3_status64(SQLITE_STATUS_MEMORY_USED, &before, &peak, 1), SQLITE_OK);
  for(int i = 0; i < 3; i++) one();
  sqlite3_int64 after = 0;
  ASSERT_EQ(sqlite3_status64(SQLITE_STATUS_MEMORY_USED, &after, &peak, 0), SQLITE_OK);
  ASSERT_GT(peak, before) << "SQLite does not count its memory in this build";
  EXPECT_EQ(after, before) << "three helpers left " << (after - before) << " bytes of SQLite memory";
}

// A workspace db column read as text that is NULL makes the engine build fail with an
// error naming the row: each was a std::string or a string_view built from a null
// pointer, so the build threw or crashed. The compiler writes none of them NULL; the
// copy below drops the table's NOT NULL (CREATE TABLE AS keeps no constraint) to make one.
TEST(WorkspaceDbNullColumn, IsAnErrorNotAThrow) {
  auto unconstrained = [](std::string const& table, std::string const& update) {
    return "CREATE TABLE t_copy AS SELECT * FROM " + table + "; DROP TABLE " + table +
      "; ALTER TABLE t_copy RENAME TO " + table + "; " + update;
  };
  struct Case { std::string name; std::string sql; };
  std::vector<Case> const cases = {
    {"lookup_tables.name", unconstrained("lookup_tables", "UPDATE lookup_tables SET name = NULL")},
    {"lookup_columns.name", unconstrained("lookup_columns",
      "UPDATE lookup_columns SET name = NULL WHERE name = 'EXCL'")},
    {"lookup_columns.type", unconstrained("lookup_columns",
      "UPDATE lookup_columns SET type = NULL WHERE name = 'EXCL'")},
    {"workspace_control.source_file_name",
      "UPDATE workspace_control SET source_file_name = NULL WHERE is_main = 1"},
    {"resources.type", unconstrained("resources",
      "UPDATE resources SET type = NULL WHERE key = (SELECT min(key) FROM resources WHERE type = 'resource')")},
    {"resources.is_binded", "UPDATE resources SET is_binded = NULL WHERE type = 'var'"},
    {"rete_nodes.type", unconstrained("rete_nodes",
      "UPDATE rete_nodes SET type = NULL WHERE type = 'consequent'")},
    {"beta_row_config.id", "UPDATE beta_row_config SET id = NULL"},
  };
  for(auto const& c: cases) {
    SCOPED_TRACE(c.name);
    ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "ws_null_column");
    ASSERT_EQ(ws.exec(c.sql), SQLITE_OK);
    ReteMetaStoreFactory factory;
    int res = 0;
    EXPECT_NO_THROW(res = factory.load_database(ws.path.string(), "test_data/lookup_helper_test_data.db"));
    EXPECT_NE(res, 0);
  }
}

// A data property with no type has no type, -1, as an unknown one: it was a
// string_view built from a null pointer, read when a rule asks a property's type.
TEST(WorkspaceDbNullColumn, ADataPropertyWithNoTypeHasNoType) {
  ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "ws_null_dp_type");
  ASSERT_EQ(ws.exec("CREATE TABLE t_copy AS SELECT * FROM data_properties; DROP TABLE data_properties; "
    "ALTER TABLE t_copy RENAME TO data_properties; "
    "UPDATE data_properties SET type = NULL WHERE name = 'claim_number'"), SQLITE_OK);
  auto helper = create_lookup_sql_helper(ws.path.string(), "test_data/lookup_helper_test_data.db");
  auto rmgr = rdf::create_rmanager();
  ASSERT_EQ(helper->initialize(rmgr.get()), 0);
  EXPECT_EQ(helper->type_of(nullptr, "claim_number"), -1);
  EXPECT_EQ(helper->type_of(nullptr, "date_of_service"), rdf::rdf_literal_date_t);
  EXPECT_EQ(helper->terminate(), 0);
}

// The factory opens the workspace db read-only, as the lookup helper does: a missing
// file is an error that names it (the existence check before the open has always
// refused it) and nothing is created.
TEST(ReteMetaStoreFactoryLoad, AMissingWorkspaceDbIsAnErrorAndIsNotCreated) {
  auto ws = std::filesystem::temp_directory_path() /
    ("factory_missing_ws_" + std::to_string(getpid()) + ".db");
  std::filesystem::remove(ws);
  {
    ReteMetaStoreFactory factory;
    EXPECT_NE(factory.load_database(ws.string(), "test_data/lookup_helper_test_data.db"), 0);
  }
  EXPECT_FALSE(std::filesystem::exists(ws)) << ws << " was created";
  std::filesystem::remove(ws);
}

// Keeps the text of every ERROR logged while it lives
struct ErrorLog : google::LogSink {
  ErrorLog() { google::AddLogSink(this); }
  ~ErrorLog() override { google::RemoveLogSink(this); }
  void send(google::LogSeverity severity, const char*, const char*, int,
            const google::LogMessageTime&, const char* message, size_t message_len) override
  {
    if(severity == google::GLOG_ERROR) text.append(message, message_len).append("\n");
  }
  std::string text;
};

// A malformed expression fails the build with an error that names its key and what
// is wrong: create_expr returned -1 or a SQLite code with no log, so the error
// named only the vertex. The compiler writes none of these. A copy of a compiled
// workspace db is given a filter on its vertex 1, expression 4, the binary
// expression (2 and 3), 2 being (0 or 1), and each case edits it.
TEST(ReteMetaStoreFactoryLoad, AMalformedExpressionIsAnErrorNamingItsKey) {
  std::string const filter =
    "INSERT INTO expressions (key, type, arg0_key, arg1_key, op, source_file_key) VALUES "
    "(0, 'resource', 0, NULL, NULL, 1), (1, 'resource', 1, NULL, NULL, 1), "
    "(2, 'binary', 0, 1, 'or', 1), (3, 'resource', 2, NULL, NULL, 1), "
    "(4, 'binary', 2, 3, 'and', 1); "
    "UPDATE rete_nodes SET filter_expr_key = 4 WHERE vertex = 1 AND type = 'antecedent'; ";
  struct Case { std::string sql; std::string logged; };
  std::vector<Case> const cases = {
    {"UPDATE expressions SET op = NULL WHERE key = 4",
      "expression key 4: binary expression with no operator"},
    {"UPDATE expressions SET arg1_key = NULL WHERE key = 4",
      "expression key 4: binary expression 'and' with no left or right argument"},
    {"UPDATE expressions SET arg0_key = NULL WHERE key = 0",
      "expression key 0: resource expression with no resource key"},
    {"UPDATE expressions SET arg0_key = 9999 WHERE key = 3",
      "expression key 3: resource expression whose key 9999 is neither a resource nor a variable"},
    {"UPDATE expressions SET type = 'function' WHERE key = 2",
      "expression key 2: an expression of type 'function' is not supported"},
    {"UPDATE expressions SET type = 'other' WHERE key = 2",
      "expression key 2: unknown expression type 'other'"},
    {"UPDATE expressions SET type = 'unary', op = NULL WHERE key = 2",
      "expression key 2: unary expression with no operator"},
    {"UPDATE expressions SET type = 'unary', arg0_key = NULL WHERE key = 2",
      "expression key 2: unary expression 'or' with no argument"},
    {"DELETE FROM expressions WHERE key = 1",
      "expression key 1: no row in the expressions table"},
  };
  {
    // The unedited copy loads, so each failure below is its case's
    ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "ws_expr_ok");
    ASSERT_EQ(ws.exec(filter), SQLITE_OK);
    ReteMetaStoreFactory factory;
    ASSERT_EQ(factory.load_database(ws.path.string(), "test_data/lookup_helper_test_data.db"), 0);
  }
  for(auto const& c: cases) {
    SCOPED_TRACE(c.sql);
    ScratchCopy ws("test_data/lookup_helper_test_workspace.db", "ws_bad_expr");
    ASSERT_EQ(ws.exec(filter + c.sql), SQLITE_OK);
    ErrorLog log;
    ReteMetaStoreFactory factory;
    int res = 0;
    EXPECT_NO_THROW(res = factory.load_database(ws.path.string(), "test_data/lookup_helper_test_data.db"));
    EXPECT_NE(res, 0);
    EXPECT_NE(log.text.find(c.logged), std::string::npos) << log.text;
    EXPECT_NE(log.text.find("filter expression key 4 of vertex 1"), std::string::npos) << log.text;
  }
}

}   // namespace
}   // namespace jets::rete
