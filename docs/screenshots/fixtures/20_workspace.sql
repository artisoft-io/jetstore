-- 20_workspace.sql: the data the workspace, agent-supervision and administration
-- screens show (docs/screenshots/specs/workspace/).
--
-- Applied after 00_base.sql. Data only, and every value invented:
--
--   1. fixed dates on the configuration rows the stack loads at start-up, so
--      the screens that list them (the Workspaces registry, the configuration
--      flows, User Administration) are the same at every run;
--   2. three more user accounts, at localhost.test addresses;
--   3. two rule configurations for the client CI;
--   4. three agent change proposals, their runs, decisions and one transcript;
--   5. three incidents raised over the seeded Patient_Profile_Template runs,
--      with their hypotheses and transitions;
--   6. two detection task runs;
--   7. three rules unit test runs of jets_ws's own tests, with their checks.
--
-- Explicit keys are 20000 and above. The sequences of the tables this file
-- writes continue at 100000, so a row a spec creates through the app never
-- takes one of them.

\set ON_ERROR_STOP on
SET client_min_messages = warning;

-- ---------------------------------------------------------------------------
-- 1. Fixed dates. The configuration is loaded when the stack starts, so its
-- last_update columns hold the time of the run (client_registry, process_input,
-- process_mapping, process_config, workspace_registry, roles, users and the
-- others). They are set to 2026-01-02 08:00:00, the value 10_data.sql gives
-- source_config and pipeline_config. Rows the earlier fixtures wrote carry
-- dates in 2026-01 and are left alone.
DO $$
DECLARE
  t record;
BEGIN
  FOR t IN
    SELECT c.table_name
      FROM information_schema.columns c
      JOIN information_schema.tables tb
        ON tb.table_schema = c.table_schema AND tb.table_name = c.table_name
     WHERE c.table_schema = 'jetsapi' AND c.column_name = 'last_update'
       AND tb.table_type = 'BASE TABLE'
  LOOP
    EXECUTE format('UPDATE jetsapi.%I SET last_update = %L WHERE last_update > %L',
                   t.table_name, '2026-01-02 08:00:00', '2026-03-01');
  END LOOP;
END
$$;

-- The jets_ws registry row. The apiserver registers its active workspace when
-- it starts, after the fixtures, with no repository (the stack compiles an
-- export) and the time of the run. A trigger gives the row the repository an
-- installation registers, which Pull Workspace needs, a description, and a
-- fixed date, whenever it is written.
CREATE OR REPLACE FUNCTION public.shots_fix_workspace_registry() RETURNS trigger AS $$
BEGIN
  IF NEW.workspace_name = 'jets_ws' THEN
    NEW.workspace_uri := coalesce(nullif(NEW.workspace_uri, ''), 'https://git.localhost.test/jetstore/jets_ws.git');
    NEW.description := coalesce(nullif(NEW.description, ''), 'The example workspace: the CI client and its patient profiles');
    NEW.last_update := '2026-01-02 08:00:00';
  END IF;
  RETURN NEW;
END
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS shots_fix_workspace_registry ON jetsapi.workspace_registry;
CREATE TRIGGER shots_fix_workspace_registry BEFORE INSERT OR UPDATE ON jetsapi.workspace_registry
  FOR EACH ROW EXECUTE FUNCTION public.shots_fix_workspace_registry();
UPDATE jetsapi.workspace_registry SET workspace_uri = workspace_uri WHERE workspace_name = 'jets_ws';

-- ---------------------------------------------------------------------------
-- 2. Users, at localhost.test addresses, which the stack's email rewrite
-- (stack/user_email.sql) leaves as they are. Their passwords are not password
-- hashes, so none of them can sign in.

-- The apiserver writes the admin's row when it starts, after the fixtures,
-- with the time of the run; this trigger gives it a fixed date instead.
CREATE OR REPLACE FUNCTION public.shots_fix_admin_date() RETURNS trigger AS $$
BEGIN
  IF NEW.user_email = 'admin@localhost.test' THEN
    NEW.last_update := '2026-01-02 08:00:00';
  END IF;
  RETURN NEW;
END
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS shots_fix_admin_date ON jetsapi.users;
CREATE TRIGGER shots_fix_admin_date BEFORE INSERT OR UPDATE ON jetsapi.users
  FOR EACH ROW EXECUTE FUNCTION public.shots_fix_admin_date();

INSERT INTO jetsapi.users (user_email, name, password, encrypted_roles, is_active, last_update) VALUES
  ('dana.reyes@localhost.test',  'Dana Reyes',  'not-a-password-hash', '{ops_user}',           1, '2026-01-03 14:20:00'),
  ('kim.okafor@localhost.test',  'Kim Okafor',  'not-a-password-hash', '{knowledge_engineer}', 1, '2026-01-03 14:25:00'),
  ('lee.marsh@localhost.test',   'Lee Marsh',   'not-a-password-hash', '{}',                   0, '2026-01-12 08:40:00');

-- ---------------------------------------------------------------------------
-- 3. Rule configurations (Rules Configuration screen): per process and client,
-- the objects the rules read at the start of each session. A row names its
-- process, and its process_config key is the key the loaded configuration gave
-- that process, looked up by name: the load stops when the name finds no row.
CREATE OR REPLACE FUNCTION pg_temp.shots_process_config_key(p text) RETURNS int LANGUAGE plpgsql STABLE AS $$
DECLARE
  n bigint;
  k int;
BEGIN
  SELECT count(*), min(key) INTO n, k FROM jetsapi.process_config WHERE process_name = p;
  IF n <> 1 THEN
    RAISE EXCEPTION 'fixture: % process_config rows for process %, expected one', n, p;
  END IF;
  RETURN k;
END
$$;

