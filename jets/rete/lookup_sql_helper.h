#ifndef JETS_RETE_LOOKUP_SQL_HELPER_H
#define JETS_RETE_LOOKUP_SQL_HELPER_H

#include <cctype>
#include <cstdlib>
#include <cstdint>
#include <type_traits>
#include <iostream>
#include <sstream>
#include <algorithm>
#include <string>
#include <string_view>
#include <memory>
#include <utility>
#include <mutex>
#include <list>
#include <vector>
#include <unordered_map>
#include <random>

#include "sqlite3.h"

#include "../rdf/rdf_types.h"
#include "../rete/rete_err.h"
#include "../rete/beta_row.h"

// This file contains helper class to lookup multi_lookup operators
// SQLite callback for lookup column info
static int lookup_column_cb(void *data, int argc, char **argv, char **azColName);

namespace jets::rete {
class ReteSession;

using RDFTTYPE = rdf::RdfAstType;

// Utility Classes & Functions
// --------------------------------------------------------------------------------------
inline 
std::string to_table_name(std::string const& resource_name)
{
  // std::string str;
  // str.reserve(resource_name.size()+5);
  // for(auto c: resource_name) {
  //   if(c == ':') str.append("__");
  //   else str.push_back(c);
  // }
  // boost::to_lower(str);
  // return str;
  return resource_name;
}

// sql_ident quotes name as an SQL identifier: in double quotes, with an embedded
// double quote doubled. It is the reader's half of the packager's sqliteIdent
// (jets/workspace/lookup_tables.go), which writes lookup.db's table and column
// names this way. The reader used to write '"' + name + '"', which is the same
// text for a name without a double quote, so every statement it builds for such
// a name is unchanged; a name with one was packaged correctly and then failed to
// read. A backslash is an ordinary character inside an SQL identifier.
inline
std::string sql_ident(std::string_view name)
{
  std::string out;
  out.reserve(name.size() + 2);
  out.push_back('"');
  for(char c: name) {
    if(c == '"') out.push_back('"');
    out.push_back(c);
  }
  out.push_back('"');
  return out;
}

// lookup_key_bound_sql is the statement reading one bound of a lookup table's
// __key__, aggregate being MIN or MAX.
inline
std::string lookup_key_bound_sql(std::string_view aggregate, std::string_view table_name)
{
  std::string sql("SELECT ");
  sql.append(aggregate).append("(__key__) FROM ").append(sql_ident(table_name));
  return sql;
}

// lookup_select_sql is the start of the statements serving a lookup row, up to
// and including WHERE: the columns in order, then the row's _rowid_, which
// lookup_internal_c reads after them as jets:row_id.
inline
std::string lookup_select_sql(std::string_view table_name, std::vector<std::string> const& column_names)
{
  std::string sql("SELECT ");
  for(auto const& name: column_names) {
    sql.append(sql_ident(name)).append(", ");
  }
  sql.append("_rowid_ FROM ").append(sql_ident(table_name)).append(" WHERE ");
  return sql;
}

inline
int run_count_statement( sqlite3 * db, std::string sql )
{
  sqlite3_stmt* stmt;
  int res = sqlite3_prepare_v2( db, sql.data(), -1, &stmt, 0 );
  if ( res != SQLITE_OK )
    return -1;

  // finalized on every path, no row and a failed step included (since 2026-11-28): a
  // statement left open keeps its connection from closing, and its memory with it
  res = sqlite3_step( stmt );
  int count = res == SQLITE_ROW ? sqlite3_column_int( stmt, 0 ) : -1;
  sqlite3_finalize( stmt );
  return count;
}


// The reference database: the rows of the lookup tables a workspace declares with
// $database = "reference" (lookup_tables.db_name = 'reference' in the workspace db).
// It is a file of the image, built by the image build's compile
// (jets/workspace/reference_db.go), read in place, read-only and immutable.
// JETS_REFERENCE_DB overrides its path; the default and the variable are
// jets/referencedb's (Go), which the compile and a pipeline's sqlite_lookup use.
// ------------------------------------------------------------------------------------
inline constexpr char const* kReferenceDbName = "reference";
inline constexpr char const* kReferenceDbEnvVar = "JETS_REFERENCE_DB";
inline constexpr char const* kReferenceDbDefaultPath = "/jets_reference/reference.db";

inline
std::string reference_db_path()
{
  char const* p = std::getenv(kReferenceDbEnvVar);
  if(p and *p) return std::string(p);
  return std::string(kReferenceDbDefaultPath);
}

// The SQLite URI opening path read-only and immutable: no lock is taken and no
// journal looked for, which a file on a read-only image layer needs. As
// referencedb.URI writes it: '%', '?' and '#' percent-encoded.
inline
std::string immutable_db_uri(std::string_view path)
{
  std::string uri("file:");
  for(char c: path) {
    switch(c) {
    case '%': uri.append("%25"); break;
    case '?': uri.append("%3f"); break;
    case '#': uri.append("%23"); break;
    default: uri.push_back(c);
    }
  }
  uri.append("?mode=ro&immutable=1");
  return uri;
}

// Where a lookup table's rows are: the path sqlite3_open_v2 is given, and its flags.
// lookup.db is opened by path, read-only; the reference database by its immutable URI.
struct LookupDbLocation {
  std::string path;
  int flags{SQLITE_OPEN_READONLY};
  // what an error names: the file's path, not the URI
  std::string display;
};

inline
LookupDbLocation lookup_db_location(std::string_view path)
{
  return {std::string(path), SQLITE_OPEN_READONLY, std::string(path)};
}

inline
LookupDbLocation reference_db_location(std::string_view path)
{
  return {immutable_db_uri(path), SQLITE_OPEN_READONLY | SQLITE_OPEN_URI, std::string(path)};
}

// DBConnectionPool - Manage a connection pool with 2 compiled statements, stmt1 & stmt2
// ------------------------------------------------------------------------------------
struct DBConnection {
  sqlite3 *     db{nullptr};
  sqlite3_stmt* stmt1{nullptr};
  sqlite3_stmt* stmt2{nullptr};
};
using LCPool = std::list<DBConnection>;

class DBConnectionPool {
 public:
  explicit
  DBConnectionPool(std::string_view db_path, int open_flags = SQLITE_OPEN_READONLY)
    : db_path_(db_path),
    open_flags_(open_flags),
    sql1_(),
    sql2_(),
    mutex_(),
    pool_()
  {}

