-- Jets Database Init Script
--
-- update_db applies this script with -initBaseWorkspaceDb: when a new release is
-- deployed and at every workspace compile. It runs as one implicit transaction,
-- so it must stay safe to apply any number of times.

-- aws_s3 is an RDS extension: run_reports exports csv and json reports with
-- aws_s3.query_export_to_s3. A plain PostgreSQL does not have it, and creating it
-- there fails, so it is created only where the server offers it. Where it is
-- absent, a report that exports through it fails when it runs, not here.
-- The IF is one line, so that deleting the lines naming aws_s3 leaves a valid,
-- empty block.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'aws_s3') THEN CREATE EXTENSION IF NOT EXISTS aws_s3 CASCADE; END IF;
END
$$;

-- Define the system user, needed to start pipeline automatically
INSERT INTO jetsapi.users (user_email, name, password, encrypted_roles) VALUES
  ('system', 'system', 'invalid', '{system_role}')
ON CONFLICT DO NOTHING 
;

-- Define the hub control user: the identity a runbook run a hub requested starts
-- as, on a spoke (jets/hub/control). It cannot sign in: its password is not a
-- bcrypt hash, so every password is refused (Server.Login), and its login is not
-- an email, so nobody can register it. It is active, because a step checks its
-- person's capabilities and an inactive person holds none; deactivating it on the
-- user admin screen stops every hub-requested run at its next step. Written once:
-- a later application keeps its roles and its is_active as the installation set
-- them. Nothing uses it on a stack that is not a spoke polling for requests.
INSERT INTO jetsapi.users (user_email, name, password, encrypted_roles, is_active) VALUES
  ('hub_control', 'hub control', 'invalid', '{hub_control}', 1)
ON CONFLICT DO NOTHING
;

-- Initialize mapping function here
TRUNCATE jetsapi.mapping_function_registry;
INSERT INTO jetsapi.mapping_function_registry (function_name, is_argument_required) VALUES
  ('apply_regex',            '1'),
  ('concat_with',            '1'),
  ('concat',                 '1'),
  ('find_and_replace',       '1'),
  ('scrub_characters',       '1'),
  ('format_phone',           '0'),
  ('ndc10_to_11',            '0'),
  ('overpunch_number',       '1'),
  ('parse_amount',           '0'),
  ('reformat0',              '1'),
  ('scale_units',            '1'),
  ('slice_input',            '1'),
  ('split_on',               '1'),
  ('substring',              '1'),
  ('to_upper',               '0'),
  ('to_zip5',                '0'),
  ('to_zipext4_from_zip9',   '0'),
  ('to_zipext4',             '0'),
  ('trim',                   '0'),
  ('unique_split_on',        '1'),
  ('validate_date',          '0')
;

-- Initialize roles table
-- The seeded roles are created, or their details updated; a role the installation
-- added is kept, with its role_capability rows (below). A seeded role that a
-- release stops seeding is therefore NOT removed by leaving it out of this list:
-- remove it explicitly, here, in both tables, with
--   DELETE FROM jetsapi.role_capability WHERE role IN ('<retired role>');
--   DELETE FROM jetsapi.roles WHERE role IN ('<retired role>');
-- No seeded role has been retired so far.
INSERT INTO jetsapi.roles (role, details) VALUES
  ('ops_user', 'Role to load files and execute pipelines'),
  ('client_advocate', 'Role to administer client configuration'),
  ('knowledge_engineer', 'Super user role to administer the JetStore workspace and client configuration'),
  ('designated_admin', 'Knowledge engineer who may also delete sessions and administer users'),
  ('system_role', 'System role needed to start pipeline automatically'),
  ('hub_control', 'The hub control user''s role: the runbook runs a hub requests start as it')
ON CONFLICT (role) DO UPDATE SET (details, last_update) = (EXCLUDED.details, DEFAULT)
  WHERE jetsapi.roles.details IS DISTINCT FROM EXCLUDED.details
;

