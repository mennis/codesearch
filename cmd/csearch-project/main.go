// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Csearch-project keeps a per-repository codesearch index fresh for AI coding
// agents.  See AI_AGENTS.md for how to wire it into Claude Code hooks.
//
// Refreshing costs time proportional to the size of the whole index, not to
// the number of files that changed: cindex rebuilds the named roots and then
// merges the result with the entire master index.  Re-indexing one file and
// re-indexing a thousand cost the same.  Two consequences shape this command:
//
// Keep one index per repository.  Against a 92MB index a refresh takes about
// 2s; against a 1.1GB index of everything on the machine, 31s.
//
// Refresh once per batch of edits, not once per edit.  hook-post only records
// that something changed; hook-pre pays for the refresh, and only when a
// search is about to run.
//
// Re-indexing a whole root, rather than the individual files that changed, is
// deliberate: cindex adds any path outside the existing roots as a new root,
// so per-file refreshes would grow the root list without bound.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const usageMessage = `usage: csearch-project command [dir]

	path [dir]		print the index file this repository uses
	init [dir]		build the index and configure this repository
	refresh [dir]		re-index the repository now
	prune [-y]		drop roots that no longer exist from the index
	shared [command...]	run command against the machine-wide index
	hook-post [dir]		mark the repository dirty (PostToolUse hook)
	hook-pre [dir]		refresh if dirty and a search is next (PreToolUse hook)

Dir defaults to $CLAUDE_PROJECT_DIR, then the enclosing git work tree, then the
working directory.  The hook commands read the hook payload on stdin.

Setting CSEARCHINDEX scopes searches to one repository.  To search everything
on the machine from inside such a repository:

	csearch-project shared csearch SomePattern

