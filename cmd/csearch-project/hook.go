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
	"regexp"
	"strings"
)

// hookPayload is the part of a Claude Code hook payload this command reads.
// Edit, Write and MultiEdit report file_path; NotebookEdit reports
// notebook_path.  Everything else in the payload is ignored.
type hookPayload struct {
	ToolInput struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
	} `json:"tool_input"`
}

// maxPayload bounds the hook payload read.  A Write of a large file carries
// its whole content, so the limit is generous, but it is not unbounded.
const maxPayload = 32 << 20

// readPayload decodes the hook payload on stdin.  It distinguishes "no
// payload" (a hand-run invocation with no stdin) from "a payload I could not
// understand", because the two call for opposite responses: do nothing, and
// assume the worst, respectively.
func readPayload() (p hookPayload, present bool, err error) {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxPayload))
	if err != nil {
		return p, false, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return p, false, nil
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, true, err
	}
	return p, true, nil
}

// cmdHookPost records that the repository changed.  It must stay cheap: it
// runs after every edit.  The actual re-index happens in cmdHookPre.
func cmdHookPost(dir string) {
	p, present, err := readPayload()
	switch {
	case !present:
		return
	case err != nil:
		// Cannot tell what changed.  Marking dirty costs one refresh;
		// not marking it costs a wrong answer to the next search, so
		// resolve the doubt towards the cheap mistake.
		logf("hook-post: %v; marking %s dirty anyway", err, dir)
	default:
		path := p.ToolInput.FilePath
		if path == "" {
			path = p.ToolInput.NotebookPath
		}
		if path != "" && !within(dir, path) {
			return // edit outside this repository; nothing to refresh
		}
	}
	if err := markDirty(dir); err != nil {
		logf("hook-post: %v", err)
	}
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, abs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func markDirty(dir string) error {
	name := dirtyFile(dir)
	if err := os.MkdirAll(filepath.Dir(name), 0777); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0666)
	if err != nil {
		return err
	}
	return f.Close()
}

// searchCommand matches csearch and cgrep wherever they appear as words.
//
// The earlier version of this matched only where a command name can begin, to
// avoid refreshing for a command that merely names the index directory.  That
// traded the wrong way round.  A needless refresh costs a couple of seconds; a
// missed one costs a search that answers from a stale index and reports code
// as absent when it exists.  "xargs csearch", "time csearch", "env X=1
// csearch" and "for f in *; do csearch $f; done" were all missed.  Match
// broadly and pay for the occasional false positive.
var searchCommand = regexp.MustCompile(`\b(csearch|cgrep)\b`)

// isSearch reports whether cmd runs csearch or cgrep.  Invocations of
// csearch-project itself do not count: "csearch-project shared csearch ..."
// deliberately searches the machine-wide index, which this command never
// refreshes.
func isSearch(cmd string) bool {
	return searchCommand.MatchString(strings.ReplaceAll(cmd, "csearch-project", ""))
}

// cmdHookPre refreshes the index when a search is about to run and something
// has changed since the last refresh.  Everything else passes through
// untouched.
func cmdHookPre(dir string) {
	if _, err := os.Stat(dirtyFile(dir)); err != nil {
		return
	}
	if !scoped() {
		warnUnscoped(dir)
		return
	}
	p, present, err := readPayload()
	if !present {
		return
	}
	if err != nil {
		// Same reasoning as hook-post: an unreadable command might be a
		// search, and the repository is already known to be dirty.
		logf("hook-pre: %v; refreshing %s anyway", err, dir)
	} else if !isSearch(p.ToolInput.Command) {
		return
	}
	var out strings.Builder
	if err := refresh(dir, &out); err != nil {
		logf("hook-pre: %v\n%s", err, out.String())
		fmt.Fprintf(os.Stderr, "csearch-project: index refresh failed: %v\n", err)
	}
}
