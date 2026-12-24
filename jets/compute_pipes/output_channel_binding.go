package compute_pipes

import "fmt"

// The binding of the further output channels of type sql to their
// output_table_key, which validateOutputChConfig makes at the step's start for
// the output_channel of every step: a jetrules step's
// jetrules_config.output_channels, whose sql entries need no name, and a site
// operator's site_config.output_channels, whose sql entries are bound as the
// built-in operators' are.

// validateJetrulesOutputChannelName is the name check ValidatePipeSpecConfig
// makes on entry k of a jetrules step's jetrules_config.output_channels, before
// validateOutputChConfig validates the entry.
//
// An entry of type sql needs no name: validateOutputChConfig names it after its
// output_table_key, overwriting any name it carries, and refuses it when it has
// no key. Until December 2026 every entry had to carry a name, which that call
// then threw away. An entry of any other type is read by its name, and is
// refused here without one.
func validateJetrulesOutputChannelName(k int, outCh *OutputChannelConfig) error {
	if len(outCh.Name) > 0 || outCh.Type == "sql" {
		return nil
	}
	return fmt.Errorf("configuration error: jetrules operator output channel %d has no name "+
		"(only an output channel of type 'sql' may omit it: it is named after its output_table_key)", k)
}

// validateSiteOperator is ValidatePipeSpecConfig's check of a site operator's
// step: validateSiteOperatorSpec, then the binding of its declared channels of
// type sql.
//
// A declared channel of type sql is bound as a built-in operator's is, by
// validateOutputChConfig: named after its output_table_key, whose table's
// channel_spec_name becomes its spec, and refused when it has no key or the key
// names no output table. The table's writer drains the channel named by the key
// (outputTableChannel), so until December 2026, when these channels were not
// bound, one named other than its key failed the step at the writer, and one
// with no name failed the build (resolveSiteOutputChannels). The binding happens
// at the start, which is where the built-in operators' channels are bound, so
// the nodes read the bound name.
//
// A declared channel of any other type is left as authored: the builder
// resolves it by its name, and one named as its spec is a channel of the
// registry like any other (outputChannelNameFindings).
func (args *CpipesStartup) validateSiteOperator(cpConfig *ComputePipesConfig,
	transformationConfig *TransformationSpec) error {
	if err := validateSiteOperatorSpec(transformationConfig); err != nil {
		return err
	}
	for _, outCh := range siteOutputChannelConfigs(transformationConfig) {
		if outCh.Type != "sql" {
			continue
		}
		if err := args.validateOutputChConfig(outCh, cpConfig.GetSchemaProviderSpec(outCh.SchemaProvider)); err != nil {
			return fmt.Errorf("site operator '%s', site_config.output_channels: %v", transformationConfig.Type, err)
		}
	}
	return nil
}