INSERT INTO jetsapi.rule_configv2 (key, process_config_key, process_name, client, rule_config_json, user_email, last_update)
SELECT v.key, pg_temp.shots_process_config_key(v.process_name), v.process_name, v.client, v.rule_config_json,
       v.user_email, v.last_update::timestamp
  FROM (VALUES
  (20001, 'Patient_Profile_Template', 'CI',
   '[{"jets:key":{"value":"jets:iState","type":"text"},"rdf:type":{"value":"jets:State","type":"resource"},"jets:max_vertex_visits":{"value":"500000","type":"int"}}]',
   'admin@localhost.test', '2026-01-04 11:00:00'),
  (20002, 'Patient_Profile', 'CI',
   '[{"jets:key":{"value":"iRuleConfig001","type":"text"},"rdf:type":{"value":"cintel:RuleConfig","type":"resource"},"cintel:breakOnMemberID":{"value":"M007","type":"text"}}]',
   'admin@localhost.test', '2026-01-04 11:05:00')
  ) AS v(key, process_name, client, rule_config_json, user_email, last_update);

-- ---------------------------------------------------------------------------
-- 4. Agent change proposals (Proposals screen). Three authoring runs, each
-- with the proposal it wrote; the first has a transcript in the audit chain.
INSERT INTO jetsapi.agent_run (run_id, agent_id, agent_version, model_id, prompt_version, tier,
                               started_at, ended_at, run_status, triggered_by, domain_model_version,
                               iteration_cap, wall_clock_cap_seconds, token_spend) VALUES
  ('run_20001', 'authoring', '1.0.0', 'example-model-7b', 'authoring-v3', 'T2',
   '2026-01-06 08:00:00+00', '2026-01-06 08:04:10+00', 'completed', 'admin@localhost.test', 'jets_ws@789dd9b2', 12, 900, 18400),
  ('run_20002', 'authoring', '1.0.0', 'example-model-7b', 'authoring-v3', 'T2',
   '2026-01-06 09:10:00+00', '2026-01-06 09:13:30+00', 'completed', 'admin@localhost.test', 'jets_ws@789dd9b2', 12, 900, 15200),
  ('run_20003', 'authoring', '1.0.0', 'example-model-7b', 'authoring-v3', 'T2',
   '2026-01-08 13:00:00+00', '2026-01-08 13:02:45+00', 'completed', 'admin@localhost.test', 'jets_ws@789dd9b2', 12, 900, 9800);

INSERT INTO jetsapi.change_proposal (proposal_id, trigger, trigger_ref, affected_pipelines, rationale,
                                     generated_tests, impact_affected_assets, impact_clinical_relevance_touched,
                                     approval_state, proposal_model_version) VALUES
  ('prop_20001', 'authoring_run', 'run_20001', ARRAY['Map_PharmacyClaim'],
   E'Map_PharmacyClaim: give hc:Days_Supply a default of 30 when Days_Supply is empty.\n\n' ||
   E'No line of the delivery of 2026-01-05 is empty, but nothing guards the next one:\n' ||
   E'Patient_Profile_Template counts days of therapy from it, so an empty value counts as zero.\n\n' ||
   E'Mapping row, CI_D1_hc:PharmacyClaim:\n' ||
   E'  data_property  hc:Days_Supply\n' ||
   E'  input_column   Days_Supply\n' ||
   E'  default_value  30',
   ARRAY['map_pharmacy_claim_days_supply_default'], ARRAY['hc:PharmacyClaim', 'cintel:Patient_Profile'], true,
   'awaiting_human_approval', 'example-model-7b'),
  ('prop_20002', 'authoring_run', 'run_20002', ARRAY['Patient_Profile_Template'],
   E'lookups/diagnosis_info_lookup.csv: add the codes M5450 and M5451.\n\n' ||
   E'Run 1767778200302 of Patient_Profile_Template wrote 27 process errors, each a\n' ||
   E'DiagnosisDescriptionLookup with no row for one of these two codes.',
   ARRAY['diagnosis_lookup_m5450_m5451'], ARRAY['lookups/diagnosis_info_lookup.csv', 'cintel:Patient_Profile'], false,
   'approved', 'example-model-7b'),
  ('prop_20003', 'authoring_run', 'run_20003', ARRAY['Patient_Profile_Template'],
   E'Patient_Profile_Template: lower jets:max_vertex_visits from 1000000 to 1000.',
   ARRAY[]::text[], ARRAY['cintel:Patient_Profile'], false,
   'rejected', 'example-model-7b');

INSERT INTO jetsapi.approval_event (approval_event_id, run_ref, subject_ref, from_state, to_state, actor,
                                    tier_at_event, decided_at, decision_rationale) VALUES
  ('apr_20001', 'run_20001', 'prop_20001', 'draft', 'validated', 'authoring', 'T2', '2026-01-06 08:04:00+00', 'generated test passes'),
  ('apr_20002', 'run_20001', 'prop_20001', 'validated', 'agent_reviewed', 'authoring', 'T2', '2026-01-06 08:04:05+00', 'review found no other mapping of hc:Days_Supply'),
  ('apr_20003', 'run_20001', 'prop_20001', 'agent_reviewed', 'awaiting_human_approval', 'authoring', 'T2', '2026-01-06 08:04:10+00', 'touches a column the profile reads'),
  ('apr_20004', 'run_20002', 'prop_20002', 'draft', 'validated', 'authoring', 'T2', '2026-01-06 09:13:20+00', 'generated test passes'),
  ('apr_20005', 'run_20002', 'prop_20002', 'validated', 'agent_reviewed', 'authoring', 'T2', '2026-01-06 09:13:25+00', NULL),
  ('apr_20006', 'run_20002', 'prop_20002', 'agent_reviewed', 'awaiting_human_approval', 'authoring', 'T2', '2026-01-06 09:13:30+00', NULL),
  ('apr_20007', 'run_20002', 'prop_20002', 'awaiting_human_approval', 'approved', 'kim.okafor@localhost.test', 'T2', '2026-01-07 10:02:00+00', 'Same cleansing as NDC; fine.'),
  ('apr_20008', 'run_20003', 'prop_20003', 'draft', 'validated', 'authoring', 'T2', '2026-01-08 13:02:30+00', NULL),
  ('apr_20009', 'run_20003', 'prop_20003', 'validated', 'agent_reviewed', 'authoring', 'T2', '2026-01-08 13:02:40+00', NULL),
  ('apr_20010', 'run_20003', 'prop_20003', 'agent_reviewed', 'awaiting_human_approval', 'authoring', 'T2', '2026-01-08 13:02:45+00', NULL),
  ('apr_20011', 'run_20003', 'prop_20003', 'awaiting_human_approval', 'rejected', 'kim.okafor@localhost.test', 'T2', '2026-01-08 15:30:00+00', 'Too low for 22 members; no generated test.');