  // The pool closes its connections when it goes, so a lookup table or a TypeOf
  // whose owner never calls terminate() leaks none
  ~DBConnectionPool()
  {
    this->terminate();
  }

  DBConnectionPool(DBConnectionPool const&) = delete;
  DBConnectionPool & operator=(DBConnectionPool const&) = delete;

  int initialize(std::string sql1, std::string sql2)
  {
    if(not sql1.empty()) {
      this->sql1_ = std::move(sql1);
    }
    if(not sql2.empty()) {
      this->sql2_ = std::move(sql2);
    }
    VLOG(20) << "Lookup Connection Pool initialize with statements " << this->sql1_
      <<(this->sql2_.empty()?"":" and ") << this->sql2_ ;
    return 0;
  }

  size_t size()const
  {
    return this->pool_.size();
  }

  DBConnection get_connection()
  {
    std::lock_guard<std::mutex> lock(mutex_);
    if(this->pool_.empty()) {
      // setup a new connection
      DBConnection lc;
      lc.stmt1 = nullptr;
      lc.stmt2 = nullptr;
      // Read-only: every statement of a pool is a SELECT, and a missing file is
      // an error rather than an empty database created in its place
      // (a pool on the reference database adds SQLITE_OPEN_URI, for its immutable URI)
      int err = sqlite3_open_v2(this->db_path_.c_str(), &lc.db, this->open_flags_, nullptr);
      if( err ) {
        LOG(ERROR) << "DBConnection::get_connection: ERROR: Can't open database: '" <<
          this->db_path_<<"' as db_path, error:" << sqlite3_errmsg(lc.db);
        close_connection(lc);
        return {};
      }
      if(not this->sql1_.empty()) {
        err = sqlite3_prepare_v2( lc.db, this->sql1_.c_str(), -1, &lc.stmt1, 0 );
        if ( err != SQLITE_OK ) {
          LOG(ERROR) << "DBConnection::get_connection: ERROR: Can't prepare sql1: " << this->sql1_;
          close_connection(lc);
          return {};
        }
      }
      if(not this->sql2_.empty()) {
        err = sqlite3_prepare_v2( lc.db, this->sql2_.c_str(), -1, &lc.stmt2, 0 );
        if ( err != SQLITE_OK ) {
          LOG(ERROR) << "DBConnection::get_connection: ERROR: Can't prepare sql2: " << this->sql2_;
          close_connection(lc);
          return {};
        }
      }
      return lc;
    }
    auto lc = this->pool_.front();
    this->pool_.pop_front();
    return lc;
  }

  // A connection that failed to open (no db) is not pooled
  void put_connection(DBConnection lc)
  {
    if(not lc.db) return;
    std::lock_guard<std::mutex> lock(mutex_);
    this->pool_.push_back(std::move(lc));
  }

  // close connection pool; the pool is empty afterwards, so a second call closes nothing
  int terminate()
  {
    std::lock_guard<std::mutex> lock(mutex_);
    int err = 0;
    VLOG(20)<<"DB Pool Terminate called, pool size is "<<this->pool_.size()<<" for statement "<<this->sql1_<<std::endl;
    for(auto & info: this->pool_) {
      int xerr = close_connection(info);
      if ( xerr != SQLITE_OK ) {
        err = xerr;
        LOG(ERROR) << "LookupTable::terminate: ERROR while closing rete_db connection, code: "<<err;
      }
    }
    this->pool_.clear();
    return err;
  }

