// Copyright 2026 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// cmdPrune drops roots whose directories no longer exist.  cindex adds any
// path outside the existing roots as a new root and never removes one, so
// throwaway worktrees accumulate and every later refresh re-walks paths that
// are gone.
func cmdPrune(yes bool) {
	dir := projectDir("")
	idx := indexFile(dir)
	if _, err := os.Stat(idx); err != nil {
		fatalf("no index at %s", idx)
	}
	cindex, err := exec.LookPath("cindex")
	if err != nil {
		fatalf("cindex not found in PATH: %v", err)
	}

	list := exec.Command(cindex, "-list")
	list.Env = append(os.Environ(), "CSEARCHINDEX="+idx)
	list.Stderr = os.Stderr
	out, err := list.Output()
	if err != nil {
		fatalf("cindex -list: %v", err)
	}

	var live, dead []string
	for _, root := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if root == "" {
			continue
		}
		if _, err := os.Stat(root); err == nil {
			live = append(live, root)
		} else {
			dead = append(dead, root)
		}
	}

	if len(dead) == 0 {
		fmt.Printf("all %d roots exist; nothing to prune\n", len(live))
		return
	}
	fmt.Printf("%s: dropping %d root(s) that no longer exist:\n", idx, len(dead))
	for _, root := range dead {
		fmt.Printf("\t%s\n", root)
	}
	if len(live) == 0 {
		fatalf("refusing to prune: no surviving roots")
	}
	fmt.Printf("rebuilding over %d surviving root(s); every file is re-read\n", len(live))
	if !yes && !confirm() {
		fatalf("aborted")
	}

	unlock, ok := lock(idx)
	if !ok {
		fatalf("another refresh is in progress; try again")
	}
	defer unlock()

	// Build beside the old index and move it into place, so an interrupted
	// rebuild leaves the existing index intact -- cindex -reset would have
	// deleted it up front.
	os.Remove(idx + ".new")
	rebuild := exec.Command(cindex, append([]string{"-reset"}, live...)...)
	rebuild.Env = append(os.Environ(), "CSEARCHINDEX="+idx+".new")
	rebuild.Stdout, rebuild.Stderr = os.Stdout, os.Stderr
	if err := rebuild.Run(); err != nil {
		os.Remove(idx + ".new")
		fatalf("rebuild failed; %s left unchanged: %v", idx, err)
	}
	if err := os.Rename(idx+".new", idx); err != nil {
		os.Remove(idx + ".new")
		fatalf("%v", err)
	}
}

// confirm asks before a rebuild that re-reads every file.  Off a terminal
// there is nobody to ask, so the caller must have passed -y.
func confirm() bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		fatalf("not a terminal; re-run with -y to confirm")
	}
	fmt.Print("proceed? [y/N] ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false
	}
	switch strings.TrimSpace(line) {
	case "y", "Y":
		return true
	}
	return false
}
