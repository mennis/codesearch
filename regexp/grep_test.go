// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regexp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// grepJSON runs a Grep configured by setup over input and returns the decoded
// NDJSON records plus the raw output.
func grepJSON(t *testing.T, pat, input string, setup func(*Grep)) ([]map[string]any, string) {
	t.Helper()
	re, err := Compile("(?m)" + pat)
	if err != nil {
		t.Fatalf("Compile(%q): %v", pat, err)
	}
	var out, errBuf bytes.Buffer
	g := Grep{Regexp: re, Stdout: &out, Stderr: &errBuf, JSON: true}
	if setup != nil {
		setup(&g)
	}
	g.Reader(strings.NewReader(input), "f.txt")
	if errBuf.Len() > 0 {
		t.Errorf("unexpected stderr: %s", errBuf.String())
	}
	var recs []map[string]any
	for i, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("record %d is not valid JSON: %q: %v", i, line, err)
		}
		recs = append(recs, m)
	}
	return recs, out.String()
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func hasKeys(m map[string]any, want ...string) bool {
	if len(m) != len(want) {
		return false
	}
	for _, k := range want {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func TestGrepJSONMatchRecords(t *testing.T) {
	recs, raw := grepJSON(t, "hello", "hello world\nfoo bar\nhello again\n", nil)
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2:\n%s", len(recs), raw)
	}
	wantLine := []float64{1, 3}
	wantText := []string{"hello world", "hello again"}
	for i, m := range recs {
		if !hasKeys(m, "file", "line", "text") {
			t.Errorf("record %d has keys %v, want exactly file, line, text", i, keys(m))
		}
		if m["file"] != "f.txt" {
			t.Errorf("record %d: file = %v, want f.txt", i, m["file"])
		}
		if m["line"] != wantLine[i] {
			t.Errorf("record %d: line = %v, want %v", i, m["line"], wantLine[i])
		}
		if m["text"] != wantText[i] {
			t.Errorf("record %d: text = %v, want %q", i, m["text"], wantText[i])
		}
	}
}

// TestGrepJSONEmptyLineKeepsText is the reason the record types are not one
// struct with omitempty everywhere: a match on an empty line used to drop
// "text" entirely, so a consumer could not tell an empty line from a record
// that carries no text at all.
func TestGrepJSONEmptyLineKeepsText(t *testing.T) {
	recs, raw := grepJSON(t, "^$", "alpha\n\nbeta\n", nil)
	if len(recs) == 0 {
		t.Fatalf("no records:\n%s", raw)
	}
	for i, m := range recs {
		text, ok := m["text"]
		if !ok {
			t.Errorf("record %d omits text on an empty matched line: %s", i, raw)
			continue
		}
		if text != "" {
			t.Errorf("record %d: text = %q, want \"\"", i, text)
		}
	}
}

func TestGrepJSONListOnly(t *testing.T) {
	recs, raw := grepJSON(t, "alpha", "alpha\nbeta\nalpha\n", func(g *Grep) { g.L = true })
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1:\n%s", len(recs), raw)
	}
	if !hasKeys(recs[0], "file") {
		t.Errorf("-l record has keys %v, want exactly file", keys(recs[0]))
	}
}

func TestGrepJSONCount(t *testing.T) {
	recs, raw := grepJSON(t, "foo", "x\nfoo\nfoo\nbar\nfoo\n", func(g *Grep) { g.C = true })
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1:\n%s", len(recs), raw)
	}
	if !hasKeys(recs[0], "file", "count") {
		t.Errorf("-c record has keys %v, want exactly file, count", keys(recs[0]))
	}
	if recs[0]["count"] != float64(3) {
		t.Errorf("count = %v, want 3", recs[0]["count"])
	}
}

func TestGrepJSONNoMatch(t *testing.T) {
	re, err := Compile("(?m)zzz")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	g := Grep{Regexp: re, Stdout: &out, Stderr: &out, JSON: true}
	g.Reader(strings.NewReader("alpha\nbeta\n"), "f.txt")
	if out.Len() != 0 {
		t.Errorf("output on no match: %q", out.String())
	}
	if g.Match {
		t.Error("g.Match set with no match")
	}
}