 private:
  static int close_connection(DBConnection & lc)
  {
    if(lc.stmt1) sqlite3_finalize( lc.stmt1 );
    if(lc.stmt2) sqlite3_finalize( lc.stmt2 );
    lc.stmt1 = nullptr;
    lc.stmt2 = nullptr;
    // sqlite3_open_v2 gives a handle even when it fails, and it must be closed
    int err = lc.db ? sqlite3_close_v2( lc.db ) : SQLITE_OK;
    lc.db = nullptr;
    return err;
  }

  std::string         db_path_;
  int                 open_flags_;
  std::string         sql1_;
  std::string         sql2_;
  mutable std::mutex  mutex_;
  LCPool              pool_;
};

/////////////////////////////////////////////////////////////////////////////////////////
class LookupTable;
using LookupTablePtr = std::shared_ptr<LookupTable>;

// LookupTable - Component for each lookup table
// ------------------------------------------------------------------------------------
class LookupTable {
 public:
  using ColumnInfo = std::pair<rdf::r_index, int>; // column name as resource, range type (which code)
  using LookupInfoV = std::vector<ColumnInfo>;
  LookupTable(rdf::RManager * rmgr, int lookup_key, std::string_view lookup_name, std::string_view lookup_db_path)
    : LookupTable(rmgr, lookup_key, lookup_name, lookup_db_location(lookup_db_path))
  {}

  // A table whose rows are in the database at location: lookup.db, or the
  // reference database (reference_db_location)
  LookupTable(rdf::RManager * rmgr, int lookup_key, std::string_view lookup_name, LookupDbLocation const& location)
    : rmgr_(rmgr),
    lookup_key_(lookup_key),
    lookup_name_(lookup_name),
    cache_uri_(nullptr),
    subject_prefix_("jets:"),
    subject_rand_prefix_("jets:rand:"),
    db_pool_(location.path, location.flags),
    columns_(),
    min_key_(0),
    max_key_(0),
    rand_eng_(),
    uniform_dist_()
  {
    this->cache_uri_ = this->rmgr_->create_resource(this->lookup_name_);
    this->subject_prefix_.append(this->lookup_name_).push_back(':');
    this->subject_rand_prefix_.append(this->lookup_name_).push_back(':');
  }

  int initialize(sqlite3 * workspace_db, sqlite3 * lookup_db)
  {
    if(not this->rmgr_ or not workspace_db) {
      LOG(ERROR) << "LookupTable::initialize: ERROR: Arguments rmgr and workspace_db are required";
      return -1;
    }
    int err = 0;
    char * err_msg = 0;
    auto lookup_table_name = to_table_name(this->lookup_name_);
    // Get the columns info
    std::string sql = "SELECT name, type, as_array from lookup_columns WHERE lookup_table_key = ";
    sql += std::to_string(this->lookup_key_);
    err = sqlite3_exec(workspace_db, sql.c_str(), ::lookup_column_cb, (void*)this, &err_msg);
    if( err != SQLITE_OK ) {
      LOG(ERROR) << "LookupTable::initialize: SQL error while reading column details: " << err_msg;
      sqlite3_free(err_msg);
      return err;
    }

    // Get the range of __key__ for the random lookups. Both bounds are read
    // rather than assuming a base: the Go packager numbers __key__ from 1, and
    // lookup.db files built by the earlier packager number it from 0. An empty
    // table reads as [0, 0], whose one draw finds no row and gives Null.
    this->min_key_ = run_count_statement(lookup_db, lookup_key_bound_sql("MIN", lookup_table_name));
    this->max_key_ = run_count_statement(lookup_db, lookup_key_bound_sql("MAX", lookup_table_name));
    if(this->min_key_ < 0 or this->max_key_ < 0) {
      LOG(ERROR) << "LookupTable::initialize: ERROR while getting last key of lookup table "<<lookup_table_name;
      return -1;
    }
    VLOG(30)<<"Lookup table "<<this->lookup_name_<<" __key__ is in ["<<this->min_key_<<", "<<this->max_key_<<"]"<<std::endl;

    // Prepare for random lookup: both bounds are included
    this->uniform_dist_ = std::uniform_int_distribution<int>(this->min_key_, this->max_key_);

    // Create statement and cnx pool
    std::vector<std::string> column_names;
    column_names.reserve(this->columns_.size());
    for(auto const& colinfo: this->columns_) {
      column_names.push_back(rdf::get_name(colinfo.first));
    }
    auto str = lookup_select_sql(lookup_table_name, column_names);
    err = this->db_pool_.initialize(str+"\"jets:key\" = ?", str+"__key__ = ?");
    if(err) {
      LOG(ERROR) << "LookupTable::initialize: ERROR while initializing DBConnectionPool";
      return err;
    }
    auto lc = this->db_pool_.get_connection();
    if(not lc.db or (not lc.stmt1 and not lc.stmt2)) {
      LOG(ERROR) << "LookupTable::initialize: ERROR while initializing first connection in DBConnectionPool";
      return -100;
    }
    this->db_pool_.put_connection(lc);
    LOG(INFO) << "LookupTable '" << this->lookup_name_ <<"' initialized";
    return 0;
  }

