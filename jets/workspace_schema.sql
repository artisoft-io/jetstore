-- Schema for workspace.db

-- base_classes
CREATE TABLE IF NOT EXISTS base_classes (
  domain_class_key INTEGER NOT NULL,
  base_class_key INTEGER NOT NULL,
  UNIQUE (domain_class_key, base_class_key)
);

-- beta_row_config
CREATE TABLE IF NOT EXISTS beta_row_config (
  key INTEGER PRIMARY KEY,
  vertex INTEGER NOT NULL,
  seq INTEGER NOT NULL,
  source_file_key INTEGER NOT NULL,
  row_pos INTEGER NOT NULL,
  is_binded INTEGER,
  id TEXT,
  UNIQUE (vertex, seq, source_file_key)
);

-- data_properties
CREATE TABLE IF NOT EXISTS data_properties (
  key INTEGER PRIMARY KEY,
  domain_class_key INTEGER NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  as_array BOOL DEFAULT FALSE,
  is_grouping BOOL DEFAULT FALSE,
  -- domain property name must be unique in workspace
  UNIQUE (name)
);

-- object_properties
CREATE TABLE IF NOT EXISTS object_properties (
  key INTEGER PRIMARY KEY,
  domain_class_key INTEGER NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  as_array BOOL DEFAULT FALSE,
  -- domain property name must be unique in workspace
  UNIQUE (name)
);

-- domain_classes
CREATE TABLE IF NOT EXISTS domain_classes (
  key INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  as_table BOOL DEFAULT FALSE,
  source_file_key INTEGER NOT NULL,
  -- domain class name must be unique in workspace
  UNIQUE (name)
);

-- domain_columns
CREATE TABLE IF NOT EXISTS domain_columns (
  domain_table_key INTEGER NOT NULL,
  data_property_key INTEGER NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  as_array BOOL DEFAULT FALSE,
  is_object BOOL DEFAULT FALSE,
  is_grouping BOOL DEFAULT FALSE,
  -- a column must appear only once in a table
  UNIQUE (domain_table_key, data_property_key, is_object),
  -- a column name must be unique for a table
  UNIQUE (domain_table_key, name)
);

-- domain_tables
CREATE TABLE IF NOT EXISTS domain_tables (
  key INTEGER PRIMARY KEY,
  domain_class_key INTEGER NOT NULL,
  name TEXT NOT NULL,
  -- domain table name must be unique since domain_class are unique
  UNIQUE (name)
);

-- expressions (for filters and object expressions)
CREATE TABLE IF NOT EXISTS expressions (
  key INTEGER PRIMARY KEY,
  type TEXT NOT NULL,
  arg0_key INTEGER,
  arg1_key INTEGER,
  arg2_key INTEGER,
  arg3_key INTEGER,
  arg4_key INTEGER,
  arg5_key INTEGER,
  op TEXT,
  source_file_key INTEGER NOT NULL
);

-- jet_rules
-- source_file_key is the main rule file whose network holds the rule
-- (workspace_control.key), so a rule in a file that two main rule files
-- include is a row under each. authored_file_key is the file the rule is
-- written in: the main rule file itself or a file it includes. It is NULL
-- only when the compiler had no file name for the rule.
CREATE TABLE IF NOT EXISTS jet_rules (
  key INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  optimization BOOL,
  salience INTEGER,
  authored_label TEXT,
  normalized_label TEXT,
  label TEXT,
  source_file_key INTEGER NOT NULL,
  authored_file_key INTEGER
);

-- jetstore_config
CREATE TABLE IF NOT EXISTS jetstore_config (
  config_key TEXT NOT NULL,
  config_value TEXT NOT NULL,
  source_file_key INTEGER NOT NULL
);

-- lookup_columns
CREATE TABLE IF NOT EXISTS lookup_columns (
  lookup_table_key INTEGER NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  as_array BOOL DEFAULT FALSE,
  -- a column name must be unique for a table
  UNIQUE (lookup_table_key, name)
);

-- lookup_tables
CREATE TABLE IF NOT EXISTS lookup_tables (
  key INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  table_name TEXT,
  csv_file TEXT,
  lookup_key TEXT,
  lookup_resources TEXT,
  source_file_key INTEGER NOT NULL,
  -- the database the table's rows are read from: NULL for lookup.db, or
  -- 'reference' for the reference database (reference.db, built at the image
  -- build and read in place; jets/workspace/reference_db.go)
  db_name TEXT,
  UNIQUE (name, source_file_key)
);

