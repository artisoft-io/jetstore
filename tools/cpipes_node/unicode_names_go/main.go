// Print the names Go's regexp/syntax accepts in \p{name} and \P{name}, canonical.
//
// The Python node's `cpipes_node/unicode_names.py` is a fixed table of these names,
// tied to the Unicode version of the Go toolchain it was taken from. This program is
// what `tests_unicode_names.py` compares it with, so the table cannot fall behind a
// Go upgrade without a test saying so.
//
// `unicodeTable` (`regexp/syntax/parse.go`) is unexported, so the candidates are
// read where it reads them: `Any`, `Assigned`, `Ascii` and `Lc`, then the keys of
// `unicode.Categories`, `unicode.Scripts` and `unicode.CategoryAliases`, each
// after `canonicalName`. Each candidate is printed only if `syntax.Parse` accepts
// it as `\p{name}`, so every name printed is one Go accepts. A name Go comes to
// accept from a table it does not read today would not be printed: the test would
// pass, and the node would refuse that name as invalid where Go answers.
//
// The first line is `unicode <unicode.Version> <runtime.Version()>`; then one
// name per line, sorted.
//
//	go run ./tools/cpipes_node/unicode_names_go
package main

import (
	"fmt"
	"os"
	"regexp/syntax"
	"runtime"
	"sort"
	"strings"
	"unicode"
)

// canonicalName is regexp/syntax's: `_`, `-` and space dropped, the first other
// character upper-cased and the rest lower-cased, ASCII letters only.
func canonicalName(name string) string {
	var b strings.Builder
	first := true
	for i := range len(name) {
		c := name[i]
		switch {
		case c == '_' || c == '-' || c == ' ':
			continue
		case first:
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			first = false
		default:
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

func main() {
	candidates := map[string]bool{"Any": true, "Assigned": true, "Ascii": true, "Lc": true}
	for name := range unicode.Categories {
		candidates[canonicalName(name)] = true
	}
	for name := range unicode.Scripts {
		candidates[canonicalName(name)] = true
	}
	for name := range unicode.CategoryAliases {
		candidates[canonicalName(name)] = true
	}
	names := make([]string, 0, len(candidates))
	for name := range candidates {
		if _, err := syntax.Parse(`\p{`+name+`}`, syntax.Perl); err == nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	fmt.Printf("unicode %s %s\n", unicode.Version, runtime.Version())
	for _, name := range names {
		fmt.Println(name)
	}
	if len(names) == 0 {
		fmt.Fprintln(os.Stderr, "no name accepted: regexp/syntax changed how it reads \\p")
		os.Exit(1)
	}
}