  // close connection pool
  inline
  int terminate()
  {
    return this->db_pool_.terminate();
  }

  inline
  int lookup(ReteSession * rete_session, std::string const& key, RDFTTYPE * out)
  {
    return this->lookup_internal(rete_session, false, key, out);
  }

  inline
  int lookup_rand(ReteSession * rete_session, RDFTTYPE * out)
  {
    return this->lookup_internal_rand(rete_session, false, out);
  }

  inline
  int multi_lookup(ReteSession * rete_session, std::string const& key, RDFTTYPE * out)
  {
    return this->lookup_internal(rete_session, true, key, out);
  }

  inline
  int multi_lookup_rand(ReteSession * rete_session, RDFTTYPE * out)
  {
    return this->lookup_internal_rand(rete_session, true, out);
  }

  inline
  int lookup_column_cb(int argc, char **argv, char **colnm)
  {
    // name             0  STRING NOT NULL,
    // type             1  STRING NOT NULL,
    // as_array         2  BOOL, (not implemented)
    // A column with no name or no type is an error naming the table, which aborts
    // the read (sqlite3_exec stops on a non-zero return): both were read from a null
    // pointer.
    if(argc < 2 or not argv[0] or not argv[1]) {
      LOG(ERROR) << "LookupTable::initialize: ERROR a column of lookup table " << this->lookup_name_ <<
        " has no " << (argc < 1 or not argv[0] ? "name" : "type");
      return 1;
    }
    this->columns_.push_back({this->rmgr_->create_resource(argv[0]), rdf::type_name2which(argv[1])});
    return 0;
  }

 protected:

  int lookup_internal(ReteSession * rete_session, bool is_multi, std::string const& key, RDFTTYPE * out);
  int lookup_internal_rand(ReteSession * rete_session, bool is_multi, RDFTTYPE * out);
  int lookup_internal_c(ReteSession * rete_session, bool is_multi, rdf::r_index subject, std::string const& key, sqlite3_stmt* stmt, RDFTTYPE * out);

 private:

  rdf::RManager *                    rmgr_;
  int                                lookup_key_;
  std::string                        lookup_name_;
  rdf::r_index                       cache_uri_;
  std::string                        subject_prefix_;
  std::string                        subject_rand_prefix_;
  DBConnectionPool                   db_pool_;
  LookupInfoV                        columns_;
  int                                min_key_;
  int                                max_key_;
  std::default_random_engine         rand_eng_;
  std::uniform_int_distribution<int> uniform_dist_;
};

inline LookupTablePtr 
create_lookup_table(rdf::RManager * rmgr, int lookup_key, std::string_view lookup_name, std::string_view lookup_db_path)
{
  return std::make_shared<LookupTable>(rmgr, lookup_key, lookup_name, lookup_db_path);
}

inline LookupTablePtr 
create_lookup_table(rdf::RManager * rmgr, int lookup_key, std::string_view lookup_name, LookupDbLocation const& location)
{
  return std::make_shared<LookupTable>(rmgr, lookup_key, lookup_name, location);
}

// //////////////////////////////////////////////////////////////////////////////////////
// TypeOf - Get domain property range's type for casting purpose, used by ToTypeOfVisitor
// ------------------------------------------------------------------------------------
/////////////////////////////////////////////////////////////////////////////////////////
class TypeOf;
using TypeOfPtr = std::shared_ptr<TypeOf>;

class TypeOf {
 public:
  TypeOf(std::string_view workspace_db_path)
    : db_pool_(workspace_db_path)
  {
  }

  int initialize(sqlite3 * )
  {
    // Create statement and cnx pool
    this->db_pool_.initialize("SELECT type, as_array FROM data_properties WHERE name = ?", "");

    // setup the first connection to make sure we can open it
    auto lc = this->db_pool_.get_connection();
    if(not lc.db or not lc.stmt1) return -100;
    this->db_pool_.put_connection(lc);
    return 0;
  }

  // close connection pool
  int terminate()
  {
    return this->db_pool_.terminate();
  }

