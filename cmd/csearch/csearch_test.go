package main

import (
	"bytes"
	"os"
	"path/filepath"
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
