package compute_pipes

import (
	"fmt"
	"log"
)

// reorder_columns_on_read (FileConfig.ReorderColumnsOnRead) gives, for each of
// the main input channel's file columns, its position in the file: channel
// column i is the file's column at reorder[i]. The channel's file columns are its
// columns less the partfile key components and the added input columns. It is
// read at the sharding step only (loadMainInput).
//
// A registration sends it alone when a file has the layout's columns in another
// order, and with drop_excedent_headers when the file has more columns than the
// layout, so a position may be past the layout's column count.
//
// The readers that read a file's columns by position, csv and xlsx, take the
// file's fields in the channel's order first (reorderFields), then cut or pad
// them to the channel's file columns, cast each by its channel column, and append
// the partfile key components and the added input columns. Until 2026-12-11 they
// cast the file's fields by file position, appended the other columns, and
// reordered the record last: a typed column got the cast of the column at its
// file position, a wrong value or a failed read, and with drop_excedent_headers a
// position past the layout's column count read a partfile key or added column, or
// past the record's end, a panic.
//
// The parquet and fixed-width readers do not apply it: a parquet file's columns
// are read by name in the channel's order, and a fixed-width file's are the
// encoding's, which are the channel's. Until 2026-12-11 they reordered the record
// they had read in the channel's order, and scrambled it.

// checkReorderColumnsOnRead refuses a reorder that does not give one position to
// each of the channel's nbrFileColumns file columns, or gives a negative one.
func checkReorderColumnsOnRead(reorder []int, nbrFileColumns int, reader string) error {
	if len(reorder) == 0 {
		return nil
	}
	if len(reorder) != nbrFileColumns {
		return fmt.Errorf("error: reorder_columns_on_read has %d positions for the channel's %d file columns "+
			"(its columns less the partfile key components and the added input columns) (%s)",
			len(reorder), nbrFileColumns, reader)
	}
	for i, p := range reorder {
		if p < 0 {
			return fmt.Errorf("error: reorder_columns_on_read gives column %d the negative position %d (%s)", i, p, reader)
		}
	}
	return nil
}

// reorderFields returns the file's fields in the channel's order, into dst: the
// channel's column i takes fields[reorder[i]], or "", a null, when the row has no
// such position.
func reorderFields(dst, fields []string, reorder []int) []string {
	dst = dst[:0]
	for _, p := range reorder {
		if p < len(fields) {
			dst = append(dst, fields[p])
		} else {
			dst = append(dst, "")
		}
	}
	return dst
}

// logIgnoredReorderColumnsOnRead logs, when a reorder is given to a reader that
// does not apply it, that it is not applied and why.
func logIgnoredReorderColumnsOnRead(reorder []int, reader, why string) {
	if len(reorder) > 0 {
		log.Printf("%s: reorder_columns_on_read %v is not applied: %s", reader, reorder, why)
	}
}