  // return rdf_ast_which_order as rdf type or -1 if error
  int type_of(ReteSession *, std::string const& data_property)
  {
    // Get the db connection and bind it to the key
    // Every return gives the connection back. An unknown data property kept it,
    // so each such call opened a connection that nothing closed.
    auto lc = this->db_pool_.get_connection();
    int err = sqlite3_reset(lc.stmt1);
    if( err != SQLITE_OK ) {
      this->db_pool_.put_connection(lc);
      return -100;
    }

    err = sqlite3_bind_text(lc.stmt1, 1, data_property.c_str(), data_property.size(), nullptr);
    if( err != SQLITE_OK ) {
      this->db_pool_.put_connection(lc);
      return -1;
    }

    err = sqlite3_step( lc.stmt1 );
    if ( err != SQLITE_ROW ) {
      LOG(ERROR)<<"TypeOf::type_of: ERROR Unknown Data Property: "<<data_property;
      this->db_pool_.put_connection(lc);
      return -1;
    }

    // a property with no type has none, as an unknown property: it was read from a null pointer
    char const* type_name = (char const*)sqlite3_column_text(lc.stmt1, 0);
    if(not type_name) {
      LOG(ERROR)<<"TypeOf::type_of: ERROR Data Property with no type: "<<data_property;
      this->db_pool_.put_connection(lc);
      return -1;
    }
    int type = rdf::type_name2which(type_name);
    this->db_pool_.put_connection(lc);
    return type;
  }

 private:
  DBConnectionPool    db_pool_;
};

inline TypeOfPtr 
create_type_of(std::string_view workspace_db_path)
{
  return std::make_shared<TypeOf>(workspace_db_path);
}

/////////////////////////////////////////////////////////////////////////////////////////
class LookupSqlHelper;
using LookupSqlHelperPtr = std::shared_ptr<LookupSqlHelper>;

// LookupSqlHelper class to manage the lookup table as sqlite3 tables
// --------------------------------------------------------------------------------------
class LookupSqlHelper {
 public:
  // A lookup table of the workspace db: its key, its name, and the database its rows
  // are in, db_name: empty for lookup.db, kReferenceDbName for the reference database
  struct LookupInfo {
    int key;
    std::string name;
    std::string db_name;
  };
  using LookupInfoList = std::list<LookupInfo>;
  using LookupTableMap = std::unordered_map<std::string, LookupTablePtr>;

  LookupSqlHelper() = delete;

  // reference_db_path empty is reference_db_path(): JETS_REFERENCE_DB, else the
  // image's /jets_reference/reference.db. It is opened only for a rule set whose
  // rules name a table whose rows are there (initialize_reference_tables).
  LookupSqlHelper(std::string_view workspace_db_path, std::string_view lookup_db_path,
      std::string_view reference_db_path = {}) 
    : workspace_db_path_(workspace_db_path),
    workspace_db_(nullptr),
    lookup_db_path_(lookup_db_path),
    reference_db_path_(reference_db_path.empty() ? jets::rete::reference_db_path() : std::string(reference_db_path)),
    lookup_tbl_info_(),
    lookup_tbl_map_(),
    type_of_()
    {}

  // Closes the workspace-db connection and every pool, which no production code
  // did: terminate() had no caller outside the tests. The helper is owned
  // by the factory's meta stores, so this runs when the last of them goes.
  ~LookupSqlHelper()
  {
    this->terminate();
  }

  LookupSqlHelper(LookupSqlHelper const&) = delete;
  LookupSqlHelper & operator=(LookupSqlHelper const&) = delete;

