package compute_pipes

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
)

// Tests for GetCompiledRegex's cache: it is bounded by regexCacheGeneration,
// keeps a pattern in use, logs a pattern that does not compile once, and an
// operator whose pattern is a constant keeps it whatever the cache drops.

// freshRegexCache gives the test an empty cache and puts the package's back
// when the test ends.
func freshRegexCache(t *testing.T) {
	t.Helper()
	prev := regexCache
	regexCache = &regexCacheT{current: make(map[string]regexEntry)}
	t.Cleanup(func() { regexCache = prev })
}

// distinctPattern is the i-th of as many patterns as needed, each matching its
// own text.
func distinctPattern(i int) string { return fmt.Sprintf("^p%d$", i) }

func TestRegexCacheIsBounded(t *testing.T) {
	freshRegexCache(t)
	n := 3*regexCacheGeneration + 7
	for i := 0; i < n; i++ {
		re, err := GetCompiledRegex(distinctPattern(i))
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(fmt.Sprintf("p%d", i)) {
			t.Fatalf("pattern %d does not match its text", i)
		}
		if got := regexCache.size(); got > 2*regexCacheGeneration {
			t.Fatalf("after %d patterns the cache holds %d, want at most %d", i+1, got, 2*regexCacheGeneration)
		}
	}
}

func TestRegexCacheKeepsAPatternInUse(t *testing.T) {
	freshRegexCache(t)
	inUse := "^[A-Z]{2}$"
	first, err := GetCompiledRegex(inUse)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4*regexCacheGeneration; i++ {
		if _, err := GetCompiledRegex(distinctPattern(i)); err != nil {
			t.Fatal(err)
		}
		if i%(regexCacheGeneration/2) == 0 {
			re, _ := GetCompiledRegex(inUse)
			if re != first {
				t.Fatalf("after %d other patterns the pattern in use was compiled again", i+1)
			}
		}
	}
}

func TestRegexCacheDropsAnUnusedPattern(t *testing.T) {
	freshRegexCache(t)
	unused := "^[A-Z]{2}$"
	if _, err := GetCompiledRegex(unused); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2*regexCacheGeneration; i++ {
		if _, err := GetCompiledRegex(distinctPattern(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := regexCache.load(unused); ok {
		t.Fatalf("a pattern not used for two generations is still cached")
	}
	re, err := GetCompiledRegex(unused)
	if err != nil || !re.MatchString("AB") {
		t.Fatalf("a dropped pattern is not compiled again: %v, %v", re, err)
	}
}

// TestRegexInvalidPatternLoggedOnce: a pattern that does not compile is an
// error on every call and is logged once; a pattern that compiles is not logged.
func TestRegexInvalidPatternLoggedOnce(t *testing.T) {
	freshRegexCache(t)
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	for i := 0; i < 100; i++ {
		if re, err := GetCompiledRegex("a("); err == nil || re != nil {
			t.Fatalf("call %d: an invalid pattern gave %v, %v, want an error", i, re, err)
		}
		if _, err := GetCompiledRegex("^ok$"); err != nil {
			t.Fatal(err)
		}
	}
	log.SetOutput(prev)
	out := buf.String()
	if got := strings.Count(out, "while compiling regex 'a('"); got != 1 {
		t.Errorf("the invalid pattern was logged %d times, want once:\n%s", got, out)
	}
	if strings.Contains(out, "^ok$") {
		t.Errorf("a pattern that compiles was logged:\n%s", out)
	}
}

// TestRegexConstantPatternOutlivesTheCache: an operator whose pattern is a
// constant compiles it once, even when other patterns drop it from the cache.
func TestRegexConstantPatternOutlivesTheCache(t *testing.T) {
	freshRegexCache(t)
	pattern := "^[A-Z]{2}"
	type regexOp struct {
		name string
		op   evalOperator
		last *lastRegex
	}
	ar := &opApplyRegex{}
	cm := &opCountMatchingRegex{}
	ops := []regexOp{{"apply_regex", ar, &ar.last}, {"count_matching_regex", cm, &cm.last}}
	for _, o := range ops {
		if _, err := o.op.Eval("AB1", pattern); err != nil {
			t.Fatal(err)
		}
		first := o.last.Load()
		if first == nil || first.String() != pattern {
			t.Fatalf("%s: after the first row the kept pattern is %v, want %q", o.name, first, pattern)
		}
		for i := 0; i < 2*regexCacheGeneration; i++ {
			if _, err := GetCompiledRegex(distinctPattern(i)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := o.op.Eval("CD2", pattern); err != nil {
			t.Fatal(err)
		}
		if o.last.Load() != first {
			t.Fatalf("%s: a constant pattern was compiled again once the cache dropped it", o.name)
		}
	}
}

// TestRegexCacheConcurrent: goroutines reading more patterns than the cache
// keeps each get their own pattern's result. Run with -race.
func TestRegexCacheConcurrent(t *testing.T) {
	freshRegexCache(t)
	n := 3 * regexCacheGeneration
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for k := 0; k < n; k++ {
				i := (k*7 + g*31) % n
				re, err := GetCompiledRegex(distinctPattern(i))
				if err != nil {
					errs <- err
					return
				}
				if !re.MatchString(fmt.Sprintf("p%d", i)) || re.MatchString(fmt.Sprintf("p%d", i+n)) {
					errs <- fmt.Errorf("goroutine %d: pattern %d gave %q", g, i, re.String())
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if got := regexCache.size(); got > 2*regexCacheGeneration {
		t.Errorf("the cache holds %d patterns, want at most %d", got, 2*regexCacheGeneration)
	}
}