-- main_rule_sets
-- Note: ruleset_file_key refers to workspace_control.key
CREATE TABLE IF NOT EXISTS main_rule_sets (
  rule_sequence_key INTEGER NOT NULL,
  main_ruleset_name TEXT NOT NULL,
  ruleset_file_key INTEGER NOT NULL,
  seq INTEGER NOT NULL,
  UNIQUE (rule_sequence_key, ruleset_file_key)
);

-- main_support_files
-- Every file a main rule file includes, directly or through another included
-- file, one row each, in the order the compiler read them (rowid order).
-- Both keys refer to workspace_control.key; an included file is recorded in
-- workspace_control with is_main = 0 unless it is a main rule file itself.
CREATE TABLE IF NOT EXISTS main_support_files (
  main_file_key INTEGER NOT NULL,
  support_file_key INTEGER NOT NULL,
  UNIQUE (main_file_key, support_file_key)
);

-- resources
-- symbol, vertex, row_pos are not used
-- no need for type = 'keyword', it should be resource
CREATE TABLE IF NOT EXISTS resources (
  key INTEGER PRIMARY KEY,
  type TEXT NOT NULL,
  id TEXT,
  value TEXT,
  symbol TEXT,
  is_binded BOOL,  -- for var type only
  inline BOOL,
  source_file_key INTEGER NOT NULL,
  vertex INTEGER,  -- for var type only, var for vertex
  row_pos INTEGER -- for var type only, pos in beta row
);

-- rete_nodes
CREATE TABLE IF NOT EXISTS rete_nodes (
  key INTEGER PRIMARY KEY,
  vertex INTEGER NOT NULL,
  type TEXT NOT NULL,
  subject_key INTEGER,
  predicate_key INTEGER,
  object_key INTEGER,
  obj_expr_key INTEGER,
  filter_expr_key INTEGER,
  normalizedLabel TEXT,
  parent_vertex INTEGER,
  source_file_key INTEGER NOT NULL,
  is_negation INTEGER,
  salience INTEGER,
  consequent_seq INTEGER NOT NULL,
  UNIQUE (vertex, type, consequent_seq, source_file_key)
);

-- rule_properties
CREATE TABLE IF NOT EXISTS rule_properties (
  rule_key INTEGER NOT NULL,
  name TEXT NOT NULL,
  value TEXT
);

-- rule_sequences
-- The rule sequences of workspace_control.json. source_file_key is the file the
-- sequence is declared in (workspace_control.key): workspace_control.json,
-- recorded in workspace_control with is_main = 0 when the workspace has a rule
-- sequence. main_rule_sets lists the main rule files each sequence runs.
CREATE TABLE IF NOT EXISTS rule_sequences (
  key INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  source_file_key INTEGER NOT NULL,
  -- rule seq name must be unique in workspace
  UNIQUE (name)
);

-- unit_tests: the rules unit tests the compile found under jet_rules/unit_tests/.
-- path is relative to the workspace root.
-- findings is NULL for a test that may be started, else the JSON array of the
-- error findings that refuse it; warnings are not recorded here, so a test with
-- warnings alone stays runnable. An invalid test is recorded, not fatal.
CREATE TABLE IF NOT EXISTS unit_tests (
  path TEXT PRIMARY KEY,
  test_name TEXT,
  process_name TEXT,
  legacy_mode TEXT,
  comment TEXT,
  findings TEXT
);

-- rule_terms (antecedents and consequents)
CREATE TABLE IF NOT EXISTS rule_terms (
  rule_key INTEGER NOT NULL,
  rete_node_key INTEGER NOT NULL,
  is_antecedent BOOL,
  PRIMARY KEY (rule_key, rete_node_key)
);

-- schema_info
CREATE TABLE IF NOT EXISTS schema_info (
  version_major INTEGER NOT NULL,
  version_minor INTEGER NOT NULL,
  UNIQUE (version_major, version_minor)
);

-- triples
CREATE TABLE IF NOT EXISTS triples (
  subject_key INTEGER NOT NULL,
  predicate_key INTEGER NOT NULL,
  object_key INTEGER NOT NULL,
  source_file_key INTEGER NOT NULL
);

-- workspace_control
CREATE TABLE IF NOT EXISTS workspace_control (
  key INTEGER PRIMARY KEY,
  source_file_name TEXT,
  is_main BOOL
);

-- indexes
CREATE INDEX IF NOT EXISTS rule_properties_idx ON rule_properties (rule_key);
CREATE INDEX IF NOT EXISTS triples_source_file_key_idx ON triples (source_file_key);