-- The first run's transcript. The table's trigger numbers each event and
-- chains its hash to the one before, so the screen can verify the chain.
INSERT INTO jetsapi.agent_audit (run_id, seq, event_type, actor, tier, tool_name, payload, created_at) VALUES
  ('run_20001', 0, 'intent', 'authoring', 'T2', NULL,
   '{"goal": "Guard hc:Days_Supply against an empty Days_Supply in CI pharmacy claims"}', '2026-01-06 08:00:00+00'),
  ('run_20001', 0, 'tool_call', 'authoring', 'T2', 'query',
   '{"sql": "SELECT count(*) FROM \"CI_D1_hc:PharmacyClaim\" WHERE coalesce(\"Days_Supply\", '''') = ''''", "rows": 1, "result": {"count": 0}}', '2026-01-06 08:01:10+00'),
  ('run_20001', 0, 'tool_call', 'authoring', 'T2', 'read_mapping',
   '{"table_name": "CI_D1_hc:PharmacyClaim", "data_property": "hc:Days_Supply", "default_value": null}', '2026-01-06 08:02:00+00'),
  ('run_20001', 0, 'decision', 'authoring', 'T2', NULL,
   '{"proposal_id": "prop_20001", "change": "default_value 30 on hc:Days_Supply"}', '2026-01-06 08:03:30+00'),
  ('run_20001', 0, 'outcome', 'authoring', 'T2', NULL,
   '{"proposal_id": "prop_20001", "state": "awaiting_human_approval"}', '2026-01-06 08:04:10+00');

-- ---------------------------------------------------------------------------
-- 5. Incidents (Incidents screen), over the seeded Patient_Profile_Template
-- runs of 00_base.sql: the two failed (one stopped by the kill switch) and the one with errors.
-- Each row is what shadow triage writes over these rows (jets/agentic/shadow),
-- but for its key, its times and the walk-through of inc_20003 below.
-- Run 113's worker of shard 0 failed at step 3, reading the stage files of
-- Eligibility.sharded: locus worker_failed, localised to that step and shard,
-- and so step_label_ambiguous. The ranker writes three hypotheses for it, one
-- for each cause class the cause mapping lets worker_failed carry. Run 114 was
-- stopped at step 2 by the kill switch, so its node is interrupted, which is
-- terminal and is not failed: neither worker_failed nor worker_not_terminated is
-- present. What its record does show is that step 3, Eligibility.sharded, which
-- the three runs before it ran, has no worker row: locus step_never_started,
-- naming that step (and so step_label_ambiguous), with history_truncated because
-- its 30 day baseline reaches back before the oldest worker row. No cause class
-- maps that locus, so the incident has no hypothesis and stays at triaged; the
-- triage classifier finds just this over these rows (shadow_triage -session
-- 1767949200304 -dry-run). Run 112 stored 27 process errors under one code:
-- locus per_record_failures_reported, one incident for that code.
-- Every incident has shadow_triage's defaults, severity info and model version
-- 0.1.0, and the key of its run condition: client, process, main input source
-- and the start of its run. Each condition holds its own run only, since the
-- next run has the finding absent. The classifier is no agent run, so no
-- incident names one, and its transitions are recorded as triage@1, rationale
-- the finding's basis, then the ranking's.
-- inc_20003 is not as triage left it. Triage would have triaged it and
-- diagnosed it with four hypotheses; here a person triaged it, diagnosed it,
-- and took it through remediation to verified, so the screen has an
-- adjudicated incident. That walk-through is also why the shadow-mode
-- attestation does not hold (section 6).
-- The two failed runs' incidents are raised by the shadow
-- triage of the scheduled detection task of section 6, at 12:00 UTC on
-- 2026-01-09: a 26 hour window from 10:00 the day before, which holds both
-- runs (started 2026-01-08 10:30 and 2026-01-09 09:00), so each incident is
-- detected after its run ended. The run with errors' incident is detected at
-- 11:00 on 2026-01-07, after that run ended at 09:34.
INSERT INTO jetsapi.incident (incident_id, incident_session_id, incident_run_ref, incident_detected_at,
                              incident_locus, classification, severity, status, incident_step_ref,
                              incident_shard_ref, incident_confounders, incident_model_version,
                              incident_error_code, incident_client, incident_process_name, incident_anchor_start_time,
                              incident_source_client, incident_source_org, incident_source_object_type) VALUES
  ('inc_20001', '1767868200303', NULL, '2026-01-09 12:01:00+00',
   'worker_failed', NULL, 'info', 'diagnosed', 'Eligibility.sharded', 0, ARRAY['step_label_ambiguous'], '0.1.0',
   NULL, 'CI', 'Patient_Profile_Template', '2026-01-08 10:30:00+00', 'CI', '', 'hc:Eligibility'),
  ('inc_20002', '1767949200304', NULL, '2026-01-09 12:01:10+00',
   'step_never_started', NULL, 'info', 'triaged', 'Eligibility.sharded', NULL, ARRAY['history_truncated', 'step_label_ambiguous'], '0.1.0',
   NULL, 'CI', 'Patient_Profile_Template', '2026-01-09 09:00:00+00', 'CI', '', 'hc:Eligibility'),
  ('inc_20003', '1767778200302', NULL, '2026-01-07 11:00:00+00',
   'per_record_failures_reported', 'source_content_change', 'info', 'verified', NULL, NULL, ARRAY[]::text[], '0.1.0',
   'jetrules: uncatalogued', 'CI', 'Patient_Profile_Template', '2026-01-07 09:30:00+00', 'CI', '', 'hc:Eligibility');