-- Initialize role_capability table
-- JetStore Capabilities:
-- 	- jetstore_read: read data in JetStore
-- 	- client_config: Add, modify client configuration
--	- workspace_ide: Access workspace IDE screens and functions, including query tool and git functions
--	- run_pipelines: Load files & execute pipelines
--	- infer_server_admin: Start & stop the Infer Server (GPU inference) and manage its models.
--	                     Granted with workspace_ide since the screen is reached from the IDE.
--	                     Note this capability starts billable GPU capacity.
--	- agent_supervision: See staged change proposals, read an agent run's transcript, and
--	                     approve or reject a proposal (jets/apiserver/api_agentic.go).
--	                     Deliberately not workspace_ide and not jetstore_read: editing a rule
--	                     file and authorising an agent's change are different authorities, and
--	                     a transcript is a governance record rather than client data.
--	- agent_phi_access:  See the fields the agentic domain model marks
--	                     data_classification = "PHI" -- today one, an evidence statement on a
--	                     causal hypothesis (jets/agentic/audit/data_classification.go, generated
--	                     from tools/jets_agentic/jets_agentic/model.py). Without it those fields
--	                     are withheld server-side and the screen says so, and the rest of the record
--	                     is unaffected.
--	                     Its own capability rather than part of agent_supervision: the line
--	                     above says a governance record is not client data, and a PHI-marked
--	                     property is the exception, client data inside a governance record.
--	                     Which role holds it is a policy decision about client data rather than
--	                     an engineering one. It was granted to no role until that decision was
--	                     made; knowledge_engineer holds it, and
--	                     designated_admin holds it because it holds every knowledge_engineer
--	                     capability (2026-11-07).
--	- runbook_execute:   List, start and control the active workspace's runbooks, accept or deny a
--	                     runbook's ddl, and release a run's result for export
--	                     (jets/apiserver/api_runbook.go). Not the authority to run what a step does:
--	                     each step also needs its own capability when it runs, as the person who
--	                     started or resumed the run, or who accepted the step -- jetstore_read for a
--	                     query or wait, workspace_ide for a ddl or a compile, run_pipelines for the
--	                     pipeline steps. Its own capability so it can be granted without the rest.
--	                     Granted to knowledge_engineer (2026-11-06).
--	- delete_session:    Delete a session completely: its rows in every table, its registry row
--	                     last, and its pipeline execution status rows moved to the archive.
--	                     Granted to designated_admin only (2026-11-07).
--	- user_admin:        Administer users: activate or deactivate an account, set its roles, and
--	                     delete it (update/users and delete/users, jets/datatable/sql_stmts.go).
--	                     Neither statement writes the installation admin's own row, whoever
--	                     calls it, so that account cannot be locked out from inside the database.
--	                     The admin passes this check as it passes every capability check.
--	                     Granted to designated_admin only (2026-11-07).
--	- pipeline_hold:     Put pipeline starts on hold and release them, from the Pipeline starts
--	                     dialog of the top bar (/pipelineHold, jets/apiserver/api_pipeline_hold.go;
--	                     the hold itself is jets/pipelinehold). Seeing the hold needs no capability.
--	                     Granted to designated_admin only (2026-12-11).
--	- hub_view:          See the fleet screen of a hub: its spokes, their runs, alarms and
--	                     detections, as the hub's tables hold them (jets/hub/contract). Only a stack
--	                     deployed as a hub (JETS_HUB_ENABLED) has a fleet to see.
--	                     Granted to designated_admin only (2026-12-20).
--	- hub_request:       Propose a runbook run to a spoke from a hub, and read its acknowledgement and
--	                     released result (jets/hub/contract). The spoke decides: its own runbook
--	                     capabilities and its own release still apply.
--	                     Granted to designated_admin only (2026-12-20).
-- Roles:
--	- hub_control:       the hub control user's (above), on a spoke. runbook_execute and
--	                     jetstore_read only: what a query, a wait, an assert, a pause, a manual
--	                     step and a repeat need. A ddl, and a pipeline step or a compile that
--	                     asks for confirmation, wait for a person and run as the person who
--	                     accepts them. A start_pending step, a pipeline step or a compile that
--	                     does not ask, and a ddl with a preview, are refused for want of
--	                     run_pipelines or workspace_ide: the run pauses for a person to retry it.
--	                     Grant more by giving the hub control user another role, not by
--	                     adding a row here, which the next application removes (2026-12-20).
--	- designated_admin:  every knowledge_engineer capability, plus delete_session, user_admin,
--	                     pipeline_hold, hub_view and hub_request.
--	                     COPIED ROWS, NOT INHERITANCE: there is no role hierarchy, so a capability
--	                     later granted to knowledge_engineer is not designated_admin's until a row
--	                     is added for it here too. Keep the two lists in step.
-- A seeded role holds exactly the capabilities listed here: a capability the list
-- no longer gives it is removed, and one the installation granted it is removed
-- too, as when this table was truncated. The rows of a role this script does not
-- seed are not touched.
WITH seeded (role, capability) AS (VALUES
  ('ops_user', 'jetstore_read'),
  ('ops_user', 'run_pipelines'),
  ('ops_user', 'user_profile'),
  ('client_advocate', 'jetstore_read'),
  ('client_advocate', 'client_config'),
  ('client_advocate', 'run_pipelines'),
  ('client_advocate', 'user_profile'),
  ('knowledge_engineer', 'jetstore_read'),
  ('knowledge_engineer', 'workspace_ide'),
  ('knowledge_engineer', 'client_config'),
  ('knowledge_engineer', 'run_pipelines'),
  ('knowledge_engineer', 'user_profile'),
  ('knowledge_engineer', 'infer_server_admin'),
  ('knowledge_engineer', 'agent_supervision'),
  ('knowledge_engineer', 'agent_phi_access'),
  ('knowledge_engineer', 'runbook_execute'),
  ('designated_admin', 'jetstore_read'),
  ('designated_admin', 'workspace_ide'),
  ('designated_admin', 'client_config'),
  ('designated_admin', 'run_pipelines'),
  ('designated_admin', 'user_profile'),
  ('designated_admin', 'infer_server_admin'),
  ('designated_admin', 'agent_supervision'),
  ('designated_admin', 'agent_phi_access'),
  ('designated_admin', 'runbook_execute'),
  ('designated_admin', 'delete_session'),
  ('designated_admin', 'user_admin'),
  ('designated_admin', 'pipeline_hold'),
  ('designated_admin', 'hub_view'),
  ('designated_admin', 'hub_request'),
  ('system_role', 'run_pipelines'),
  ('hub_control', 'runbook_execute'),
  ('hub_control', 'jetstore_read')
),
withdrawn AS (
  DELETE FROM jetsapi.role_capability rc
  WHERE rc.role IN (SELECT role FROM seeded)
    AND NOT EXISTS (SELECT 1 FROM seeded s WHERE s.role = rc.role AND s.capability = rc.capability)
)
INSERT INTO jetsapi.role_capability (role, capability)
SELECT role, capability FROM seeded
ON CONFLICT ON CONSTRAINT role_capability_unique_cstraint DO NOTHING
;

