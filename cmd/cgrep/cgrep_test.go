// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The shape of every -json record is covered by the unit tests in the regexp
// package, where the emitter lives.  What only an end-to-end run can check is
// the wiring: that the flags reach Grep and that the exit status follows grep's
// convention.

var cgrepBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "cgrep-test")
	if err != nil {
		panic(err)
	}
	cgrepBin = filepath.Join(dir, "cgrep")
	out, err := exec.Command("go", "build", "-o", cgrepBin, ".").CombinedOutput()
	if err != nil {
		panic("building cgrep: " + err.Error() + "\n" + string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// runCgrep runs the cgrep binary and returns stdout, stderr and the exit
// status.  A non-zero exit is a result, not an error: cgrep exits 1 when there
// are no matches.
func runCgrep(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	cmd := exec.Command(cgrepBin, args...)
	var out, errBuf strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("cgrep %v: %v\nstderr: %s", args, err, errBuf.String())
		}
		exitCode = ee.ExitCode()
	}
	return out.String(), errBuf.String(), exitCode
}

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestJSONFlagIsWiredUp(t *testing.T) {
	src := writeTempFile(t, "input.txt", "hello world\nfoo bar\nhello again\n")

	stdout, stderr, code := runCgrep(t, "-json", "hello", src)
	if code != 0 {
		t.Fatalf("exit = %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d NDJSON lines, want 2: %q", len(lines), stdout)
	}
	var first struct {
		File string `json:"file"`
		Line int    `json:"line"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line 0 is not valid JSON %q: %v", lines[0], err)
	}
	if first.File != src || first.Line != 1 || first.Text != "hello world" {
		t.Errorf("first record = %+v, want file %q line 1 text %q", first, src, "hello world")
	}
}

// TestExitStatus pins grep's convention, which callers script against.
func TestExitStatus(t *testing.T) {
	src := writeTempFile(t, "input.txt", "alpha\nbeta\n")

	if _, _, code := runCgrep(t, "-json", "alpha", src); code != 0 {
		t.Errorf("exit = %d on a match, want 0", code)
	}
	stdout, _, code := runCgrep(t, "-json", "zzz", src)
	if code != 1 {
		t.Errorf("exit = %d on no match, want 1", code)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("stdout on no match = %q, want empty", stdout)
	}
}

// TestInvertFlagIsWiredUp: -v selected nothing before, because the flag was
// parsed and never read.
func TestInvertFlagIsWiredUp(t *testing.T) {
	src := writeTempFile(t, "input.txt", "alpha\nbeta\ngamma\n")

	stdout, stderr, code := runCgrep(t, "-v", "-h", "alpha", src)
	if code != 0 {
		t.Fatalf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	if got, want := stdout, "beta\ngamma\n"; got != want {
		t.Errorf("cgrep -v alpha = %q, want %q", got, want)
	}
}