-- Triage stores the verdict of every run locus, and of every error code, for
-- each live run it classifies: run 112 at 11:00 on 2026-01-07, runs 113 and 114
-- in the scheduled task, and the three Map runs and run 111 in the manual task
-- (section 6), which leaves the rows of runs 112 to 114 as they were. Run 112's
-- code reads as jetrules: uncatalogued (the rule's message is in no catalogue).
INSERT INTO jetsapi.run_finding (session_id, locus, error_code, verdict, stored_rows, classifier_ref, classified_at) VALUES
  ('1767778200302', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'per_record_failures_reported', '', 'present', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'per_record_failures_reported', 'jetrules: uncatalogued', 'present', 27, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'sink_failed_under_completed_worker', '', 'absent', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'step_never_started', '', 'not_evaluable', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'worker_failed', '', 'absent', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767778200302', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-07 11:00:00+00'),
  ('1767868200303', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'per_record_failures_reported', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'sink_failed_under_completed_worker', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'step_never_started', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'worker_failed', '', 'present', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767868200303', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:00+00'),
  ('1767949200304', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'per_record_failures_reported', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'sink_failed_under_completed_worker', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'step_never_started', '', 'present', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'worker_failed', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767949200304', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-09 12:01:10+00'),
  ('1767604500201', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'per_record_failures_reported', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'sink_failed_under_completed_worker', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'step_never_started', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'worker_failed', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604500201', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'per_record_failures_reported', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'sink_failed_under_completed_worker', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'step_never_started', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'worker_failed', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604560202', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'per_record_failures_reported', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'sink_failed_under_completed_worker', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'step_never_started', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'worker_failed', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767604620203', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'main_input_empty', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'per_record_failures_reported', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'per_record_failures_unreportable', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'rows_lost_silently', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'run_not_started', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'sink_failed_under_completed_worker', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'step_never_started', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'worker_failed', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'worker_not_terminated', '', 'absent', NULL, 'triage@1', '2026-01-10 08:32:00+00'),
  ('1767608400301', 'written_not_arrived', '', 'not_evaluable', NULL, 'triage@1', '2026-01-10 08:32:00+00');

INSERT INTO jetsapi.hypothesis (hypothesis_id, hypothesis_incident_ref, cause, cause_category, confidence, rank,
                                supporting_evidence, contradicting_evidence, hypothesis_locus, basis) VALUES
  ('hyp_20001', 'inc_20001', 'infrastructure_failure, inferred from locus worker_failed — the cause mapping lists worker_failed among the loci that can carry this class',
   'infrastructure_failure', 0.3333333333333333, 1,
   '[{"statement": "triage found locus worker_failed present for session 1767868200303: 1 of 4 worker rows of session \"1767868200303\" are at ''failed''; 1 carry an error_message. That column is strings.Join(processingErrors, \",\") with eight append sites feeding it and no escaping, and the messages contain commas, so it cannot be split back into the errors that made it: 1 comma-separated segments is an upper bound on how many things went wrong and not a count of them. No column of the row carries a class, and jets/compute_pipes constructs 984 distinct errors that all arrive here as text", "source": "run_telemetry", "source_ref": "1767868200303/worker_failed (triage@1)"},
     {"statement": "the run header carries 112 characters of failure_details, one of whose four undeclared shapes is the decoded ECS StoppedReason; which of the decoder''s arms produced it is not recorded", "source": "run_telemetry", "source_ref": "1767868200303: pipeline_execution_status.failure_details"}]',
   '[{"statement": "the execution record''s ability to evidence infrastructure_failure is \"coarse\": the ECS StoppedReason arm of the decoder is real and which of its four arms fired is not recorded, and locus worker_not_terminated collapses a killed task, an out-of-memory kill, a lost node and a hung read into one observation", "source": "code_inspection", "source_ref": "jets/agentic/rca cause mapping"},
     {"statement": "step_label_ambiguous: the comparison behind this locus is bounded, so it does not exclude an explanation other than infrastructure_failure", "source": "detector_confounder", "source_ref": "triage finding triage@1: step_label_ambiguous at 1767868200303/worker_failed"},
     {"statement": "the cause mapping says this class can also be carried by locus run_not_started, and that locus was evaluated and does not hold: the run header of session \"1767868200303\" is terminal at \"failed\" and the run has 4 worker rows, so it started", "source": "run_telemetry", "source_ref": "1767868200303/run_not_started"},
     {"statement": "the cause mapping says this class can also be carried by locus worker_not_terminated, and that locus was evaluated and does not hold: all 4 worker rows of session \"1767868200303\" reached a terminal state under a header at \"failed\"", "source": "run_telemetry", "source_ref": "1767868200303/worker_not_terminated"}]',
   'worker_failed', '{"supporting_count": 2, "contradicting_count": 4, "evidenceability": "coarse"}'),
  ('hyp_20002', 'inc_20001', 'transport_failure, inferred from locus worker_failed — the cause mapping lists worker_failed among the loci that can carry this class',
   'transport_failure', 0.16666666666666666, 2,
   '[{"statement": "triage found locus worker_failed present for session 1767868200303: 1 of 4 worker rows of session \"1767868200303\" are at ''failed''; 1 carry an error_message. That column is strings.Join(processingErrors, \",\") with eight append sites feeding it and no escaping, and the messages contain commas, so it cannot be split back into the errors that made it: 1 comma-separated segments is an upper bound on how many things went wrong and not a count of them. No column of the row carries a class, and jets/compute_pipes constructs 984 distinct errors that all arrive here as text", "source": "run_telemetry", "source_ref": "1767868200303/worker_failed (triage@1)"}]',
   '[{"statement": "the execution record''s ability to evidence transport_failure is \"coarse\": the text reaches failure_details or an error_message and the class does not, and the one machine-readable class the platform computes is discarded before the database; locus written_not_arrived is the only structural instrument and it is a check against S3 or Postgres rather than a query", "source": "code_inspection", "source_ref": "jets/agentic/rca cause mapping"},
     {"statement": "step_label_ambiguous: the comparison behind this locus is bounded, so it does not exclude an explanation other than transport_failure", "source": "detector_confounder", "source_ref": "triage finding triage@1: step_label_ambiguous at 1767868200303/worker_failed"},
     {"statement": "the cause mapping says this class can also be carried by locus run_not_started, and that locus was evaluated and does not hold: the run header of session \"1767868200303\" is terminal at \"failed\" and the run has 4 worker rows, so it started", "source": "run_telemetry", "source_ref": "1767868200303/run_not_started"},
     {"statement": "the cause mapping says this class can also be carried by locus sink_failed_under_completed_worker, and that locus could not be evaluated at all, so the case for this class is bounded rather than complete: jetsapi.pipeline_execution_channel_details is deployed and holds no row for session \"1767868200303\". Three things produce that and the record separates none of them: a run whose workers reported no writer results at all, a child insert whose error InsertChannelExecutionDetails logged while its caller carried on, and a run that predates the migration. Only the third is ruled out here", "source": "run_telemetry", "source_ref": "1767868200303/sink_failed_under_completed_worker"},
     {"statement": "the cause mapping says this class can also be carried by locus written_not_arrived, and that locus could not be evaluated at all, so the case for this class is bounded rather than complete: session \"1767868200303\" has 0 channel-detail rows naming a physical output_location and 0 naming none. Whether the data is there is a check against S3 or a database rather than a query over jetsapi, and this package does not make it. Two things would qualify the check if it were made: an empty output_location under a known output_type means the sink has no physical location — a memory channel never leaves the process — and must not be read as a lost write; and a later run of the same session overwrites the stage prefix, so *absent* and *superseded* are the same observation", "source": "run_telemetry", "source_ref": "1767868200303/written_not_arrived"}]',
   'worker_failed', '{"supporting_count": 1, "contradicting_count": 5, "evidenceability": "coarse"}'),
  ('hyp_20003', 'inc_20001', 'transformation_defect, inferred from locus worker_failed — the cause mapping lists worker_failed among the loci that can carry this class',
   'transformation_defect', 0.16666666666666666, 3,
   '[{"statement": "triage found locus worker_failed present for session 1767868200303: 1 of 4 worker rows of session \"1767868200303\" are at ''failed''; 1 carry an error_message. That column is strings.Join(processingErrors, \",\") with eight append sites feeding it and no escaping, and the messages contain commas, so it cannot be split back into the errors that made it: 1 comma-separated segments is an upper bound on how many things went wrong and not a count of them. No column of the row carries a class, and jets/compute_pipes constructs 984 distinct errors that all arrive here as text", "source": "run_telemetry", "source_ref": "1767868200303/worker_failed (triage@1)"}]',
   '[{"statement": "the execution record''s ability to evidence transformation_defect is \"coarse\": the locus yes, the cause coarsely: the StepRegression detector establishes that this step used to work, and a run now names a workspace and a compiled version, which that version now pairs with a commit — so two runs of the same step under different versions are distinguishable and what changed inside a version is not. **The join is through a read that is known wrong**: four call sites resolve the workspace version as MAX(version) with no workspace predicate, so a deployment with two workspaces can stamp a run with the other one''s version", "source": "code_inspection", "source_ref": "jets/agentic/rca cause mapping"},
     {"statement": "step_label_ambiguous: the comparison behind this locus is bounded, so it does not exclude an explanation other than transformation_defect", "source": "detector_confounder", "source_ref": "triage finding triage@1: step_label_ambiguous at 1767868200303/worker_failed"},
     {"statement": "the cause mapping says this class can also be carried by locus worker_not_terminated, and that locus was evaluated and does not hold: all 4 worker rows of session \"1767868200303\" reached a terminal state under a header at \"failed\"", "source": "run_telemetry", "source_ref": "1767868200303/worker_not_terminated"},
     {"statement": "the cause mapping says this class can also be carried by locus rows_lost_silently, and that locus was evaluated and does not hold: 3 of 4 worker rows of session \"1767868200303\" completed with both counts set, and none that read at least 1000 rows emitted less than 50% of its step''s median ratio over the step''s last 10 runs, or, for a step with fewer than 3 prior runs, less than 50% of what it read (volume_collapse@2)", "source": "run_telemetry", "source_ref": "1767868200303/rows_lost_silently"},
     {"statement": "the cause mapping says this class can also be carried by locus per_record_failures_reported, and that locus was evaluated and does not hold: jetsapi.process_errors holds no row for session \"1767868200303\". That is a weaker statement than it looks: the table is optional, and locus per_record_failures_unreportable is the case where a failing operator had no error channel to report through at all", "source": "run_telemetry", "source_ref": "1767868200303/per_record_failures_reported"}]',
   'worker_failed', '{"supporting_count": 1, "contradicting_count": 5, "evidenceability": "coarse"}');

