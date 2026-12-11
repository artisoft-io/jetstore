// Package segmented parses segmented EDI files: files of segments ended by a
// terminator, whose elements, components and repetitions are separated by
// characters the file's own interchange header declares.
//
// **The package knows no transaction.** Everything it knows about a standard
// is in a layout file (LayoutSuffix, `.edilayout.json`), one per transaction
// and version: where the header carries the separators, the envelope's control
// segments, each segment's elements, the loop tree, the qualified segments,
// the flat records to emit and the totals to reconcile. The layout's JSON
// Schema is schema/edilayout.schema.json (Schema), and ValidateLayout makes
// the checks a schema cannot.
//
// A Parser, compiled from a valid layout by NewParser, reads a file and:
//
//   - reads the separators from the interchange header;
//   - walks the loop tree, keeping a stack of open loop instances, and checks
//     a hierarchical level's parent identifier against where it nests;
//   - emits one record per completed loop instance of each record type, or per
//     occurrence of a segment, or per element group of one;
//   - counts every segment no record reads, by loop, segment and qualifier
//     value, and never drops one silently;
//   - reconciles the envelope's control numbers and counts and the layout's
//     totals.
//
// A file whose envelope, structure or controls fail is rejected whole: Parse
// writes its records to a Sink, which publishes nothing until Commit and is
// discarded on rejection, and the Report says why. A Library holds several
// layouts and selects one by the file's transaction and version.
//
// The command jets/cmds/edi_layout validates layouts and parses files
// offline. The format's reference, with an example of a fictional standard
// (testdata/widget_notice.edilayout.json), is
// docs/src/content/docs/developer/engine/segmented-edi-layout.md.
package segmented