// TestGrepJSONContext covers the -A/-B/-C path, including the truncated
// windows at the start and end of a file.  Both arrays are present whenever
// context is requested, so a consumer never has to tell "no lines" from "field
// missing".
func TestGrepJSONContext(t *testing.T) {
	const input = "one\ntwo\nthree\nfour\nfive\n"
	tests := []struct {
		name       string
		pat        string
		pre, post  int
		wantBefore []any
		wantAfter  []any
	}{
		{"middle", "three", 1, 1, []any{"two"}, []any{"four"}},
		{"first line has no before", "one", 2, 1, []any{}, []any{"two"}},
		{"last line has no after", "five", 1, 2, []any{"four"}, []any{}},
		{"before only", "three", 2, 0, []any{"one", "two"}, nil},
		{"after only", "three", 0, 2, nil, []any{"four", "five"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recs, raw := grepJSON(t, tt.pat, input, func(g *Grep) {
				g.PreContext, g.PostContext = tt.pre, tt.post
			})
			if len(recs) != 1 {
				t.Fatalf("got %d records, want 1:\n%s", len(recs), raw)
			}
			m := recs[0]
			before, hasBefore := m["before"]
			after, hasAfter := m["after"]
			if !hasBefore || !hasAfter {
				t.Fatalf("context requested but before/after missing: %s", raw)
			}
			if tt.wantBefore != nil && !equalAny(before, tt.wantBefore) {
				t.Errorf("before = %v, want %v", before, tt.wantBefore)
			}
			if tt.wantAfter != nil && !equalAny(after, tt.wantAfter) {
				t.Errorf("after = %v, want %v", after, tt.wantAfter)
			}
		})
	}
}

// TestGrepJSONNoContextOmitsArrays: without -A/-B/-C there is no context to
// report, so the fields are absent rather than empty.
func TestGrepJSONNoContextOmitsArrays(t *testing.T) {
	recs, raw := grepJSON(t, "two", "one\ntwo\nthree\n", nil)
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1:\n%s", len(recs), raw)
	}
	if _, ok := recs[0]["before"]; ok {
		t.Errorf("before present without a context flag: %s", raw)
	}
	if _, ok := recs[0]["after"]; ok {
		t.Errorf("after present without a context flag: %s", raw)
	}
}

func equalAny(got any, want []any) bool {
	g, ok := got.([]any)
	if !ok || len(g) != len(want) {
		return false
	}
	for i := range want {
		if g[i] != want[i] {
			return false
		}
	}
	return true
}

// TestGrepInvert covers -v, which was bound to a flag and read nowhere: cgrep
// -v printed the lines that matched.
func TestGrepInvert(t *testing.T) {
	const input = "alpha\n\nbeta\ngamma\n"
	recs, raw := grepJSON(t, "alpha", input, func(g *Grep) { g.V = true })
	if len(recs) != 3 {
		t.Fatalf("got %d records, want 3 (the non-matching lines):\n%s", len(recs), raw)
	}
	wantLine := []float64{2, 3, 4}
	wantText := []string{"", "beta", "gamma"}
	for i, m := range recs {
		if m["line"] != wantLine[i] {
			t.Errorf("record %d: line = %v, want %v", i, m["line"], wantLine[i])
		}
		if m["text"] != wantText[i] {
			t.Errorf("record %d: text = %v, want %q", i, m["text"], wantText[i])
		}
	}
}

func TestGrepInvertPlain(t *testing.T) {
	re, err := Compile("(?m)alpha")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	g := Grep{Regexp: re, Stdout: &out, Stderr: &out, V: true, H: true}
	g.Reader(strings.NewReader("alpha\n\nbeta\ngamma\n"), "f.txt")
	if got, want := out.String(), "\nbeta\ngamma\n"; got != want {
		t.Errorf("output = %q, want %q (same selection as grep -v)", got, want)
	}
}