  /**
   * @brief Initialize the helper, open database connections
   */
  inline int initialize(rdf::RManager * rmgr)
  {
    int err = 0;
    // Read-only, as the lookup db and every pool are: the helper only reads the
    // workspace db, and a missing file is an error rather than an empty database
    // created in its place, which sqlite3_open's default flags did until 2026-11-28
    err = sqlite3_open_v2(this->workspace_db_path_.c_str(), &this->workspace_db_, SQLITE_OPEN_READONLY, nullptr);
    if( err ) {
      LOG(ERROR) << "LookupSqlHelper::initialize: ERROR: Can't open database: '" <<
        this->workspace_db_path_<<"' as workspace_db_path, error:" << sqlite3_errmsg(this->workspace_db_);
      return err;
    }

    // Need to get the list of all lookup tables from workspace_db
    err = this->load_lookup_table_info();
    if( err ) return err;

    // Prepare the LookupTable that will cast the retured columns
    err = 0;
    // Each table's rows are in lookup.db or in the reference database (db_name).
    // lookup.db is opened to get the range of __key__ only when a lookup table's
    // rows are in it, and read-only: it used to be opened on every engine build
    // with sqlite3_open's default flags, which create a missing file.
    // The reference database is not opened here: initialize_reference_tables opens
    // it for the reference tables a main rule file reads, so a rule set that reads
    // none loads without the file (until 2026-12-08 the file was opened here
    // whenever the workspace declared a reference table, and its absence failed
    // the load of every rule set)
    bool wants_lookup_db = false;
    for(auto const& info: this->lookup_tbl_info_) {
      if(info.db_name.empty()) {
        wants_lookup_db = true;
      } else if(info.db_name != kReferenceDbName) {
        LOG(ERROR) << "LookupSqlHelper::initialize: ERROR: lookup table '" << info.name <<
          "' names database '" << info.db_name << "', which is neither lookup.db nor '" << kReferenceDbName << "'";
        return -1;
      }
    }
    sqlite3 * lkdb = nullptr;
    if(wants_lookup_db) {
      err = sqlite3_open_v2(this->lookup_db_path_.c_str(), &lkdb, SQLITE_OPEN_READONLY, nullptr);
      if( err ) {
        LOG(ERROR) << "LookupSqlHelper::initialize: ERROR: Can't open lookup database: '" <<
          this->lookup_db_path_<<"' as lookup_db, error:" << sqlite3_errmsg(lkdb);
        sqlite3_close_v2( lkdb );
        return err;
      }
    }
    for(auto const& info: this->lookup_tbl_info_) {
      if(not info.db_name.empty()) continue;
      auto l = create_lookup_table(rmgr, info.key, info.name, this->lookup_db_path_);
      this->lookup_tbl_map_.insert({info.name, l});
      int xerr = l->initialize(this->workspace_db_, lkdb);
      if(xerr) {
        err = xerr;
        LOG(ERROR) << "LookupSqlHelper::initialize: ERROR while initializing LookupTable: " << info.name;
      }
    }
    if(lkdb) {
      int xerr = sqlite3_close_v2( lkdb );
      if ( xerr != SQLITE_OK ) {
        LOG(ERROR) << "ERROR while closing lookup database connection, code: "<<xerr;
        return xerr;
      }
    }
    if( err ) return err;

    // Prepare the type_of struct for casting. It is kept only when it initializes:
    // its failure was ignored until 2026-11-28, so a TypeOf with no connection was
    // kept and type_of ran on null statements. type_of_ stays null, which type_of reads
    // as no type.
    auto type_of = create_type_of(this->workspace_db_path_);
    err = type_of->initialize(this->workspace_db_);
    if( err ) {
      LOG(ERROR) << "LookupSqlHelper::initialize: ERROR while initializing TypeOf on '" <<
        this->workspace_db_path_ << "', code: " << err;
      return err;
    }
    this->type_of_ = type_of;

    // All good!
    return 0;
  }

  // The names of the lookup tables whose rows are in the reference database
  std::vector<std::string>
  reference_table_names() const
  {
    std::vector<std::string> names;
    for(auto const& info: this->lookup_tbl_info_) {
      if(info.db_name == kReferenceDbName) names.push_back(info.name);
    }
    return names;
  }

  bool
  is_reference_table(std::string const& name) const
  {
    for(auto const& info: this->lookup_tbl_info_) {
      if(info.name == name) return info.db_name == kReferenceDbName;
    }
    return false;
  }

  /**
   * @brief Open the reference tables among names that are not open yet
   *
   * Called by the factory once per main rule file, with the lookup tables the
   * file's rules name, after initialize and before any rete session exists (the
   * table map is not locked: lookups read it from many sessions at once).
   * A name that is not a reference table, or is already open, is skipped, so a
   * rule set that reads no reference table never opens the file. The file is
   * opened read-only and immutable; when it cannot be, the error names the path,
   * the variable, the tables and the rule set that needs them, and nothing is
   * opened.
   */
  int initialize_reference_tables(rdf::RManager * rmgr, std::vector<std::string> const& names,
    std::string_view needed_by)
  {
    if(not this->workspace_db_) {
      LOG(ERROR) << "LookupSqlHelper::initialize_reference_tables: ERROR the helper is not initialized";
      return -1;
    }
    std::vector<LookupInfo const*> wanted;
    std::string reference_tables;
    for(auto const& info: this->lookup_tbl_info_) {
      if(info.db_name != kReferenceDbName) continue;
      if(this->lookup_tbl_map_.contains(info.name)) continue;
      if(std::find(names.begin(), names.end(), info.name) == names.end()) continue;
      wanted.push_back(&info);
      if(not reference_tables.empty()) reference_tables.append(", ");
      reference_tables.append(info.name);
    }
    if(wanted.empty()) return 0;

    // The reference database is the image's: a table declared there whose file the
    // image does not carry is an error naming the tables, the path and the variable
    sqlite3 * refdb = nullptr;
    auto const ref_location = reference_db_location(this->reference_db_path_);
    int err = sqlite3_open_v2(ref_location.path.c_str(), &refdb, ref_location.flags, nullptr);
    if(not err) {
      // an immutable open does not read the file until it is queried
      err = sqlite3_exec(refdb, "SELECT count(*) FROM sqlite_schema", nullptr, nullptr, nullptr);
    }
    if( err ) {
      LOG(ERROR) << "LookupSqlHelper::initialize: ERROR: Can't open the reference database: '" <<
        this->reference_db_path_ << "' (" << kReferenceDbEnvVar << " overrides the path), error: " <<
        sqlite3_errmsg(refdb) << "; the rows of lookup table(s) " << reference_tables <<
        " are there, rule set " << needed_by << " reads them," <<
        " and the image build makes it (compile_workspace -reference_db)";
      sqlite3_close_v2( refdb );
      return err;
    }
    LOG(INFO) << "LookupSqlHelper: reference database '" << this->reference_db_path_ <<
      "' opened read-only, immutable, for lookup table(s) " << reference_tables <<
      " of rule set " << needed_by;
    for(auto const* info: wanted) {
      auto l = create_lookup_table(rmgr, info->key, info->name, ref_location);
      int xerr = l->initialize(this->workspace_db_, refdb);
      if(xerr) {
        err = xerr;
        LOG(ERROR) << "LookupSqlHelper::initialize: ERROR while initializing LookupTable: " << info->name <<
          " in the reference database " << this->reference_db_path_;
        continue;
      }
      this->lookup_tbl_map_.insert({info->name, l});
    }
    int xerr = sqlite3_close_v2( refdb );
    if ( xerr != SQLITE_OK ) {
      LOG(ERROR) << "ERROR while closing the reference database connection, code: "<<xerr;
      if(not err) err = xerr;
    }
    return err;
  }