-- Creating the process_input_registry as a view:
CREATE OR REPLACE VIEW jetsapi.process_input_registry AS
SELECT 
  process_name || object_type || table_name || source_type AS key,
  process_name,
  (CASE WHEN client IS NULL THEN '' ELSE client END) AS client,
  (CASE WHEN org IS NULL THEN '' ELSE org END) AS org,
  object_type, 
  table_name, 
  source_type, 
  entity_rdf_type
FROM 
(
	SELECT process_name, unnest(input_rdf_types) as input_rdf_type FROM jetsapi.process_config
) AS pconfig, 
(
  SELECT sc.client, sc.org, UNNEST(sc.domain_keys) AS object_type, sc.table_name, text 'file' AS source_type, otr.entity_rdf_type
  FROM jetsapi.object_type_registry AS otr, jetsapi.source_config AS sc
  WHERE otr.object_type = sc.object_type
  UNION
  SELECT sc.client, sc.org, UNNEST(sc.domain_keys) AS object_type, sc.table_name, text 'db_table' AS source_type, otr.entity_rdf_type
  FROM jetsapi.object_type_registry AS otr, jetsapi.source_config AS sc
  WHERE otr.object_type = sc.object_type
  UNION
  SELECT NULL as client, NULL as org, UNNEST(object_types) AS object_type, entity_rdf_type AS table_name, text 'domain_table' AS source_type, entity_rdf_type 
  FROM jetsapi.domain_keys_registry
  UNION
  SELECT NULL as client, NULL as org, UNNEST(object_types) AS object_type, entity_rdf_type AS table_name, text 'alias_domain_table' AS source_type, alias_rdf_type 
  FROM jetsapi.alias_rdf_type_registry
) AS registry
WHERE input_rdf_type = entity_rdf_type
  -- domain_keys_json may carry the instruction jets:hashing_override, and a
  -- source_config row written by a workspace init script (not through the UI's
  -- save hook) keeps it in domain_keys: it is not a domain key, so leave it out.
  AND registry.object_type <> 'jets:hashing_override'
