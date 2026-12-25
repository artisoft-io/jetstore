package compute_pipes

import (
	"fmt"
	"log"
	"strings"
)

// A quoted line break near a cut.
//
// A file cut into byte ranges (assignShardInfo) is read from the last end of
// line in a range's first shard_offset bytes (ReadCsvFile), and an end of line
// inside a quoted field looks like any other. Such a range is read from inside
// a record. By default the read most often stops on a quote it does not expect,
// and the error says so (cutInsideRecordHint). With use_lazy_quotes the quote is
// text: a record is lost and another made up, with no error when that one has the
// file's number of fields (the line break is in the first column) or
// variable_fields_per_record is set. So the start warns when a file is cut
// (lazyQuotesCutWarning). With use_lazy_quotes_special a line
// break ends a record wherever it is, cut or not, and with no_quotes there is no
// quoted field.

// cutInsideRecordHint is what to add to the error of a csv record that does not
// read, "" when the file was not cut before it or a cut cannot be the cause. The
// reader asks for it on a quote error and on a range's first record: a record of
// the wrong length after a good one is most likely that record's own fault.
func cutInsideRecordHint(filePath *FileName, ic *InputChannelConfig, shardOffset int) string {
	info := filePath.InFileKeyInfo
	if info.start <= 0 || shardOffset <= 0 || ic.NoQuotes || ic.UseLazyQuotesSpecial {
		return ""
	}
	return fmt.Sprintf(" (file '%s' was cut into byte ranges and this one starts at byte %d: if the file's quoted "+
		"fields hold line breaks, the likely cause is one near the cut. Remove shard_offset from cluster_config, so "+
		"that one node reads the file whole, or raise the shard maximum, default_shard_max_size_mb or the tier's "+
		"shard_max_size_mb, above the file's size)", info.key, info.start)
}

// lazyQuotesCutWarning is the warning for an input channel, as the sharding
// step's nodes read it, that has use_lazy_quotes when the plan (rows of
// jetsapi.compute_pipes_shard_registry) cuts a file into byte ranges; "" when
// there is nothing to warn of. It names the first file cut and counts them.
func lazyQuotesCutWarning(ic *InputChannelConfig, shardRegistryRows [][]any) string {
	if !strings.HasSuffix(ic.Format, "csv") || !ic.UseLazyQuotes || ic.UseLazyQuotesSpecial || ic.NoQuotes {
		return ""
	}
	var first, last string
	var count int
	for _, row := range shardRegistryRows {
		// A range has an end past 0, a file read whole has none; a file's ranges
		// follow one another.
		key := row[1].(string)
		if row[4].(int64) <= 0 || (count > 0 && key == last) {
			continue
		}
		if count == 0 {
			first = key
		}
		last = key
		count++
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("input_channel '%s' has use_lazy_quotes and %d file(s) are cut into byte ranges, the first "+
		"'%s': a line break inside a quoted field near a cut loses a record and makes another up, and may give no "+
		"error. If the quoted fields may hold line breaks, remove shard_offset from cluster_config or raise the shard "+
		"maximum above the file's size", ic.Name, count, first)
}

// warnLazyQuotesCut logs lazyQuotesCutWarning at the sharding start. As for
// warnKillSwitchMin, the log is the only place a start has for a warning.
func warnLazyQuotesCut(sessionId string, stepId int, ic *InputChannelConfig, shardRegistryRows [][]any) {
	if w := lazyQuotesCutWarning(ic, shardRegistryRows); w != "" {
		log.Printf("%s step %d: warning: %s", sessionId, stepId, w)
	}
}