func TestGrepInvertCountAndList(t *testing.T) {
	const input = "alpha\n\nbeta\ngamma\n"
	recs, raw := grepJSON(t, "alpha", input, func(g *Grep) { g.V, g.C = true, true })
	if len(recs) != 1 || recs[0]["count"] != float64(3) {
		t.Fatalf("-v -c records = %v, want one record with count 3:\n%s", recs, raw)
	}
	recs, raw = grepJSON(t, "alpha", input, func(g *Grep) { g.V, g.L = true, true })
	if len(recs) != 1 || !hasKeys(recs[0], "file") {
		t.Fatalf("-v -l records = %v, want one file record:\n%s", recs, raw)
	}
}

// TestGrepInvertNoNonMatchingLines: every line matches, so -v selects nothing.
func TestGrepInvertNoNonMatchingLines(t *testing.T) {
	re, err := Compile("(?m).*")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	g := Grep{Regexp: re, Stdout: &out, Stderr: &out, V: true}
	g.Reader(strings.NewReader("alpha\nbeta\n"), "f.txt")
	if out.Len() != 0 {
		t.Errorf("output = %q, want none", out.String())
	}
	if g.Match {
		t.Error("g.Match set though every line matched")
	}
}

// TestGrepInvertContext exercises the sliding window, including its truncated
// ends.
func TestGrepInvertContext(t *testing.T) {
	// Only "three" matches, so lines 1, 2, 4, 5 are selected.
	recs, raw := grepJSON(t, "three", "one\ntwo\nthree\nfour\nfive\n", func(g *Grep) {
		g.V = true
		g.PreContext, g.PostContext = 1, 1
	})
	if len(recs) != 4 {
		t.Fatalf("got %d records, want 4:\n%s", len(recs), raw)
	}
	if !equalAny(recs[0]["before"], []any{}) {
		t.Errorf("first record before = %v, want []", recs[0]["before"])
	}
	if !equalAny(recs[0]["after"], []any{"two"}) {
		t.Errorf("first record after = %v, want [two]", recs[0]["after"])
	}
	last := recs[len(recs)-1]
	if last["text"] != "five" {
		t.Fatalf("last record text = %v, want five", last["text"])
	}
	if !equalAny(last["before"], []any{"four"}) {
		t.Errorf("last record before = %v, want [four]", last["before"])
	}
	if !equalAny(last["after"], []any{}) {
		t.Errorf("last record after = %v, want []", last["after"])
	}
}

// TestGrepInvertNoFinalNewline: a file whose last line is unterminated still
// reports that line.
func TestGrepInvertNoFinalNewline(t *testing.T) {
	recs, raw := grepJSON(t, "alpha", "alpha\nbeta", func(g *Grep) { g.V = true })
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1:\n%s", len(recs), raw)
	}
	if recs[0]["text"] != "beta" || recs[0]["line"] != float64(2) {
		t.Errorf("record = %v, want line 2 text beta", recs[0])
	}
}

// TestGrepInvertLimit checks that -v honours Limit like the matching path.
func TestGrepInvertLimit(t *testing.T) {
	recs, raw := grepJSON(t, "zzz", "a\nb\nc\nd\n", func(g *Grep) {
		g.V = true
		g.Limit = 2
	})
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2 (Limit):\n%s", len(recs), raw)
	}
}

// TestGrepInvertReportsEachLineExactlyOnce is the invariant the sliding window
// has to hold: a line is reported when the following PostContext lines have
// been read, and the tail is flushed at EOF.  An off-by-one at that seam would
// drop a line or report it twice, which no single-case test would catch.
func TestGrepInvertReportsEachLineExactlyOnce(t *testing.T) {
	const n = 25
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString("line\n") // none of these match "zzz"
	}
	for _, pre := range []int{0, 1, 3, 30} {
		for _, post := range []int{0, 1, 3, 30} {
			recs, raw := grepJSON(t, "zzz", b.String(), func(g *Grep) {
				g.V = true
				g.PreContext, g.PostContext = pre, post
			})
			if len(recs) != n {
				t.Errorf("pre=%d post=%d: got %d records, want %d:\n%s", pre, post, len(recs), n, raw)
				continue
			}
			for i, m := range recs {
				if m["line"] != float64(i+1) {
					t.Errorf("pre=%d post=%d: record %d has line %v, want %d", pre, post, i, m["line"], i+1)
					break
				}
			}
		}
	}
}
