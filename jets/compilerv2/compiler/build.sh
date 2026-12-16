#!/bin/bash
# Generates ../parser from JetRule.g4, then moves ANTLR's label trick so that
# `go vet` passes on the generated parser.
set -euo pipefail
cd "$(dirname "$0")"

antlr='java -jar /usr/local/lib/antlr-4.13.2-complete.jar'

$antlr -Dlanguage=Go JetRule.g4 -o ../parser

# ANTLR's Go target ends each rule function with
#
#	errorExit:
#		...
#		return localctx
#		goto errorExit // Trick to prevent compiler error if the label is not used
#
# The goto keeps the label used (Go refuses a label nothing jumps to, and some
# rule functions have no other goto), but it follows a return, so `go vet`
# reports it as unreachable code, once per such function. Moving it to just
# before the label keeps the label used and makes the goto a jump to the next
# statement, which control reaches anyway: the parser does the same thing and
# vet has nothing to report. The edit is counted, so a change to ANTLR's
# template stops this script rather than leaving the parser half edited.
parser=../parser/jetrule_parser.go
trick='	goto errorExit // Trick to prevent compiler error if the label is not used'
labels=$(grep -c '^errorExit:$' "$parser" || true)
tricks=$(grep -cxF "$trick" "$parser" || true)
if [ "$labels" -eq 0 ] || [ "$labels" != "$tricks" ]; then
  echo "build.sh: expected one '$trick' per 'errorExit:' label in $parser, found $tricks and $labels" >&2
  exit 1
fi
tmp=$(mktemp)
awk -v trick="$trick" '
  $0 == trick { next }
  $0 == "errorExit:" { print trick }
  { print }
' "$parser" > "$tmp"
cat "$tmp" > "$parser"
rm -f "$tmp"
moved=$(grep -B1 '^errorExit:$' "$parser" | grep -cxF "$trick" || true)
if [ "$moved" != "$labels" ]; then
  echo "build.sh: moved $moved of $labels label tricks in $parser" >&2
  exit 1
fi