INSERT INTO jetsapi.incident_event (incident_event_id, event_incident_ref, from_status, to_status, event_actor,
                                    event_actor_kind, transitioned_at, event_run_ref, classification_before,
                                    classification_after, transition_rationale) VALUES
  ('ie_20001', 'inc_20001', 'detected', 'triaged', 'triage@1', 'agent', '2026-01-09 12:01:00+00', NULL, NULL, NULL,
   '1 of 4 worker rows of session "1767868200303" are at ''failed''; 1 carry an error_message. That column is strings.Join(processingErrors, ",") with eight append sites feeding it and no escaping, and the messages contain commas, so it cannot be split back into the errors that made it: 1 comma-separated segments is an upper bound on how many things went wrong and not a count of them. No column of the row carries a class, and jets/compute_pipes constructs 984 distinct errors that all arrive here as text'),
  ('ie_20002', 'inc_20001', 'triaged', 'diagnosed', 'triage@1', 'agent', '2026-01-09 12:01:00.001+00', NULL, NULL, NULL,
   'rca@1 ranked 3 hypotheses for session 1767868200303. 1 locus/loci are present (worker_failed), and each was mapped to the cause classes the cause mapping lists as able to carry it. 6 of the loci could not be evaluated (step_never_started, sink_failed_under_completed_worker, per_record_failures_unreportable, written_not_arrived, delivery_overdue, delivery_departs_profile), so every class whose only evidence position is among them has not been ruled out — it has not been looked at. 2 of the ten cause classes are attached to no locus at all in the cause mapping (dependency_failure, capacity_or_cost_deviation) and can therefore never be emitted by this floor, whatever the run did. A further 1 are attached to a locus and answered "no" in the cause mapping''s evidenceability column (source_delivery_failure at run_not_started): those are emitted where their locus fires and carry the cause mapping''s own reason as evidence against themselves, which is how a class the record cannot support is put in front of a reader rather than hidden from one. No anomaly rows were supplied for this session, so no detector''s confounders entered the case against; jetsapi.anomaly is deployed only where `update_db -migrateDb` has run. No model was consulted.'),
  ('ie_20003', 'inc_20002', 'detected', 'triaged', 'triage@1', 'agent', '2026-01-09 12:01:10+00', NULL, NULL, NULL,
   '1 of the 4 steps of CI/Patient_Profile_Template/hc:Eligibility, main input source CI//hc:Eligibility, with at least 3 prior runs, and on at least one of the source''s last 3, have no worker row in session "1767949200304": Eligibility.sharded (3 prior runs, last seen 2026-01-08T10:31:49Z). The record cannot tell that from three other things: a conditional step whose `when` did not fire, a step that is not in the configuration this run used, and a step whose label collides with another''s. The second is not checked here: the run''s header records the workspace version it ran under, stamped when the run was inserted, but a version marks the whole workspace rather than this step''s configuration, the baseline does not compare it, and the confounder vocabulary has no member for it'),
  ('ie_20004', 'inc_20003', 'detected', 'triaged', 'admin@localhost.test', 'human', '2026-01-07 11:30:00+00', NULL, NULL, NULL,
   '27 process errors, each a diagnosis code missing from the lookup'),
  ('ie_20005', 'inc_20003', 'triaged', 'diagnosed', 'admin@localhost.test', 'human', '2026-01-07 11:35:00+00', NULL, NULL, 'source_content_change',
   'Codes M5450 and M5451 are new in this delivery'),
  ('ie_20006', 'inc_20003', 'diagnosed', 'remediation_proposed', 'admin@localhost.test', 'human', '2026-01-07 11:40:00+00', NULL, NULL, NULL,
   'Add the two codes to the diagnosis lookup'),
  ('ie_20007', 'inc_20003', 'remediation_proposed', 'awaiting_approval', 'admin@localhost.test', 'human', '2026-01-07 11:41:00+00', NULL, NULL, NULL, NULL),
  ('ie_20008', 'inc_20003', 'awaiting_approval', 'remediating', 'admin@localhost.test', 'human', '2026-01-07 14:00:00+00', NULL, NULL, NULL, NULL),
  ('ie_20009', 'inc_20003', 'remediating', 'resolved', 'admin@localhost.test', 'human', '2026-01-08 09:00:00+00', NULL, NULL, NULL,
   'Lookup updated and the workspace compiled'),
  ('ie_20010', 'inc_20003', 'resolved', 'verified', 'admin@localhost.test', 'human', '2026-01-08 09:30:00+00', NULL, NULL, NULL,
   'The next run had no process error');

