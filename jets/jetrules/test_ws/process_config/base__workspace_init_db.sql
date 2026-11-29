-- Process Specific Jets Database Init Script

-- Define the ObjectType of the workspace with corresponding Domain Class
-- TestLookup and TestLooping were the object types of two processes of the server
-- path, removed in release 3.1.0; the DELETE clears them from an older database.
DELETE FROM jetsapi.object_type_registry WHERE object_type IN 
('TestLookup', 'TestLooping', 'HF_Person', 'FW_Thing', 'CSV_Thing');
INSERT INTO jetsapi.object_type_registry 
  (object_type,       entity_rdf_type,    domain_key_object_types,    details) VALUES
  ('HF_Person',         'hf:Person',        '{HF_Person}',           'Test CPIPES UC'),
  ('FW_Thing',          'fw:Thing',         '{FW_Thing}',            'Test CPIPES UC'),
  ('CSV_Thing',         'fw:Thing',         '{CSV_Thing}',           'Test CPIPES UC')
ON CONFLICT DO NOTHING 
;

-- Define the Domain Key associated with the persisted class
-- domain_keys_json provides the column names for computing the composite key associated with the object_type
-- domain_keys_json is needed for Domain Class created from the rules (e.g. scorecards)
-- Note: All output tables should have domain key associated with the process main object type
-- NOTE jetsapi.domain_keys_registry.entity_rdf_type SHOULD BE  CALLED:
--      jetsapi.domain_keys_registry.table_name (which is the same for domain_table but not for alias_table_name)
DELETE FROM jetsapi.domain_keys_registry WHERE entity_rdf_type IN 
('tl:Patient', 'lp:Person', 'hf:Person', 'fw:Thing');
INSERT INTO jetsapi.domain_keys_registry 
  (entity_rdf_type,   object_types,        domain_keys_json) VALUES
  ('hf:Person',      '{"HF_Person"}',              '{"HF_Person":"jets:key","jets:hashing_override":"none"}'),
  ('fw:Thing',       '{"FW_Thing","CSV_Thing"}',   '{"FW_Thing":"jets:key","CSV_Thing":"jets:key","jets:hashing_override":"none"}')
ON CONFLICT DO NOTHING
;

-- Define the workspace processes; TestLookup and TestLooping, which ran rule files on
-- the server path, are only deleted
DELETE FROM jetsapi.process_config WHERE process_name IN 
('TestLookup', 'TestLooping', 'Test_HF_Analysis', 'Test_FW_Schema', 'Test_CSV_Schema');
INSERT INTO jetsapi.process_config 
  (process_name,        main_rules,                       is_rule_set, input_rdf_types,  devmode_code,     state_machine_name,  output_tables, user_email) VALUES
  ('Test_HF_Analysis', 'pipes_config/hf_token_analysis.pc.json', 1,    '{hf:Person}',   'run_cpipes_only', 'cpipesSM',          '{}',           'admin'),
  ('Test_FW_Schema',   'pipes_config/fixed_width_test.pc.json',  1,    '{fw:Thing}',    'run_cpipes_only', 'cpipesSM',          '{}',           'admin'),
  ('Test_CSV_Schema',  'pipes_config/csv_test.pc.json',          1,    '{fw:Thing}',    'run_cpipes_only', 'cpipesSM',          '{}',           'admin')
ON CONFLICT DO NOTHING
;

-- The mapping of TestLookup and TestLooping, and the process_mapping of tl:Patient,
-- went with their processes
DELETE FROM jetsapi.object_type_mapping_details WHERE object_type IN ('TestLookup', 'TestLooping');
DELETE FROM jetsapi.process_mapping WHERE table_name = 'tl:Patient';
