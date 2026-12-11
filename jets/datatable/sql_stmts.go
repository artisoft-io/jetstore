package datatable

// This file contains static definition of sql statements for request from jets client

// Simple definition of sql statement for insert
// Note column keys are keys provided from the UI and may not
// correspond to column name.
// Important: columnKeys order MUST match order in stmt
var sqlInsertStmts = map[string]*SqlInsertDefinition{
	// Client & Org Admin: add client
	"client_registry": {
		Stmt: `INSERT INTO jetsapi.client_registry (client, details)
		VALUES ($1, $2)
		ON CONFLICT ON CONSTRAINT client_registry_pkey
		DO UPDATE SET details = EXCLUDED.details`,
		ColumnKeys: []string{"client", "details"},
		Capability: "client_config",
	},
	// Client & Org Admin: add org
	"client_org_registry": {
		Stmt: `INSERT INTO jetsapi.client_org_registry (client, org, details) 
		VALUES ($1, $2, $3)
		ON CONFLICT ON CONSTRAINT client_org_registry_unique_cstraint
		DO UPDATE SET details = EXCLUDED.details`,
		ColumnKeys: []string{"client", "org", "details"},
		Capability: "client_config",
	},
	// Global configuration: the schema provider of the workspace, of a client
	// and of a client organization, the three lowest levels of the configuration
	// of a pipeline run (jets/compute_pipes/global_config.go). Each sets the
	// column of an existing row, and InsertRows checks the value first
	// (normaliseGlobalConfig): "" stores NULL, which sets nothing. A save that
	// does not change the value writes nothing, so it does not move last_update.
	// workspace_registry.last_update is left alone: it is the time of the
	// workspace's last registration, pull or compile.
	"update/workspace_global_config": {
		Stmt: `UPDATE jetsapi.workspace_registry SET schema_provider_json = NULLIF($1, '')
		WHERE workspace_name = $2 AND schema_provider_json IS DISTINCT FROM NULLIF($1, '')`,
		ColumnKeys: []string{"schema_provider_json", "workspace_name"},
		Capability: "client_config",
	},
	"update/client_global_config": {
		Stmt: `UPDATE jetsapi.client_registry SET (schema_provider_json, last_update) = (NULLIF($1, ''), DEFAULT)
		WHERE client = $2 AND schema_provider_json IS DISTINCT FROM NULLIF($1, '')`,
		ColumnKeys: []string{"schema_provider_json", "client"},
		Capability: "client_config",
	},
	"update/org_global_config": {
		Stmt: `UPDATE jetsapi.client_org_registry SET (schema_provider_json, last_update) = (NULLIF($1, ''), DEFAULT)
		WHERE client = $2 AND org = $3 AND schema_provider_json IS DISTINCT FROM NULLIF($1, '')`,
		ColumnKeys: []string{"schema_provider_json", "client", "org"},
		Capability: "client_config",
	},
	// Client & Org Admin: "delete/client" deleted the client_registry row alone
	// and left the client's orgs, configuration and data; removed 2026-12-04,
	// when Purge Client replaced Delete Client (purge_client, client_purge.go).
	// "delete/org" likewise deleted the client_org_registry row alone; removed the
	// same day, when Purge Organization replaced Delete Organization (purge_org).

	// object type registry
	"object_type_registry": {
		Stmt:       `INSERT INTO jetsapi.object_type_registry (object_type, details) VALUES ($1, $2)`,
		ColumnKeys: []string{"object_type", "details"},
		Capability: "workspace_ide",
	},
	// source config
	//
	// is_cumulative (Release 4.0.4): the client's file for this object type is
	// cumulative -- each delivery holds the whole feed -- so a pipeline reading its
	// staged deliveries across a lookback reads only the latest one. The Source
	// Configuration flow always sends it, as 0 or 1 like is_part_files. A caller
	// that does not gets the column's default on insert, and keeps the stored value
	// on update, rather than binding NULL against NOT NULL.
	//
	// feed_profile_json: the feed's profile (jets/agentic/feedprofile), a
	// nullable jsonb. InsertRows parses and validates it before either statement
	// runs and refuses the request when it is not a valid profile
	// (normaliseFeedProfile). A caller that does not send it inserts NULL, and
	// keeps the stored profile on update, as is_cumulative does; the JSON null,
	// which the hook makes of an empty profile, inserts NULL and clears a stored
	// one, hence the NULLIF.
	//
	// exclude_file_names_json: the file names register keys does not register, a
	// nullable text holding a JSON array of substrings
	// (source_config_exclude_file_names.go). InsertRows checks it and writes it
	// back as compact JSON, or as "" when the list is empty. A caller that does
	// not send it inserts NULL and keeps the stored list on update; "" inserts
	// NULL and clears a stored one, hence the NULLIF.
	//
	// automated is not written (deprecated 2026-12-03, jets_schema.json): nothing
	// reads it, and writing the literal 0 here reset the value a client's
	// configuration loaded whenever a source configuration was saved. An insert
	// takes the column's default and an update keeps it.
	"source_config": {
		Stmt: `INSERT INTO jetsapi.source_config 
			(object_type, client, org, table_name, domain_keys_json, code_values_mapping_json, input_columns_json, input_columns_positions_csv, input_format, is_part_files, input_format_data_json, domain_keys, schema_provider_json, user_email, is_cumulative, feed_profile_json, exclude_file_names_json) 
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, COALESCE($15, 0), NULLIF($16::jsonb, 'null'::jsonb), NULLIF($17::text, ''))
			RETURNING key`,
		ColumnKeys: []string{"object_type", "client", "org", "table_name", "domain_keys_json", "code_values_mapping_json", "input_columns_json", "input_columns_positions_csv", "input_format", "is_part_files", "input_format_data_json", "domain_keys", "schema_provider_json", "user_email", "is_cumulative", "feed_profile_json", "exclude_file_names_json"},
		Capability: "client_config",
	},
	// repair/input_registry_domain_keys runs no statement of its own: InsertRows
	// hands it to RepairInputRegistryDomainKeys (input_registry_domain_keys.go),
	// which adds and deletes input_registry rows so a file's domain keys are its
	// source configuration's. The capability is the one that writes a source
	// configuration, whose save the repair follows.
	RepairDomainKeysTable: {
		Stmt:       "",
		ColumnKeys: []string{"table_name"},
		Capability: "client_config",
	},
	"update/source_config": {
		Stmt: `UPDATE jetsapi.source_config SET
			(object_type, client, org, table_name, domain_keys_json, code_values_mapping_json, input_columns_json, input_columns_positions_csv, input_format, is_part_files, input_format_data_json, domain_keys, schema_provider_json, user_email, is_cumulative, feed_profile_json, exclude_file_names_json, last_update) 
			= ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, COALESCE($15, is_cumulative), NULLIF(COALESCE($16::jsonb, feed_profile_json), 'null'::jsonb), NULLIF(COALESCE($17::text, exclude_file_names_json), ''), DEFAULT) WHERE key = $18`,
		ColumnKeys: []string{"object_type", "client", "org", "table_name", "domain_keys_json", "code_values_mapping_json", "input_columns_json", "input_columns_positions_csv", "input_format", "is_part_files", "input_format_data_json", "domain_keys", "schema_provider_json", "user_email", "is_cumulative", "feed_profile_json", "exclude_file_names_json", "key"},
		Capability: "client_config",
	},
	// "delete/source_config" deleted the source_config row alone and left its
	// staging table, mappings, process inputs, pipelines and sessions; removed
	// 2026-12-04, when the source configuration's purge replaced it
	// (purge_source_config, client_purge.go).
	// input loader status
	"input_loader_status": {
		Stmt: `INSERT INTO jetsapi.input_loader_status 
			(object_type, client, org, table_name, file_key, session_id, source_period_key, status, user_email) 
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING key`,
		ColumnKeys: []string{"object_type", "client", "org", "table_name", "file_key", "session_id", "source_period_key", "status", "user_email"},
		Capability: "run_pipelines",
	},
	// process input
	"process_input": {
		Stmt: `INSERT INTO jetsapi.process_input 
			(client, org, object_type, table_name, source_type, lookback_periods, entity_rdf_type, user_email) 
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING key`,
		ColumnKeys: []string{"client", "org", "object_type", "table_name", "source_type", "lookback_periods", "entity_rdf_type", "user_email"},
		Capability: "client_config",
	},
	"update2/process_input": {
		Stmt: `UPDATE jetsapi.process_input SET 
			(client, org, object_type, table_name, source_type, lookback_periods, entity_rdf_type, user_email, last_update) 
			= ($1, $2, $3, $4, $5, $6, $7, $8, DEFAULT) WHERE key = $9`,
		ColumnKeys: []string{"client", "org", "object_type", "table_name", "source_type", "lookback_periods", "entity_rdf_type", "user_email", "key"},
		Capability: "client_config",
	},
	"update/process_input": {
		Stmt:       "UPDATE jetsapi.process_input SET (status, user_email, last_update) = ($1, $2, DEFAULT) WHERE key = $3",
		ColumnKeys: []string{"status", "user_email", "key"},
		Capability: "client_config",
	},
	// process mapping
	"delete/process_mapping": {
		Stmt: `DELETE FROM jetsapi.process_mapping 
			WHERE table_name = $1`,
		ColumnKeys: []string{"table_name"},
		Capability: "client_config",
	},
	"process_mapping": {
		Stmt: `INSERT INTO jetsapi.process_mapping 
			(table_name, input_column, data_property, function_name, argument, default_value, error_message, user_email) 
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		ColumnKeys: []string{"table_name", "input_column", "data_property", "function_name", "argument", "default_value", "error_message", "user_email"},
		Capability: "client_config",
	},
	// Rule Config
	"delete/rule_config": {
		Stmt: `DELETE FROM jetsapi.rule_config 
			WHERE (process_name, client) = 
			($1, $2)`,
		ColumnKeys: []string{"process_name", "client"},
		Capability: "client_config",
	},
	"rule_config": {
		Stmt: `INSERT INTO jetsapi.rule_config 
			(process_name, client, subject, predicate, object, rdf_type) 
			VALUES ($1, $2, $3, $4, $5, $6)`,
		ColumnKeys: []string{"process_name", "client", "subject", "predicate", "object", "rdf_type"},
		Capability: "client_config",
	},
	// Rule Configv2
	"update/rule_configv2": {
		Stmt: `UPDATE jetsapi.rule_configv2 SET
			(process_name, client, rule_config_json, user_email, last_update) =
			($1, $2, $3, $4, DEFAULT)
			WHERE key = $5`,
		ColumnKeys: []string{"process_name", "client", "rule_config_json", "user_email", "key"},
		Capability: "client_config",
	},
	"delete/rule_configv2": {
		Stmt:       `DELETE FROM jetsapi.rule_configv2 WHERE key = $1`,
		ColumnKeys: []string{"key"},
		Capability: "client_config",
	},
	"rule_configv2": {
		Stmt: `INSERT INTO jetsapi.rule_configv2 
			(process_config_key, process_name, client, rule_config_json, user_email) 
			VALUES ((SELECT key FROM jetsapi.process_config WHERE process_name = $1), $1, $2, $3, $4)`,
		ColumnKeys: []string{"process_name", "client", "rule_config_json", "user_email"},
		Capability: "client_config",
	},
	// pipeline config
	"update/pipeline_config": {
		Stmt: `UPDATE jetsapi.pipeline_config SET 
			(process_name, client, process_config_key, 
				main_process_input_key, merged_process_input_keys, injected_process_input_keys, 
				main_object_type, main_source_type, automated, description, 
				max_rete_sessions_saved, rule_config_json, source_period_type, user_email, last_update) = 
			($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, DEFAULT) 
			WHERE key = $15`,
		ColumnKeys: []string{"process_name", "client", "process_config_key",
			"main_process_input_key", "merged_process_input_keys", "injected_process_input_keys",
			"main_object_type", "main_source_type", "automated", "description",
			"max_rete_sessions_saved", "rule_config_json", "source_period_type", "user_email", "key"},
		Capability: "client_config",
	},
	"delete/pipeline_config": {
		Stmt:       `DELETE FROM jetsapi.pipeline_config WHERE key = $1`,
		ColumnKeys: []string{"key"},
		Capability: "client_config",
	},
	"pipeline_config": {
		Stmt: `INSERT INTO jetsapi.pipeline_config 
			(process_name, client, process_config_key, 
				main_process_input_key, merged_process_input_keys, injected_process_input_keys, 
				main_object_type, main_source_type, automated, description, 
				max_rete_sessions_saved, rule_config_json, source_period_type, user_email) 
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		ColumnKeys: []string{"process_name", "client", "process_config_key",
			"main_process_input_key", "merged_process_input_keys", "injected_process_input_keys",
			"main_object_type", "main_source_type", "automated", "description",
			"max_rete_sessions_saved", "rule_config_json", "source_period_type", "user_email"},
		Capability: "client_config",
	},

	// pipeline_execution_status
	// workspace_name and workspace_version are not supplied by the caller: InsertRows
	// stamps them into the row's data before this statement runs, the same way it
	// supplies input_session_id and request_id. See setWorkspaceBinding.
	"pipeline_execution_status": {
		Stmt: `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, main_input_registry_key, main_input_file_key, merged_input_registry_keys, client, process_name, main_object_type, input_session_id, request_id, session_id, source_period_key, status, user_email, workspace_name, workspace_version)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
			RETURNING key`,
		ColumnKeys: []string{"pipeline_config_key", "main_input_registry_key", "main_input_file_key", "merged_input_registry_keys", "client", "process_name", "main_object_type", "input_session_id", "request_id", "session_id", "source_period_key", "status", "user_email", "workspace_name", "workspace_version"},
		Capability: "run_pipelines",
	},

	// file_key_staging -- for DoRegisterFileKeyAction
	"file_key_staging": {
		Stmt: `INSERT INTO jetsapi.file_key_staging 
			(client, org, object_type, file_key, file_size, source_period_key) 
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT ON CONSTRAINT file_key_staging_unique_cstraintv3 
			DO UPDATE SET (client, org, object_type, file_size, last_update) = 
			(EXCLUDED.client, EXCLUDED.org, EXCLUDED.object_type, EXCLUDED.file_size, DEFAULT)`,
		ColumnKeys: []string{"client", "org", "object_type", "file_key", "file_size", "source_period_key"},
		Capability: "jetstore_read",
	},

	// User Admin: update users.is_active and the user's roles.
	// user_admin, not AdminOnly, since 2026-11-07, so a role can confer user
	// administration; the admin still passes, as it passes every capability.
	// ProtectAdminRow: never the installation admin's own row, whoever calls.
	"update/users": {
		Stmt: `UPDATE jetsapi.users SET	(is_active, encrypted_roles, last_update) 
		= ($1, $2, DEFAULT) WHERE user_email = $3`,
		ColumnKeys:      []string{"is_active", "encrypted_roles", "user_email"},
		Capability:      "user_admin",
		ProtectAdminRow: true,
	},

	// User Admin: delete users. Same gate as update/users.
	"delete/users": {
		Stmt:            `DELETE FROM jetsapi.users WHERE user_email = $1`,
		ColumnKeys:      []string{"user_email"},
		Capability:      "user_admin",
		ProtectAdminRow: true,
	},

	// User Git Profile
	"update/user_git_profile": {
		Stmt: `UPDATE jetsapi.users SET
			(git_name, git_email, git_handle, git_token, last_update) 
			= ($1, $2, $3, $4, DEFAULT) WHERE user_email = $5`,
		ColumnKeys: []string{"git_name", "git_email", "git_handle", "git_token", "user_email"},
		Capability: "user_profile",
		// Every role holds user_profile, so the row is the caller's (InsertRows).
		OwnRowOnly: true,
	},

	// Statements for Rule Workspace Administration (tables part of jetsapi schema)
	// ----------------------------------------------------------------------------------------------
	// source config
	"workspace_registry": {
		Stmt: `INSERT INTO jetsapi.workspace_registry 
			(workspace_name, workspace_branch, workspace_uri, description, last_git_log, status, user_email) 
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING key`,
		ColumnKeys: []string{"workspace_name", "workspace_branch", "workspace_uri", "description", "last_git_log", "status", "user_email"},
		Capability: "workspace_ide",
	},
	"update/workspace_registry": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(workspace_name, workspace_branch, workspace_uri, description, last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, $4, $5, $6, $7, DEFAULT) WHERE key = $8`,
		ColumnKeys: []string{"workspace_name", "workspace_branch", "workspace_uri", "description", "last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	"commit_workspace": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE key = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	"pull_workspace": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE key = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	// compile workspace (insert into workspace_registry and trigger compile workspace)
	"compile_workspace": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE key = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	// compile workspace (insert into workspace_registry and trigger compile workspace)
	"compile_workspace_by_name": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE workspace_name = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "workspace_name"},
		Capability: "workspace_ide",
	},
	// load_workspace_config (insert into workspace_registry and trigger server local execution via datatable.InsertRow)
	"load_workspace_config": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE workspace_name = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "workspace_name"},
		Capability: "workspace_ide",
	},
	// execute git commands workspace (insert into workspace_registry and push to repository - w/o compiling)
	"git_command_workspace": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE key = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	// execute git commands workspace (insert into workspace_registry and push to repository - w/o compiling)
	"git_status_workspace": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE key = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	// push only workspace (insert into workspace_registry and push to repository - w/o compiling)
	"push_only_workspace": {
		Stmt: `UPDATE jetsapi.workspace_registry SET
			(last_git_log, status, user_email, last_update) 
			= ($1, $2, $3, DEFAULT) WHERE key = $4`,
		ColumnKeys: []string{"last_git_log", "status", "user_email", "key"},
		Capability: "workspace_ide",
	},
	// rules unit tests: queue one run per selected test of the active workspace.
	// The statement is executed by queueRulesUnitTests (rules_unit_test_runs.go), not by
	// WorkspaceInsertRows' per-row loop, because the refusals and the insert must
	// share one transaction; the entry is here for its capability and its columns.
	// "check" in rules_unit_test_check is a reserved word and is quoted wherever
	// it is written by hand.
	rulesUnitTestTarget: {
		Stmt: `INSERT INTO jetsapi.rules_unit_test_execution
			(workspace_name, test_path, test_name, legacy_mode, status, user_email)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING key`,
		ColumnKeys: []string{"workspace_name", "test_path", "test_name", "legacy_mode", "status", "user_email"},
		Capability: "workspace_ide",
	},
	// delete workspace in workspace_registry
	"delete_workspace": {
		Stmt:       `DELETE FROM jetsapi.workspace_registry WHERE key = $1`,
		ColumnKeys: []string{"key"},
		Capability: "workspace_ide",
	},
}