-- ---------------------------------------------------------------------------
-- 6. Detection task runs (Detection screen): one scheduled, one started from
-- the screen. Each task runs anomaly detection, then the feed checks, then
-- shadow triage. The schedule is at 12:00 UTC (section 5 says why).
--
-- Each summary is what its command writes over these fixtures' rows for its
-- window, which starts the window's length before the command started (since):
--   - the scheduled task, from 2026-01-08 10:00: runs 113 and 114, whose 7
--     worker rows anomaly detection reads, against 13 step baselines from the 30
--     days before; shadow triage classifies the 2 runs and raises inc_20001 and
--     inc_20002;
--   - the manual task, from 2026-01-03 08:31: the three Map runs and runs 111 to
--     114 (115 and 116 start later that day), 27 worker rows and no baseline,
--     since nothing ran in the 30 days before; shadow triage classifies the 7
--     runs and finds the three incidents of section 5 already raised.
-- Neither anomaly detection finds an anomaly, and the feed checks find the six
-- feeds of the three clients' source configurations unprofiled. The census has
-- every locus, as the command writes it. The shadow-mode attestation does not
-- hold over these rows, because a person moved inc_20003 through remediation to
-- verified: so each shadow triage writes its summary with the attestation's
-- report, then exits failed, which is the task's exit. One thing is not what the
-- command would write: the feed checks' per-detector coverage is left empty (the
-- screen does not show it).
INSERT INTO jetsapi.agentic_detection_run (key, task_ref, command, trigger, requested_by, status, since_window,
                                           requested_at, started_at, finished_at, summary, error_message, last_update) VALUES
  (20001, 'task-20001', 'anomaly_detect', 'schedule', '', 'ok', '26h',
   NULL, '2026-01-09 12:00:05', '2026-01-09 12:00:40',
   '{"dryRun": false, "since": "2026-01-08T10:00:05Z", "purgeRegime": "header-outlives-detail", "channelDetails": true, "workerRows": 7, "headerlessWorkerRows": 0, "truncated": false, "baselineRead": true, "baselines": 13, "volumeSteps": 0, "anomaliesFound": 0, "anomaliesWritten": 0, "anomaliesAlreadyRecorded": 0, "byDetector": {}}',
   '', '2026-01-09 12:00:40'),
  (20005, 'task-20001', 'feed_detect', 'schedule', '', 'ok', '26h',
   NULL, '2026-01-09 12:00:40', '2026-01-09 12:00:41',
   '{"dryRun": false, "mode": "window", "since": "2026-01-08T10:00:40Z", "asOf": "2026-01-09T12:00:40Z", "steps": 1, "clients": 3, "profiledFeeds": 0, "unprofiledFeeds": 6, "anomaliesFound": 0, "anomaliesWritten": 0, "anomaliesAlreadyRecorded": 0, "claimSetSummariesWritten": 0, "claimSetDeliveriesMarkedJudged": 0, "lateSince": "2025-12-09T10:00:40Z", "byDetector": {}, "coverage": []}',
   '', '2026-01-09 12:00:41'),
  (20002, 'task-20001', 'shadow_triage', 'schedule', '', 'failed', '26h',
   NULL, '2026-01-09 12:00:41', '2026-01-09 12:01:20',
   '{"dryRun": false, "attestOnly": false, "since": "2026-01-08T10:00:41Z", "purgeRegime": "header-outlives-detail", "channelDetails": true, "runsClassified": 2, "feedSessionsSelected": 0, "incidentsWritten": 2, "hypothesesWritten": 3, "alreadyRaised": 0, "groupedIntoABurst": 0, "sentinelSkipped": 0, "unmappedLoci": ["step_never_started"], "census": {"delivery_departs_profile": {"present": 0, "absent": 0, "notEvaluable": 2}, "delivery_overdue": {"present": 0, "absent": 0, "notEvaluable": 2}, "job_failed": {"present": 0, "absent": 0, "notEvaluable": 2}, "main_input_empty": {"present": 0, "absent": 2, "notEvaluable": 0}, "per_record_failures_reported": {"present": 0, "absent": 2, "notEvaluable": 0}, "per_record_failures_unreportable": {"present": 0, "absent": 0, "notEvaluable": 2}, "rows_lost_silently": {"present": 0, "absent": 2, "notEvaluable": 0}, "run_not_started": {"present": 0, "absent": 2, "notEvaluable": 0}, "sink_failed_under_completed_worker": {"present": 0, "absent": 0, "notEvaluable": 2}, "step_never_started": {"present": 1, "absent": 0, "notEvaluable": 1}, "worker_failed": {"present": 1, "absent": 1, "notEvaluable": 0}, "worker_not_terminated": {"present": 0, "absent": 2, "notEvaluable": 0}, "written_not_arrived": {"present": 0, "absent": 0, "notEvaluable": 2}}, "feedsAssessedForProposals": 0, "proposalsDrafted": 0, "proposalsAlreadyRecorded": 0, "attestationRead": true, "attestationHeld": false, "attestation": "shadow-mode attestation: DOES NOT HOLD\n  population: 3 incidents, 10 recorded transitions\n      triaged                1\n      diagnosed              1\n      verified               1\n  no remediation exists:                  0 rows in jetsapi.remediation\n  no incident ever entered an acting status: 5 transitions into [remediation_proposed awaiting_approval remediating resolved verified closed]\n  no incident is at one now:              1\n  every status is explained by its own history: 0 unexplained\n  no agent adjudicated its own work:      0 agent transitions into [verified reclassified suppressed_as_benign]\n  change proposals an incident triggered: 0, of which 0 still in draft\n  every such proposal''s state is explained by a recorded decision: 0 unexplained\n  bound: jetsapi.incident_event has no append-only trigger, and a transition is hash-chained only where the incident names an AgentRun. A deterministic classifier is not one, so these rows are durable and attributable and are not tamper-evident.\n"}',
   'the record does not show that nothing acted', '2026-01-09 12:01:20'),
  (20003, 'task-20003', 'anomaly_detect', 'manual', 'admin@localhost.test', 'ok', '168h',
   '2026-01-10 08:30:00', '2026-01-10 08:31:10', '2026-01-10 08:31:50',
   '{"dryRun": false, "since": "2026-01-03T08:31:10Z", "purgeRegime": "header-outlives-detail", "channelDetails": true, "workerRows": 27, "headerlessWorkerRows": 0, "truncated": false, "baselineRead": true, "baselines": 0, "volumeSteps": 0, "anomaliesFound": 0, "anomaliesWritten": 0, "anomaliesAlreadyRecorded": 0, "byDetector": {}}',
   '', '2026-01-10 08:31:50'),
  (20006, 'task-20003', 'feed_detect', 'manual', 'admin@localhost.test', 'ok', '168h',
   '2026-01-10 08:30:00', '2026-01-10 08:31:50', '2026-01-10 08:31:51',
   '{"dryRun": false, "mode": "window", "since": "2026-01-03T08:31:50Z", "asOf": "2026-01-10T08:31:50Z", "steps": 1, "clients": 3, "profiledFeeds": 0, "unprofiledFeeds": 6, "anomaliesFound": 0, "anomaliesWritten": 0, "anomaliesAlreadyRecorded": 0, "claimSetSummariesWritten": 0, "claimSetDeliveriesMarkedJudged": 0, "lateSince": "2025-12-04T08:31:50Z", "byDetector": {}, "coverage": []}',
   '', '2026-01-10 08:31:51'),
  (20004, 'task-20003', 'shadow_triage', 'manual', 'admin@localhost.test', 'failed', '168h',
   '2026-01-10 08:30:00', '2026-01-10 08:31:51', '2026-01-10 08:32:30',
   '{"dryRun": false, "attestOnly": false, "since": "2026-01-03T08:31:51Z", "purgeRegime": "header-outlives-detail", "channelDetails": true, "runsClassified": 7, "feedSessionsSelected": 0, "incidentsWritten": 0, "hypothesesWritten": 0, "alreadyRaised": 3, "groupedIntoABurst": 0, "sentinelSkipped": 0, "unmappedLoci": ["step_never_started"], "census": {"delivery_departs_profile": {"present": 0, "absent": 0, "notEvaluable": 7}, "delivery_overdue": {"present": 0, "absent": 0, "notEvaluable": 7}, "job_failed": {"present": 0, "absent": 0, "notEvaluable": 7}, "main_input_empty": {"present": 0, "absent": 7, "notEvaluable": 0}, "per_record_failures_reported": {"present": 1, "absent": 6, "notEvaluable": 0}, "per_record_failures_unreportable": {"present": 0, "absent": 0, "notEvaluable": 7}, "rows_lost_silently": {"present": 0, "absent": 7, "notEvaluable": 0}, "run_not_started": {"present": 0, "absent": 7, "notEvaluable": 0}, "sink_failed_under_completed_worker": {"present": 0, "absent": 2, "notEvaluable": 5}, "step_never_started": {"present": 1, "absent": 0, "notEvaluable": 6}, "worker_failed": {"present": 1, "absent": 6, "notEvaluable": 0}, "worker_not_terminated": {"present": 0, "absent": 7, "notEvaluable": 0}, "written_not_arrived": {"present": 0, "absent": 0, "notEvaluable": 7}}, "feedsAssessedForProposals": 0, "proposalsDrafted": 0, "proposalsAlreadyRecorded": 0, "attestationRead": true, "attestationHeld": false, "attestation": "shadow-mode attestation: DOES NOT HOLD\n  population: 3 incidents, 10 recorded transitions\n      triaged                1\n      diagnosed              1\n      verified               1\n  no remediation exists:                  0 rows in jetsapi.remediation\n  no incident ever entered an acting status: 5 transitions into [remediation_proposed awaiting_approval remediating resolved verified closed]\n  no incident is at one now:              1\n  every status is explained by its own history: 0 unexplained\n  no agent adjudicated its own work:      0 agent transitions into [verified reclassified suppressed_as_benign]\n  change proposals an incident triggered: 0, of which 0 still in draft\n  every such proposal''s state is explained by a recorded decision: 0 unexplained\n  bound: jetsapi.incident_event has no append-only trigger, and a transition is hash-chained only where the incident names an AgentRun. A deterministic classifier is not one, so these rows are durable and attributable and are not tamper-evident.\n"}',
   'the record does not show that nothing acted', '2026-01-10 08:32:30');