;

-- pipeline_execution_history: every pipeline run, live or archived. The live
-- table holds the runs of sessions that exist; jets/sessionpurge moves a deleted
-- session's runs to pipeline_execution_status_archive with their key. The column
-- lists are explicit on both sides, so the view's columns never shift when a
-- table gains one. A column added to pipeline_execution_status goes in the
-- archive's definition (jets_schema.json), in both lists here, and in
-- statusColumns in jets/sessionpurge, whose test fails until the three agree.
-- The view is dropped first: CREATE OR REPLACE VIEW may only add columns at the
-- end, and a new status column goes before archived_at.
-- input_registry_domain_key_check (below) reads this view, so it is dropped
-- first, or this drop fails when the script is applied again.
DROP VIEW IF EXISTS jetsapi.input_registry_domain_key_check;
DROP VIEW IF EXISTS jetsapi.pipeline_execution_history;
CREATE OR REPLACE VIEW jetsapi.pipeline_execution_history AS
SELECT
  key, pipeline_config_key, main_input_registry_key, main_input_file_key,
  merged_input_registry_keys, client, process_name, main_object_type, input_session_id, request_id,
  session_id, source_period_key, status, failure_details, user_email, start_time, last_update,
  failure_class, failure_source, workspace_name, workspace_version,
  main_input_records_count, input_span_days, input_core_span_days, dropped_records_count,
  skipped_steps,
  NULL::timestamp AS archived_at, NULL::text AS archive_reason
FROM jetsapi.pipeline_execution_status
UNION ALL
SELECT
  key, pipeline_config_key, main_input_registry_key, main_input_file_key,
  merged_input_registry_keys, client, process_name, main_object_type, input_session_id, request_id,
  session_id, source_period_key, status, failure_details, user_email, start_time, last_update,
  failure_class, failure_source, workspace_name, workspace_version,
  main_input_records_count, input_span_days, input_core_span_days, dropped_records_count,
  skipped_steps,
  archived_at, archive_reason
FROM jetsapi.pipeline_execution_status_archive
;

