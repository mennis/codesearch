// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain redirects the cache directory, which is where refresh failures and
// skipped refreshes are logged.  Without this the tests append to the
// developer's own ~/.cache/csearch/log.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "csearch-project-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CACHE_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestIsSearch(t *testing.T) {
	// The cases that the earlier shell matcher got wrong are marked.
	tests := []struct {
		cmd  string
		want bool
	}{
		{"csearch Foo", true},
		{"cgrep -i todo file.go", true},
		{"cd /x && csearch Foo", true},
		{"$(csearch Foo)", true},
		{"csearch", true},
		{"go build ./cmd/csearch && csearch Foo", true},
		{"xargs csearch Foo", true},               // missed before
		{"time csearch Foo", true},                // missed before
		{"env FOO=1 csearch Foo", true},           // missed before
		{"for f in *; do csearch $f; done", true}, // missed before
		{"ls ~/.cache/csearch", true},             // false positive: costs one refresh
		// A shared search names csearch as an argument.  Refreshing the
		// per-repository index is wasted work but harms nothing, and
		// special-casing it would reintroduce false negatives for
		// compound commands.  Pay the two seconds.
		{"csearch-project shared csearch Foo", true},
		{"/path/to/csearch-project shared cgrep -i todo", true},
		// Bare subcommands name no search and cost nothing.
		{"csearch-project path", false},
		{"csearch-project refresh", false},
		{"go test ./...", false},
		{"grep -r foo .", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isSearch(tt.cmd); got != tt.want {
			t.Errorf("isSearch(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}

func TestWithin(t *testing.T) {
	tests := []struct {
		dir, path string
		want      bool
	}{
		{"/a/b", "/a/b/c.go", true},
		{"/a/b", "/a/b/c/d.go", true},
		{"/a/b", "/a/c.go", false},
		{"/a/b", "/a/bc/d.go", false},
		{"/a/b", "/a/b", true},
	}
	for _, tt := range tests {
		if got := within(tt.dir, tt.path); got != tt.want {
			t.Errorf("within(%q, %q) = %v, want %v", tt.dir, tt.path, got, tt.want)
		}
	}
}

func TestSlugDistinguishesSamePathBase(t *testing.T) {
	a := slug("/home/me/src/codesearch")
	b := slug("/tmp/scratch/codesearch")
	if a == b {
		t.Fatalf("slug collision: %q", a)
	}
	if !strings.HasPrefix(a, "codesearch-") {
		t.Errorf("slug(%q) = %q, want a codesearch- prefix for legibility", "/home/me/src/codesearch", a)
	}
	if slug("/home/me/src/codesearch") != a {
		t.Error("slug is not deterministic")
	}
}

func TestReadPayload(t *testing.T) {
	tests := []struct {
		name        string
		stdin       string
		wantPresent bool
		wantErr     bool
		wantFile    string
		wantCommand string
	}{
		{name: "absent", stdin: "", wantPresent: false},
		{name: "whitespace only", stdin: "\n  \n", wantPresent: false},
		{name: "invalid", stdin: "{not json", wantPresent: true, wantErr: true},
		{
			name:        "edit",
			stdin:       `{"tool_input":{"file_path":"/a/b/c.go"}}`,
			wantPresent: true, wantFile: "/a/b/c.go",
		},
		{
			name:        "bash",
			stdin:       `{"tool_input":{"command":"csearch Foo"}}`,
			wantPresent: true, wantCommand: "csearch Foo",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withStdin(t, tt.stdin)
			p, present, err := readPayload()
			if present != tt.wantPresent {
				t.Errorf("present = %v, want %v", present, tt.wantPresent)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if p.ToolInput.FilePath != tt.wantFile {
				t.Errorf("file_path = %q, want %q", p.ToolInput.FilePath, tt.wantFile)
			}
			if p.ToolInput.Command != tt.wantCommand {
				t.Errorf("command = %q, want %q", p.ToolInput.Command, tt.wantCommand)
			}
		})
	}
}

// TestReadPayloadNotebook checks the field NotebookEdit actually sends.  The
// shell version read only file_path, so notebook edits never marked the
// repository dirty.
func TestReadPayloadNotebook(t *testing.T) {
	withStdin(t, `{"tool_input":{"notebook_path":"/a/b/n.ipynb"}}`)
	p, present, err := readPayload()
	if err != nil || !present {
		t.Fatalf("present=%v err=%v", present, err)
	}
	if p.ToolInput.NotebookPath != "/a/b/n.ipynb" {
		t.Errorf("notebook_path = %q, want /a/b/n.ipynb", p.ToolInput.NotebookPath)
	}
}

func withStdin(t *testing.T, s string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(s), 0666); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

func TestLockIsExclusive(t *testing.T) {
	idx := filepath.Join(t.TempDir(), "x.idx")
	unlock, ok := lock(idx)
	if !ok {
		t.Fatal("first lock failed")
	}
	if _, ok := lock(idx); ok {
		t.Error("second lock succeeded while the first was held")
	}
	unlock()
	unlock2, ok := lock(idx)
	if !ok {
		t.Fatal("lock not released")
	}
	unlock2()
}

// TestSetIndexEnvPreservesSettings is the reason init merges instead of
// printing a whole document: these files carry a permission allowlist.
func TestSetIndexEnvPreservesSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.local.json")
	existing := `{
  "env": {"OTHER": "keep me"},
  "permissions": {"allow": ["Bash(go test:*)"]}
}`
	if err := os.WriteFile(path, []byte(existing), 0666); err != nil {
		t.Fatal(err)
	}
	if err := setIndexEnv(path, "/idx/path.idx"); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("init wrote invalid JSON: %v\n%s", err, data)
	}
	env := got["env"].(map[string]any)
	if env["CSEARCHINDEX"] != "/idx/path.idx" {
		t.Errorf("CSEARCHINDEX = %v, want /idx/path.idx", env["CSEARCHINDEX"])
	}
	if env["OTHER"] != "keep me" {
		t.Errorf("existing env key lost: %v", got["env"])
	}
	perms, ok := got["permissions"].(map[string]any)
	if !ok || len(perms["allow"].([]any)) != 1 {
		t.Errorf("permissions lost: %v", got["permissions"])
	}
}

func TestSetIndexEnvCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "settings.local.json")
	if err := setIndexEnv(path, "/idx.idx"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["env"].(map[string]any)["CSEARCHINDEX"] != "/idx.idx" {
		t.Errorf("got %s", data)
	}
}

// TestSetIndexEnvRefusesUnparseable: a settings file we cannot parse is left
// untouched rather than overwritten.
func TestSetIndexEnvRefusesUnparseable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.local.json")
	const junk = "{ this is not json"
	if err := os.WriteFile(path, []byte(junk), 0666); err != nil {
		t.Fatal(err)
	}
	if err := setIndexEnv(path, "/idx.idx"); err == nil {
		t.Fatal("setIndexEnv succeeded on unparseable JSON")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != junk {
		t.Errorf("file was modified: %s", data)
	}
}

// fakeCindex puts a stub cindex on PATH that sleeps for d and then creates the
// index file, so that tests can act during a refresh.
func fakeCindex(t *testing.T, d time.Duration, exitCode int) {
	t.Helper()
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nsleep %.2f\ntouch \"$CSEARCHINDEX\"\nexit %d\n", d.Seconds(), exitCode)
	if err := os.WriteFile(filepath.Join(bin, "cindex"), []byte(script), 0777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestRefreshKeepsEditsMadeDuringTheRun is the lost-update case: an edit that
// lands while cindex is running must leave the repository dirty, so the next
// search refreshes again.  Deleting the marker after the run would drop that
// edit, and it would stay invisible to search until some later, unrelated one.
func TestRefreshKeepsEditsMadeDuringTheRun(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(t.TempDir(), "x.idx")
	t.Setenv("CSEARCHINDEX", idx)
	fakeCindex(t, 300*time.Millisecond, 0)

	if err := markDirty(dir); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- refresh(dir, io.Discard) }()

	time.Sleep(100 * time.Millisecond) // cindex is running
	if err := markDirty(dir); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dirtyFile(dir)); err != nil {
		t.Error("edit made during the refresh was lost: dirty marker gone")
	}
}