-- ---------------------------------------------------------------------------
-- 7. Rules unit test runs (Rules Unit Tests flow) of three of jets_ws's tests.
INSERT INTO jetsapi.rules_unit_test_execution (key, workspace_name, test_path, test_name, engine, legacy_mode, status,
                                               reason, load_ms, run_ms, duration_ms, sessions, loops, log, user_email, last_update) VALUES
  (20001, 'jets_ws', 'jet_rules/unit_tests/salience_shared_consequent/salience_shared_consequent.tst.json',
   'salience, shared consequent', 'native', 'fixed', 'pass', '', 41, 3, 52, 1, 1,
   'session one: 3 checks, 3 passed', 'admin@localhost.test', '2026-01-04 15:10:00'),
  (20002, 'jets_ws', 'jet_rules/unit_tests/retraction_defect1/retraction_defect1.tst.json',
   'retraction defect 1', 'native', 'fixed', 'pass', '', 38, 4, 50, 2, 1,
   E'session control: 1 check, 1 passed\nsession withdrawn: 1 check, 1 passed', 'admin@localhost.test', '2026-01-04 15:10:05'),
  (20003, 'jets_ws', 'jet_rules/unit_tests/salience_shared_consequent/salience_shared_consequent.tst.json',
   'salience, shared consequent', 'native', 'fixed', 'fail', '1 of 3 checks failed', 40, 3, 51, 1, 1,
   'session one: 3 checks, 2 passed, 1 failed', 'admin@localhost.test', '2026-01-04 14:55:00');