-- input_registry_live: the live registrations, those of jetsapi.input_registry
-- whose deleted_at is NULL. A session's deletion (jets/sessionpurge) marks its
-- registrations deleted rather than deleting them, so the table keeps them for
-- the readers of what a run read (its input's schema_provider_json, its source)
-- and of whether a file arrived before. A reader of the registrations that exist
-- now, a screen listing them or a pipeline start choosing one, reads this view;
-- jets/inputregistry.LiveRelation names it, or the table on a database the
-- migration has not reached. Writers write the table.
-- The column list is explicit, so the view's columns never shift when the
-- table gains one: a column added to input_registry in jets_schema.json is
-- added here too, and TestInputRegistryLiveColumns (jets/update_db) fails until
-- it is. deleted_at is not selected, since it is NULL on every row here. The
-- view is dropped first, so a column added to the list may go anywhere in it.
DROP VIEW IF EXISTS jetsapi.input_registry_live;
CREATE OR REPLACE VIEW jetsapi.input_registry_live AS
SELECT
  key, client, org, object_type, file_key, source_period_key, table_name, source_type,
  schema_provider_json, request_id, session_id, user_email, last_update
FROM jetsapi.input_registry
WHERE deleted_at IS NULL
;

-- input_registry_domain_key_check: the live file registrations whose domain
-- keys are not their source configuration's, where a repair has something to
-- do. A file is registered once per domain key its source_config names when the
-- file arrives (RegisterFileKeys, jets/datatable/register_file_key_action.go),
-- and nothing revisits the rows afterwards. So a file that arrives before its
-- source configuration's domain keys are set, or changed, keeps the keys it
-- arrived under, and a pipeline whose main input is keyed by the new domain key
-- does not list it. One row per registration (client, org, table_name,
-- session_id) that lacks a configured domain key, or has a row of a key no
-- longer configured that no pipeline run read (pipeline_execution_history names
-- it neither as main nor as merged input). A row a run read is kept by the
-- repair as the record of the run's input, so a registration whose only
-- difference is such a row is not listed: nothing would change it.
--   key                     the registration's lowest input_registry key, to
--                           name the row on a screen
--   registered_domain_keys  the domain keys of its live rows, sorted,
--                           comma-separated
--   configured_domain_keys  its source_config's domain_keys, the same way,
--                           without the instruction jets:hashing_override, which
--                           registration leaves out
-- A source_config with no domain key is left out: registration registers no
-- file for it. The candidates are found on the key sets first, so the per-row
-- check of the runs is made for the few registrations that differ. The Source
-- Configuration and Load Client Config flows list the view, and
-- RepairInputRegistryDomainKeys (jets/datatable/input_registry_domain_keys.go)
-- brings the rows into line.
-- It is dropped above pipeline_execution_history, which it reads.
CREATE OR REPLACE VIEW jetsapi.input_registry_domain_key_check AS
WITH registration AS (
  SELECT ir.client, ir.org, ir.table_name, ir.session_id,
    min(ir.key) AS key,
    min(ir.file_key) AS file_key,
    min(ir.source_period_key) AS source_period_key,
    max(ir.last_update) AS last_update,
    array_agg(DISTINCT ir.object_type ORDER BY ir.object_type) AS domain_keys
  FROM jetsapi.input_registry ir
  WHERE ir.deleted_at IS NULL AND ir.source_type = 'file'
  GROUP BY ir.client, ir.org, ir.table_name, ir.session_id
),
configured AS (
  SELECT sc.key AS source_config_key, sc.client, sc.org, sc.object_type, sc.table_name,
    ARRAY(SELECT DISTINCT k FROM unnest(sc.domain_keys) AS k
          WHERE k <> 'jets:hashing_override' ORDER BY k) AS domain_keys
  FROM jetsapi.source_config sc
),
candidate AS (
  SELECT r.key, r.client, r.org, c.object_type, r.table_name, r.session_id, r.file_key,
    r.source_period_key, r.last_update, r.domain_keys AS registered, c.domain_keys AS configured,
    c.source_config_key
  FROM registration r
  JOIN configured c ON c.table_name = r.table_name AND c.client = r.client AND c.org = r.org
  WHERE cardinality(c.domain_keys) > 0 AND r.domain_keys <> c.domain_keys
)
SELECT
  cd.key, cd.client, cd.org, cd.object_type, cd.table_name, cd.session_id, cd.file_key,
  cd.source_period_key, cd.last_update,
  array_to_string(cd.registered, ',') AS registered_domain_keys,
  array_to_string(cd.configured, ',') AS configured_domain_keys,
  cd.source_config_key
FROM candidate cd
WHERE NOT (cd.configured <@ cd.registered)
  OR EXISTS (
    SELECT 1 FROM jetsapi.input_registry ir
    WHERE ir.client = cd.client AND ir.org = cd.org AND ir.table_name = cd.table_name
      AND ir.session_id = cd.session_id AND ir.deleted_at IS NULL
      AND ir.object_type <> ALL(cd.configured)
      AND NOT EXISTS (
        SELECT 1 FROM jetsapi.pipeline_execution_history pe
        WHERE pe.main_input_registry_key = ir.key OR ir.key = ANY(pe.merged_input_registry_keys)))
;

-- session_registry_view: the Home screen's Session Registry tab. One row per
-- session in session_registry, with what the session is and whether a deletion
-- is queued for it; then the sessions a user deleted, which are gone from
-- session_registry and kept in session_deletion as tombstones for their 400
-- days. Retention and orphan tombstones are not listed: there are hundreds a
-- day at some sites.
--   session_num   the id as a number when it is all digits, at most 18 of them
--                 (a bigint holds every 18-digit number), else NULL. The tab's
--                 session-id range compares it, since the server's where clause
--                 quotes its column and cannot cast it.
--   object_type, file_key       the least of the session's input_registry rows.
--   process_name, status        the least of the session's own
--                 pipeline_execution_status rows (by session_id, not by
--                 input_session_id); a session has one, a file's session none.
--   deletion_*    the session's session_deletion row, any reason.
--   year, month, day  the session's source_period, as Pipelines Status shows its
--                 runs; for a tombstone, which keeps no source_period_key, the
--                 year and month of its month_period and no day.
--   file_key_date the same year, month and day as a date, which the tab's File
--                 Key Date filters compare (2026-11-12); NULL for a
--                 tombstone and for a period whose day is 0, the value an
--                 unparseable day takes, so the column never raises.
--   table_data_purged_at  session_registry's, last because it was added to
--                 the table after the view was deployed (2026-11-26): when the
--                 purge deleted the session's table data on
--                 DOMAIN_TABLES_RETENTION_DAYS; NULL for a tombstone.
-- Columns are only ever appended: CREATE OR REPLACE VIEW cannot drop, rename or
-- reorder a column of a view already deployed, so a column the tab stops showing
-- stays in the view (object_type, since the tab replaced Domain Key with the
-- period, 2026-11-08).
-- The column lists are explicit on both sides, so a column added to
-- session_registry does not shift the view; TestSessionRegistryViewColumns
-- (jets/update_db) fails until the two sides and its list agree.
CREATE OR REPLACE VIEW jetsapi.session_registry_view AS
SELECT
  sr.session_id, sr.source_type, sr.client, sr.source_period_key, sr.month_period,
  sr.week_period, sr.day_period, sr.last_update,
  CASE WHEN sr.session_id ~ '^[0-9]{1,18}$' THEN sr.session_id::bigint END AS session_num,
  ir.object_type, ir.file_key, pes.process_name, pes.status,
  sd.status AS deletion_status, sd.reason AS deletion_reason,
  sd.requested_by AS deletion_requested_by, sd.requested_at AS deletion_requested_at,
  sp.year, sp.month, sp.day,
  CASE WHEN sp.year BETWEEN 1 AND 9999 AND sp.month BETWEEN 1 AND 12 AND sp.day BETWEEN 1 AND 31
    THEN make_date(sp.year, sp.month, 1) + (sp.day - 1) END AS file_key_date,
  sr.table_data_purged_at
FROM jetsapi.session_registry sr
CROSS JOIN LATERAL (
  SELECT min(i.object_type) AS object_type, min(i.file_key) AS file_key
  FROM jetsapi.input_registry i WHERE i.session_id = sr.session_id) ir
CROSS JOIN LATERAL (
  SELECT min(p.process_name) AS process_name, min(p.status) AS status
  FROM jetsapi.pipeline_execution_status p WHERE p.session_id = sr.session_id) pes
LEFT JOIN jetsapi.session_deletion sd ON sd.session_id = sr.session_id
LEFT JOIN jetsapi.source_period sp ON sp.key = sr.source_period_key
UNION ALL
SELECT
  sd.session_id, sd.source_type, sd.client, NULL::integer AS source_period_key, sd.month_period,
  NULL::integer AS week_period, NULL::integer AS day_period, COALESCE(sd.completed_at, sd.requested_at) AS last_update,
  CASE WHEN sd.session_id ~ '^[0-9]{1,18}$' THEN sd.session_id::bigint END AS session_num,
  NULL::text AS object_type, NULL::text AS file_key, NULL::text AS process_name, NULL::text AS status,
  sd.status AS deletion_status, sd.reason AS deletion_reason,
  sd.requested_by AS deletion_requested_by, sd.requested_at AS deletion_requested_at,
  spm.year, spm.month, NULL::integer AS day, NULL::date AS file_key_date,
  NULL::timestamptz AS table_data_purged_at
FROM jetsapi.session_deletion sd
CROSS JOIN LATERAL (
  SELECT min(p.year) AS year, min(p.month) AS month
  FROM jetsapi.source_period p WHERE p.month_period = sd.month_period) spm
WHERE sd.reason = 'user'
  AND NOT EXISTS (SELECT 1 FROM jetsapi.session_registry r WHERE r.session_id = sd.session_id)
;

-- Pre-Defined clients used by the platform
-- 'Any' is used to kick off the loader pipeline for any object type
DELETE FROM jetsapi.client_registry WHERE client IN ('Any', 'JetsA');
INSERT INTO jetsapi.client_registry (
   client,     details) VALUES
  ('Any',      'Any client'),
  ('JetsA',    'JetStore internal client to execute pipelines')
ON CONFLICT DO NOTHING 
;

-- Define the ObjectType used by the platform
-- 'Any' is used to kick off the loader pipeline for any object type
DELETE FROM jetsapi.object_type_registry WHERE object_type IN ('Any', 'Trigger_File', 'jetsa:EmbeddedData');
INSERT INTO jetsapi.object_type_registry (
   object_type, entity_rdf_type,   domain_key_object_types, details) VALUES
  ('Any', -- object_type
  'owl:Thing', -- entity_rdf_type
  '{Any}', -- domain_key_object_types
  'Any object'), -- details
  ('Trigger_File', -- object_type
  'owl:Thing', -- entity_rdf_type
  '{Trigger_File}', -- domain_key_object_types
  'Generic trigger file'), -- details
  ('jetsa:EmbeddedData', -- object_type
  'owl:Thing', -- entity_rdf_type
  '{jetsa:EmbeddedData}', -- domain_key_object_types
  'JetStore internal object type to embed input parts into a single json array') -- details
ON CONFLICT DO NOTHING 
;

-- Table source_config
DELETE FROM jetsapi."source_config" WHERE "client" IN ('Any', 'JetsA');
INSERT INTO jetsapi."source_config" (object_type,client,org,table_name,domain_keys_json,domain_keys,code_values_mapping_json,input_columns_json,input_columns_positions_csv,input_format,compression,input_format_data_json,is_part_files,schema_provider_json,compute_pipes_json,user_email) VALUES
  ('Any',
   'Any',
   '',
   'Any_Any',
   NULL,
   '{Any}',
   NULL,
   NULL,
   NULL,
   'csv',
   'none',
   '',
   0,
   NULL,
   NULL,
   'admin'),
  ('jetsa:EmbeddedData',
   'JetsA',
   DEFAULT,
   'JetsA_jetsa:EmbeddedData',
   NULL,
   '{jetsa:EmbeddedData}',
   NULL,
   NULL,
   NULL,
   'csv',
   'none',
   '',
   0,
   NULL,
   NULL,
   'admin')
ON CONFLICT DO NOTHING;

-- process_config define jetstore internal processes:
-- JetsLoader: process to load files into jetstore staging table (replacement of loader)
-- Note: process_name must be unique.
-- Each is inserted on its process_name and keeps its key from one run to the next, as a row that is
-- deleted and inserted again would not: a client's pipeline configurations hold the key (2026-11-29).
INSERT INTO jetsapi.process_config 
(key, process_name, main_rules, is_rule_set, devmode_code, 
state_machine_name, input_rdf_types, output_tables, user_email) VALUES
  (DEFAULT,                            -- key
  'Jets_Loader',                       -- process_name
  'pipes_config/jets_loader.pc.json',  -- main_rules
  0,                                   -- is_rule_set
  'run_cpipes_reports',                -- devmode_code
  'cpipesSM',                          -- state_machine_name
  '{}',                                -- input_rdf_types
  '{}',                                -- output_tables
  'admin'),                            -- user_email
  (DEFAULT,                                 -- key
  'Embed_Input_Parts',                      -- process_name
  'pipes_config/embed_input_parts.pc.json', -- main_rules
  0,                                        -- is_rule_set
  'run_cpipes_only',                        -- devmode_code
  'cpipesSM',                               -- state_machine_name
  '{owl:Thing}',                            -- input_rdf_types
  '{}',                                     -- output_tables
  'admin')                                  -- user_email
ON CONFLICT (process_name) DO UPDATE SET main_rules = EXCLUDED.main_rules, is_rule_set = EXCLUDED.is_rule_set,
  devmode_code = EXCLUDED.devmode_code, state_machine_name = EXCLUDED.state_machine_name,
  input_rdf_types = EXCLUDED.input_rdf_types, output_tables = EXCLUDED.output_tables, user_email = EXCLUDED.user_email
;

-- Table process_input
-- Each is inserted on the columns of its unique constraint and keeps its key from one run to the next,
-- as a row that is deleted and inserted again would not: pipeline configurations hold the key
-- (2026-11-29).
INSERT INTO jetsapi."process_input" 
(key, client, org, object_type, table_name, source_type, lookback_periods, 
entity_rdf_type, key_column, status, user_email) VALUES
  (DEFAULT,    -- key
  'Any',       -- client
  '',          -- org
  'Any',       -- object_type
  'Any_Any',   -- table_name
  'file',      -- source_type
  0,           -- lookback_periods
  'owl:Thing', -- entity_rdf_type
  NULL,        -- key_column
  'created',   -- status
  'system'),   -- user_email
  (DEFAULT,                   -- key
  'JetsA',                    -- client
  '',                         -- org
  'jetsa:EmbeddedData',       -- object_type
  'JetsA_jetsa:EmbeddedData', -- table_name
  'file',                     -- source_type
  0,                          -- lookback_periods
  'owl:Thing',                -- entity_rdf_type
  NULL,                       -- key_column
  'created',                  -- status
  'system')                   -- user_email
ON CONFLICT (client, object_type, source_type, table_name, entity_rdf_type, lookback_periods) DO UPDATE SET
  org = EXCLUDED.org, key_column = EXCLUDED.key_column, status = EXCLUDED.status, user_email = EXCLUDED.user_email;

-- Table pipeline_config
DELETE FROM jetsapi."pipeline_config" WHERE "client" IN ('Any', 'JetsA');
INSERT INTO jetsapi."pipeline_config" (process_name,client,process_config_key,main_process_input_key,merged_process_input_keys,injected_process_input_keys,main_object_type,main_source_type,source_period_type,automated,rule_config_json,description,user_email) VALUES
  ('Jets_Loader',    -- process_name
   'Any',            -- client
   (SELECT key FROM jetsapi."process_config" WHERE process_name = 'Jets_Loader'),
   (SELECT key FROM jetsapi."process_input" WHERE "client" = 'Any' AND object_type = 'Any' AND table_name = 'Any_Any' AND source_type = 'file'),
   '{}',            -- merged_process_input_keys
   '{}',            -- injected_process_input_keys 
   'Any',           -- main_object_type
   'file',          -- main_source_type
   'month_period',  -- source_period_type
   1,               -- automated
   '[]',            -- rule_config_json
   'Pipeline to load files to staging table', -- description
   'system'),                                 -- user_email
  ('Embed_Input_Parts',    -- process_name
   'JetsA',                -- client
   (SELECT key FROM jetsapi."process_config" WHERE process_name = 'Embed_Input_Parts'),
   (SELECT key FROM jetsapi."process_input" WHERE "client" = 'JetsA' AND object_type = 'jetsa:EmbeddedData' AND table_name = 'JetsA_jetsa:EmbeddedData' AND source_type = 'file'),
   '{}',                           -- merged_process_input_keys
   '{}',                           -- injected_process_input_keys 
   'jetsa:EmbeddedData',           -- main_object_type
   'file',                         -- main_source_type
   'month_period',                 -- source_period_type
   1,                              -- automated
   '[]',                           -- rule_config_json
   'Pipeline to embed input parts, returns embedded data vector as json array', -- description
   'system')                       -- user_email
ON CONFLICT DO NOTHING;
