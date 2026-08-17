// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runCgrep invokes the cgrep binary in the current package via `go run`
// and returns stdout. A non-zero exit (cgrep returns 1 when there are no
// matches) is reported via the returned exit code rather than as an error,
// so callers can assert on it.
func runCgrep(t *testing.T, args ...string) (stdout string, exitCode int) {
	t.Helper()
	cmd := exec.Command("go", "run", ".")
	cmd.Args = append(cmd.Args, args...)
	var errBuf strings.Builder
	cmd.Stderr = &errBuf
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return string(out), ee.ExitCode()
		}
		t.Fatalf("go run cgrep %v failed: %v\nstderr: %s", args, err, errBuf.String())
	}
	return string(out), 0
}

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestJSONFlagMatches(t *testing.T) {
	src := writeTempFile(t, "input.txt", "hello world\nfoo bar\nhello again\n")

	out, code := runCgrep(t, "-json", "hello", src)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; output: %s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 NDJSON lines, got %d: %q", len(lines), out)
	}

	wantLines := []int{1, 3}
	wantText := []string{"hello world", "hello again"}
	for i, line := range lines {
		var m struct {
			File  string `json:"file"`
			Line  int    `json:"line"`
			Text  string `json:"text"`
			Count int    `json:"count"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %d: invalid JSON %q: %v", i, line, err)
		}
		if m.File != src {
			t.Errorf("line %d: file = %q, want %q", i, m.File, src)
		}
		if m.Line != wantLines[i] {
			t.Errorf("line %d: line = %d, want %d", i, m.Line, wantLines[i])
		}
		if m.Text != wantText[i] {
			t.Errorf("line %d: text = %q, want %q", i, m.Text, wantText[i])
		}
		if m.Count != 0 {
			t.Errorf("line %d: count = %d, want 0 (count should be omitted on match records)", i, m.Count)
		}
	}
}

func TestJSONFlagListOnly(t *testing.T) {
	src := writeTempFile(t, "input.txt", "alpha\nbeta\nalpha\n")

	out, code := runCgrep(t, "-json", "-l", "alpha", src)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; output: %s", code, out)
	}
	line := strings.TrimSpace(out)
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if m["file"] != src {
		t.Errorf("file = %v, want %q", m["file"], src)
	}
	// -l emits only the file field.
	for _, k := range []string{"line", "text", "count", "before", "after"} {
		if _, ok := m[k]; ok {
			t.Errorf("unexpected field %q in -l output: %v", k, m)
		}
	}
}

func TestJSONFlagCount(t *testing.T) {
	src := writeTempFile(t, "input.txt", "x\nfoo\nfoo\nbar\nfoo\n")

	out, code := runCgrep(t, "-json", "-c", "foo", src)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; output: %s", code, out)
	}
	line := strings.TrimSpace(out)
	var m struct {
		File  string `json:"file"`
		Count int    `json:"count"`
		Line  int    `json:"line"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if m.File != src {
		t.Errorf("file = %q, want %q", m.File, src)
	}
	if m.Count != 3 {
		t.Errorf("count = %d, want 3", m.Count)
	}
	if m.Line != 0 || m.Text != "" {
		t.Errorf("-c output should not include line/text, got line=%d text=%q", m.Line, m.Text)
	}
}

func TestJSONFlagNoMatches(t *testing.T) {
	src := writeTempFile(t, "input.txt", "alpha\nbeta\n")

	out, code := runCgrep(t, "-json", "zzz", src)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (cgrep exits 1 on no matches); output: %s", code, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("expected empty stdout on no matches, got %q", out)
	}
}