INSERT INTO jetsapi.rules_unit_test_check (key, execution_key, session_name, kind, "check", outcome, found, engine) VALUES
  (20001, 20001, 'one', 'expected', '{"s":"main1","p":"ut_ssal:value","o":{"value":"7","type":"int"}}', 'pass', '7', ''),
  (20002, 20001, 'one', 'expected', '{"s":"main1","p":"ut_ssal:late","o":{"value":"7","type":"int"}}', 'pass', '7', ''),
  (20003, 20001, 'one', 'expected', '{"s":"main1","p":"ut_ssal:count","o":{"value":"1","type":"int"}}', 'pass', '1', ''),
  (20004, 20003, 'one', 'expected', '{"s":"main1","p":"ut_ssal:value","o":{"value":"7","type":"int"}}', 'pass', '7', ''),
  (20005, 20003, 'one', 'expected', '{"s":"main1","p":"ut_ssal:late","o":{"value":"7","type":"int"}}', 'pass', '7', ''),
  (20006, 20003, 'one', 'expected', '{"s":"main1","p":"ut_ssal:count","o":{"value":"1","type":"int"}}', 'fail', '0', '');

-- ---------------------------------------------------------------------------
-- The sequences of the tables above continue at 100000.
DO $$
BEGIN
  PERFORM setval(pg_get_serial_sequence('jetsapi.' || t, 'key'), 100000)
     FROM unnest(ARRAY['rule_configv2', 'agentic_detection_run', 'rules_unit_test_execution',
                       'rules_unit_test_check', 'runbook_run', 'runbook_step_run']) AS t;
END
$$;
