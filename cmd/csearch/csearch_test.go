package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/codesearch/regexp"
)

func TestSearchNamesParallelMatchesSequential(t *testing.T) {
	tmp := t.TempDir()
	paths := []string{
		filepath.Join(tmp, "b.txt"),
		filepath.Join(tmp, "a.txt"),
		filepath.Join(tmp, "c.txt"),
	}
	contents := []string{
		"foo\nbar\n",
		"x\nfoo\nfoo\n",
		"baz\n",
	}
	for i, path := range paths {
		if err := os.WriteFile(path, []byte(contents[i]), 0666); err != nil {
			t.Fatal(err)
		}
	}

	pat := "(?m)foo"
	re, err := regexp.Compile(pat)
	if err != nil {
		t.Fatal(err)
	}

	var seqOut, parOut bytes.Buffer
	seq := regexp.Grep{Regexp: re, Stdout: &seqOut, Stderr: &seqOut}
	searchNamesSequential(&seq, pat, paths)

	par := regexp.Grep{Stdout: &parOut, Stderr: &parOut}
	searchNamesParallel(&par, pat, paths)

	if seqOut.String() != parOut.String() {
		t.Fatalf("parallel output mismatch\nseq:\n%s\npar:\n%s", seqOut.String(), parOut.String())
	}
	if seq.Match != par.Match || seq.Matches != par.Matches {
		t.Fatalf("parallel match summary = (%v, %d), want (%v, %d)", par.Match, par.Matches, seq.Match, seq.Matches)
	}
}

// TestJSONOutputParallelIsValidNDJSON checks the property that only csearch
// can break: it searches files in parallel and reorders the buffered output to
// match the sequential order.  A record split across that boundary would still
// look like output but would no longer parse a line at a time, which is the
// one thing -json promises.  The record shapes themselves are covered by the
// unit tests in the regexp package.
func TestJSONOutputParallelIsValidNDJSON(t *testing.T) {
	tmp := t.TempDir()
	var paths []string
	for i := 0; i < 50; i++ {
		path := filepath.Join(tmp, fmt.Sprintf("f%02d.txt", i))
		// Enough matches per file that the workers interleave.
		var b strings.Builder
		for j := 0; j < 20; j++ {
			fmt.Fprintf(&b, "padding %d\nneedle %d %d\n\n", j, i, j)
		}
		if err := os.WriteFile(path, []byte(b.String()), 0666); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}

	pat := "(?m)needle"
	re, err := regexp.Compile(pat)
	if err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	g := regexp.Grep{Regexp: re, Stdout: &out, Stderr: &errBuf, JSON: true}
	searchNamesParallel(&g, pat, paths)
	if errBuf.Len() > 0 {
		t.Errorf("stderr: %s", errBuf.String())
	}

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 50*20 {
		t.Fatalf("got %d records, want %d", len(lines), 50*20)
	}
	for i, line := range lines {
		var m struct {
			File string `json:"file"`
			Line int    `json:"line"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("record %d is not valid JSON: %q: %v", i, line, err)
		}
		if m.File == "" || m.Line == 0 || !strings.HasPrefix(m.Text, "needle") {
			t.Fatalf("record %d = %+v, want a populated needle match", i, m)
		}
	}
}
