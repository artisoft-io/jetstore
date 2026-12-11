package compute_pipes

// setDomainTableInputEnv completes the main input schema provider of a run whose
// main input is a domain table (input_registry.source_type = 'domain_table').
//
// Its file key, which becomes $FILE_KEY, is the run's file key (the input
// registry's file_key: the file key of the run that wrote the table) when the
// document names none, as it is for a file input; a domain_table run with no
// main_input schema provider in its document had an empty $FILE_KEY.
//
// $DOMAIN_TABLE_SESSIONID is the session the domain table was written in
// (pipeline_execution_status.input_session_id), so the run can select that
// session's rows. It is set for a domain_table run only.
func setDomainTableInputEnv(sp *SchemaProviderSpec, fileKey, inputSessionId string) {
	if sp.FileKey == "" {
		sp.FileKey = fileKey
	}
	if sp.Env == nil {
		sp.Env = make(map[string]any)
	}
	sp.Env["$DOMAIN_TABLE_SESSIONID"] = inputSessionId
}