// TestRefreshClearsDirtyOnSuccess is the ordinary case.
func TestRefreshClearsDirtyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(t.TempDir(), "x.idx")
	t.Setenv("CSEARCHINDEX", idx)
	fakeCindex(t, 0, 0)

	if err := markDirty(dir); err != nil {
		t.Fatal(err)
	}
	if err := refresh(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dirtyFile(dir)); err == nil {
		t.Error("dirty marker survived a successful refresh")
	}
}

// TestRefreshLeavesDirtyOnFailure: a failed refresh must not look like a
// successful one, or the stale index becomes permanent.
func TestRefreshLeavesDirtyOnFailure(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(t.TempDir(), "x.idx")
	t.Setenv("CSEARCHINDEX", idx)
	fakeCindex(t, 0, 1)

	if err := markDirty(dir); err != nil {
		t.Fatal(err)
	}
	if err := refresh(dir, io.Discard); err == nil {
		t.Fatal("refresh reported success for a failing cindex")
	}
	if _, err := os.Stat(dirtyFile(dir)); err != nil {
		t.Error("failed refresh cleared the dirty marker; the staleness is now invisible")
	}
}

// TestRefreshIsSerialized: cindex merges through fixed sidecar files, so two
// concurrent runs on one index corrupt it.  The loser must leave the marker
// set rather than report a refresh that did not happen.
func TestRefreshIsSerialized(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(t.TempDir(), "x.idx")
	t.Setenv("CSEARCHINDEX", idx)
	fakeCindex(t, 300*time.Millisecond, 0)

	if err := markDirty(dir); err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() { first <- refresh(dir, io.Discard) }()
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	if err := refresh(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Errorf("second refresh took %v; it ran concurrently instead of skipping", elapsed)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	// The refresh that held the lock owns the marker it moved aside;
	// edits arriving during the run are covered by
	// TestRefreshKeepsEditsMadeDuringTheRun.
	if _, err := os.Stat(dirtyFile(dir) + ".inflight"); err == nil {
		t.Error("in-flight marker left behind")
	}
}
