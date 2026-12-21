package compute_pipes

import (
	"fmt"

	"github.com/jackc/pgx/v5"
)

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

// newOutputTableWriter is the writer of output table tbl, draining ch, the
// table's channel (outputTableChannel).
//
// The DAG edge it reports is from that channel to the output table, named by
// its key rather than by tableIdentifier: the table name is env-var substituted
// and is not unique across the output_tables entries of a config. It reports
// WhenFalse from this registry's count of the operators that were to write ch
// (writtenOnlyByWhenFalse).
func (r *ChannelRegistry) newOutputTableWriter(ch *Channel, tableIdentifier pgx.Identifier, tbl *TableSpec,
	done chan struct{}, errCh chan error) *WriteTableSource {
	wt := NewWriteTableSource(ch.Channel, tableIdentifier, ch.Config.Columns,
		ch.Name, tbl.Key, tbl.ChannelSpecName, done, errCh)
	name := ch.Name
	wt.whenFalse = func() bool { return r.writtenOnlyByWhenFalse(name) }
	return wt
}