With no command, "csearch-project shared" prints the machine-wide index path.
`

func usage() {
	fmt.Fprint(os.Stderr, usageMessage)
	os.Exit(2)
}

// fatalf reports a fatal error to stderr and to the log, and exits.
func fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(os.Stderr, "csearch-project: %s\n", msg)
	logf("%s", msg)
	os.Exit(1)
}

// logf appends a line to the cache log.  Hooks run with their output
// discarded, so this file is the only record that a refresh failed; without it
// a broken hook is indistinguishable from a working one, and every later
// search quietly answers from a stale index.
func logf(format string, args ...any) {
	dir, err := cacheDir()
	if err != nil {
		return
	}
	if err := os.MkdirAll(dir, 0777); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
	}
	cmd, rest := args[0], args[1:]

	// shared takes an arbitrary command line, not a directory.
	if cmd == "shared" {
		cmdShared(rest)
		return
	}
	if cmd == "prune" {
		yes := len(rest) > 0 && rest[0] == "-y"
		cmdPrune(yes)
		return
	}

	var dirArg string
	if len(rest) > 0 {
		dirArg = rest[0]
	}
	dir := projectDir(dirArg)

	switch cmd {
	case "path":
		fmt.Println(indexFile(dir))
	case "init":
		cmdInit(dir)
	case "refresh":
		if err := refresh(dir, os.Stderr); err != nil {
			fatalf("%v", err)
		}
	case "hook-post":
		cmdHookPost(dir)
	case "hook-pre":
		cmdHookPre(dir)
	default:
		usage()
	}
}

// projectDir resolves the repository this invocation is about.  An
// unresolvable directory is fatal: continuing would index the wrong tree, or
// an empty path, and the only symptom would be searches that answer nothing.
func projectDir(arg string) string {
	d := arg
	if d == "" {
		d = os.Getenv("CLAUDE_PROJECT_DIR")
	}
	if d == "" {
		if out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
			d = strings.TrimSpace(string(out))
		}
	}
	if d == "" {
		var err error
		if d, err = os.Getwd(); err != nil {
			fatalf("cannot determine working directory: %v", err)
		}
	}
	abs, err := filepath.Abs(d)
	if err != nil {
		fatalf("%s: %v", d, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		fatalf("%s: %v", abs, err)
	}
	if !fi.IsDir() {
		fatalf("%s: not a directory", abs)
	}
	return abs
}

func cacheDir() (string, error) {
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "csearch"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "csearch"), nil
}

// slug names the cache entry for a repository: the base name for legibility
// plus a hash of the full path, so that two repositories called "codesearch"
// do not share an index.
func slug(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return filepath.Base(dir) + "-" + hex.EncodeToString(sum[:6])
}

// indexFile is the index csearch will read.  An explicit CSEARCHINDEX wins, so
// that a refresh always updates the same file the agent's searches consult.
func indexFile(dir string) string {
	if f := os.Getenv("CSEARCHINDEX"); f != "" {
		return f
	}
	return cacheIndexFile(dir)
}

// cacheIndexFile is the index this repository gets by default, ignoring any
// ambient CSEARCHINDEX.  init uses it rather than indexFile: running
// "csearch-project init otherrepo" from inside a repository that already has
// CSEARCHINDEX set must not point otherrepo at this repository's index.
func cacheIndexFile(dir string) string {
	d, err := cacheDir()
	if err != nil {
		fatalf("cannot determine cache directory: %v", err)
	}
	return filepath.Join(d, slug(dir)+".idx")
}

// dirtyFile is the marker recording that dir changed since its last refresh.
// It sits beside the index it refers to, so switching CSEARCHINDEX switches
// the marker too and one index's staleness is never charged to another.
func dirtyFile(dir string) string {
	return dirtyFor(indexFile(dir))
}

func dirtyFor(idx string) string {
	return idx + ".dirty"
}

// sharedIndex is the machine-wide index -- the one cindex uses when
// CSEARCHINDEX is unset.  It is the escape hatch from per-repository scoping,
// not a default.
func sharedIndex() string {
	if f := os.Getenv("CSEARCH_SHARED_INDEX"); f != "" {
		return f
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fatalf("cannot determine home directory: %v", err)
	}
	return filepath.Join(home, ".csearchindex")
}

// scoped reports whether CSEARCHINDEX is set.  When it is not, csearch reads
// the machine-wide index while a refresh here would write the per-repository
// one: the two disagree, and the disagreement is invisible.  The hooks decline
// to run rather than refresh a file that no search will read.
func scoped() bool {
	return os.Getenv("CSEARCHINDEX") != ""
}

// warnUnscoped explains the declined refresh once, then stays quiet: a hook
// that printed this on every command would be noise, and one that printed it
// never would leave a silently stale index.
func warnUnscoped(dir string) {
	msg := fmt.Sprintf("CSEARCHINDEX is not set, so searches read %s and this hook will not refresh it (a machine-wide refresh costs seconds to minutes).\n\tRun: csearch-project init %s", sharedIndex(), dir)
	cd, err := cacheDir()
	if err != nil {
		return
	}
	marker := filepath.Join(cd, "unscoped-warned")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if err := os.MkdirAll(cd, 0777); err == nil {
		os.WriteFile(marker, []byte(msg+"\n"), 0666)
	}
	fmt.Fprintf(os.Stderr, "csearch-project: %s\n", msg)
	logf("%s", msg)
}

// lock takes an exclusive lock on the index.  cindex merges through fixed
// sidecar files ($idx~ and $idx~~), so two concurrent runs clobber each
// other's temporaries and rename a corrupt result into place.  Agents run
// tool calls in parallel, so this is reachable, not theoretical.
func lock(idx string) (unlock func(), ok bool) {
	name := idx + ".lock"
	const stale = 30 * time.Minute
	if fi, err := os.Stat(name); err == nil && time.Since(fi.ModTime()) > stale {
		logf("removing stale lock %s (%s old)", name, time.Since(fi.ModTime()).Round(time.Second))
		os.Remove(name)
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return nil, false
	}
	fmt.Fprintf(f, "%d\n", os.Getpid())
	f.Close()
	return func() { os.Remove(name) }, true
}

// refresh re-indexes dir into its index.  It is safe to lose the race: a
// caller that cannot take the lock leaves the dirty marker in place, so the
// next search refreshes instead.
func refresh(dir string, out io.Writer) error {
	return refreshInto(dir, indexFile(dir), out)
}

// refreshInto re-indexes dir into the named index.
func refreshInto(dir, idx string, out io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(idx), 0777); err != nil {
		return err
	}
	cindex, err := exec.LookPath("cindex")
	if err != nil {
		return fmt.Errorf("cindex not found in PATH: %w", err)
	}

	unlock, ok := lock(idx)
	if !ok {
		logf("%s: refresh already in progress; skipped", dir)
		return nil
	}
	defer unlock()

	// Move the dirty marker aside before indexing rather than deleting it
	// after.  An edit that lands during the run creates a fresh marker, and
	// deleting the marker afterwards would discard that edit -- it would
	// stay invisible to search until some later, unrelated edit.
	dirty := dirtyFor(idx)
	inflight := dirty + ".inflight"
	os.Remove(inflight)
	renamed := os.Rename(dirty, inflight) == nil

	cmd := exec.Command(cindex, dir)
	cmd.Env = append(os.Environ(), "CSEARCHINDEX="+idx)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		if renamed {
			// Put the repository back in the dirty state so the next
			// search retries, unless a newer edit already did.
			if _, statErr := os.Stat(dirty); statErr != nil {
				os.Rename(inflight, dirty)
			}
		}
		os.Remove(inflight)
		return fmt.Errorf("cindex %s: %w", dir, err)
	}
	os.Remove(inflight)
	return nil
}

func cmdInit(dir string) {
	idx := cacheIndexFile(dir)
	if env := os.Getenv("CSEARCHINDEX"); env != "" && env != idx {
		fmt.Fprintf(os.Stderr, "csearch-project: ignoring CSEARCHINDEX=%s from the environment; %s gets its own index\n", env, dir)
	}
	fmt.Fprintf(os.Stderr, "indexing %s into %s\n", dir, idx)
	if err := refreshInto(dir, idx, os.Stderr); err != nil {
		fatalf("%v", err)
	}
	settings := filepath.Join(dir, ".claude", "settings.local.json")
	if err := setIndexEnv(settings, idx); err != nil {
		fmt.Fprintf(os.Stderr, "csearch-project: %v\n\n", err)
		fmt.Printf("Merge this into %s so this repository's searches and\nrefreshes use its own index instead of the shared one:\n\n  \"env\": { \"CSEARCHINDEX\": %q }\n", settings, idx)
		return
	}
	fmt.Printf("set CSEARCHINDEX in %s\n", settings)
}

// setIndexEnv merges CSEARCHINDEX into an existing settings file rather than
// overwriting it: these files carry a permission allowlist that is expensive
// to rebuild, and printing a whole JSON document invites pasting over it.
func setIndexEnv(path, idx string) error {
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil && len(strings.TrimSpace(string(data))) > 0:
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("%s: not valid JSON, leaving it alone: %w", path, err)
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s: %w", path, err)
	}

	env, _ := settings["env"].(map[string]any)
	if env == nil {
		if _, ok := settings["env"]; ok {
			return fmt.Errorf(`%s: "env" is not an object, leaving it alone`, path)
		}
		env = map[string]any{}
	}
	env["CSEARCHINDEX"] = idx
	settings["env"] = env

	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		return err
	}
	// Write and rename so an interrupted init cannot truncate the file.
	tmp := path + ".new"
	if err := os.WriteFile(tmp, out, 0666); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// cmdShared runs a command against the machine-wide index rather than this
// repository's.  Nothing refreshes that index here: it spans the whole
// machine, so a refresh costs seconds to minutes and is not something a search
// should trigger.  Treat its answers as of the last explicit cindex run.
func cmdShared(args []string) {
	idx := sharedIndex()
	if len(args) == 0 {
		fmt.Println(idx)
		return
	}
	if _, err := os.Stat(idx); err != nil {
		fatalf("no machine-wide index at %s", idx)
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		fatalf("%s: %v", args[0], err)
	}
	cmd := exec.Command(path, args[1:]...)
	cmd.Env = append(os.Environ(), "CSEARCHINDEX="+idx)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		fatalf("%s: %v", args[0], err)
	}
}