  inline
  int lookup(ReteSession * rete_session, std::string const& lookup_tbl, std::string const& key, RDFTTYPE * out) const
  {
    auto itor = this->lookup_tbl_map_.find(lookup_tbl);
    if(itor == this->lookup_tbl_map_.end()) {
      this->log_not_found(lookup_tbl);
      return -1;
    }
    return itor->second->lookup(rete_session, key, out);
  }

  inline
  int lookup_rand(ReteSession * rete_session, std::string const& lookup_tbl, RDFTTYPE * out) const
  {
    auto itor = this->lookup_tbl_map_.find(lookup_tbl);
    if(itor == this->lookup_tbl_map_.end()) {
      this->log_not_found(lookup_tbl);
      return -1;
    }
    return itor->second->lookup_rand(rete_session, out);
  }

  inline
  int multi_lookup(ReteSession * rete_session, std::string const& lookup_tbl, std::string const& key, RDFTTYPE * out) const
  {
    auto itor = this->lookup_tbl_map_.find(lookup_tbl);
    if(itor == this->lookup_tbl_map_.end()) {
      this->log_not_found(lookup_tbl);
      return -1;
    }
    return itor->second->multi_lookup(rete_session, key, out);
  }

  inline
  int multi_lookup_rand(ReteSession * rete_session, std::string const& lookup_tbl, RDFTTYPE * out) const
  {
    auto itor = this->lookup_tbl_map_.find(lookup_tbl);
    if(itor == this->lookup_tbl_map_.end()) {
      this->log_not_found(lookup_tbl);
      return -1;
    }
    return itor->second->multi_lookup_rand(rete_session, out);
  }

  // The type the workspace declares for a data property, or -1 when it declares none.
  // type_of_ is set only when initialize succeeds, so on a helper whose initialize failed
  // or never ran this is -1, as the lookups above are on a table they cannot find; it
  // was a null dereference until 2026-11-28. to_type_of is then null.
  inline
  int type_of(ReteSession * rete_session, std::string const& data_property)
  {
    if(not this->type_of_) {
      LOG(ERROR) << "LookupSqlHelper::type_of: ERROR the helper is not initialized, no type for: " << data_property;
      return -1;
    }
    return this->type_of_->type_of(rete_session, data_property);
  }

  // close connection pools and the workspace-db connection; a second call closes nothing
  int terminate()
  {
    int err = 0;
    for(auto &info: this->lookup_tbl_map_) {
      int xerr = info.second->terminate();
      if( xerr ) {
        err = xerr;
        LOG(ERROR) << "LookupSqlHelper::terminate: ERROR while terminating LookupTable: " << info.first;
      }
    }
    if(this->type_of_) {
      int xerr = this->type_of_->terminate();
      if( xerr ) {
        err = xerr;
        LOG(ERROR) << "LookupSqlHelper::terminate: ERROR while terminating TypeOf";
      }
    }
    if(this->workspace_db_) {
      int xerr = sqlite3_close_v2( this->workspace_db_ );
      this->workspace_db_ = nullptr;
      if ( xerr != SQLITE_OK ) {
        err = xerr;
        LOG(ERROR) << "LookupTable::terminate: ERROR while closing rete_db connection, code: "<<xerr;
      }
    }
    return err;
  }

 protected:

  // A lookup of a table that is not open: a reference table is opened only for the
  // rule sets whose rules name it (initialize_reference_tables)
  void
  log_not_found(std::string const& lookup_tbl) const
  {
    if(this->is_reference_table(lookup_tbl)) {
      LOG(ERROR) << "LookupSqlHelper::lookup: ERROR reference table " << lookup_tbl <<
        " is not open: it is opened for the rule sets whose rules name it";
      return;
    }
    LOG(ERROR) << "LookupSqlHelper::lookup: ERROR LookupTable not found: " << lookup_tbl;
  }

  // Whether the workspace db's lookup_tables has db_name: a workspace db compiled
  // before the reference database has not, and all its tables are in lookup.db
  bool
  has_db_name_column()
  {
    sqlite3_stmt* stmt = nullptr;
    auto const* sql = "SELECT 1 FROM pragma_table_info('lookup_tables') WHERE name = 'db_name'";
    if(sqlite3_prepare_v2( this->workspace_db_, sql, -1, &stmt, 0 ) != SQLITE_OK) {
      sqlite3_finalize( stmt );
      return false;
    }
    bool has = sqlite3_step( stmt ) == SQLITE_ROW;
    sqlite3_finalize( stmt );
    return has;
  }

  int
  load_lookup_table_info()
  {
    this->lookup_tbl_info_.clear();
    auto const* sql = this->has_db_name_column() ?
      "SELECT key, name, db_name from lookup_tables" :
      "SELECT key, name, NULL from lookup_tables";
    sqlite3_stmt* stmt;
    int err = sqlite3_prepare_v2( this->workspace_db_, sql, -1, &stmt, 0 );
    if ( err != SQLITE_OK ) {
      return err;
    }

    bool is_done = false;
    while(not is_done) {
      err = sqlite3_step( stmt );
      if ( err == SQLITE_DONE ) {
        is_done = true;
        continue;
      }
      if(err != SQLITE_ROW) {
        LOG(ERROR) << "ReteMetaStoreFactory::load_lookup_table_info: SQL error while load_workspace_control: " << err;
        // finalized on this path too since 2026-11-28: a statement left open keeps
        // its connection from closing, and its memory with it
        sqlite3_finalize( stmt );
        return err;
      }
      // Get the data out of the row and in the lookup map. A table with no name is an
      // error naming its key, not a table skipped: the compiler writes every name (the
      // schema declares it NOT NULL), so a null one means the workspace db was not
      // written by it, and a table no rule can name would only hide that. It was a
      // std::string built from a null pointer until 2026-11-28.
      int key = sqlite3_column_int( stmt, 0 );
      char const* name = (char const*)sqlite3_column_text( stmt, 1 );
      if(not name) {
        LOG(ERROR) << "LookupSqlHelper::load_lookup_table_info: ERROR lookup_tables row with key " <<
          key << " has no name";
        sqlite3_finalize( stmt );
        return -1;
      }
      char const* db_name = (char const*)sqlite3_column_text( stmt, 2 );
      this->lookup_tbl_info_.push_back({key, std::string(name), db_name ? std::string(db_name) : std::string()});
    }
    sqlite3_finalize( stmt );
    return 0;
  }

 private:

  std::string workspace_db_path_;
  sqlite3 *   workspace_db_;
  std::string lookup_db_path_;
  std::string reference_db_path_;
  LookupInfoList lookup_tbl_info_;
  LookupTableMap lookup_tbl_map_;
  TypeOfPtr type_of_;
};

inline LookupSqlHelperPtr 
create_lookup_sql_helper(std::string_view workspace_db_path, std::string_view lookup_db_path,
  std::string_view reference_db_path = {})
{
  return std::make_shared<LookupSqlHelper>(workspace_db_path, lookup_db_path, reference_db_path);
}

} // namespace jets::rete

// ======================================================================================
// CALLBACK FUNCTIONS
// --------------------------------------------------------------------------------------
/**
 * @brief Callback for reading lookup columns from sqlite3.exec
 * 
 * @param data      Data provided in the 4th argument of sqlite3_exec() 
 * @param argc      The number of columns in row 
 * @param argv      An array of strings representing fields in the row 
 * @param azColName An array of strings representing column names  
 * @return int 
 */
static int lookup_column_cb(void *data, int argc, char **argv, char **colname) {
  jets::rete::LookupTable * factory = nullptr;
  if (data) {
    factory = (jets::rete::LookupTable *)data;
  }
  if(not factory) {
    LOG(ERROR) << "LookupTable::initialize: ERROR: lookup_column_cb have no factory!!";
    return SQLITE_ERROR;
  }
  if(argc != 3) {
    LOG(ERROR) << "LookupTable::initialize: ERROR: lookup_column_cb invalid nbr of columns!!";
    return SQLITE_ERROR;
  }
  return factory->lookup_column_cb(argc, argv, colname);
}
#endif // JETS_RETE_LOOKUP_SQL_HELPER_H
