package compute_pipes

import "fmt"

// outputTableChannel is the channel an output table's writer drains: the one
// named by the table's key.
//
// That is the name the rows are sent under. An output_channel of type sql is
// made under its output_table_key, which validateOutputChConfig writes into its
// name, and the synthesised default error table is keyed by the name of the
// sink its error channels fan into (DefaultErrorTableKey,
// startDefaultErrorChannelFanIn). The table's channel_spec_name is the shape of
// those rows, not their channel.
//
// Until December 2026 the writer drained the channel named by channel_spec_name
// instead. Every channel spec is also a channel of the registry, by its own name
// (the channelsInUse loop in StartComputePipes), so with a key differing from
// the spec name that lookup found a channel: one nothing wrote and nothing
// closed. The step blocked on its first send to the key's channel, which had no
// reader, and the run hung. With the two names equal, which is every output
// table the rule corpus writes, the two lookups are the same channel.
func (r *ChannelRegistry) outputTableChannel(tbl *TableSpec) (*Channel, error) {
	if tbl == nil {
		return nil, fmt.Errorf("output table spec is nil")
	}
	ch := r.ComputeChannels[tbl.Key]
	if ch == nil {
		return nil, fmt.Errorf("no channel '%s' (the output table key) in the channel registry: "+
			"no output_channel of type sql names output_table_key '%s'", tbl.Key, tbl.Key)
	}
	return ch, nil
}
