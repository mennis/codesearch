# Using codesearch with AI coding agents

`csearch` answers whole-repo regex queries from a trigram index instead of
walking the tree, which is what makes it fast on a large repo. `cgrep` is a
grep replacement for files you name: same RE2 patterns, same flags, same
`-json` output as `csearch`, but it reads the files you give it and does **not**
use the index. Most coding agents reach for `grep` by default; to redirect
them, drop the appropriate snippet below into the file that agent reads on
startup.

The `-json` flag (NDJSON output) on both tools is intended for agent
consumption — one record per line, parseable with `jq -c`.

To reproduce the search-speed claim on your own tree rather than taking it on
faith, `cmd/searchbench` runs the query corpus in `bench/ai-search-linux.txt`
— queries shaped like the ones an agent actually issues — against both tools.

Before adopting any snippet, read the next two sections. An agent that edits
code will outrun its index within seconds, and the index does not contain
everything `grep` would find.

---

## What the index does not contain

`csearch` reports only what `cindex` indexed, and `cindex` skips more than the
name suggests. It skips:

- **every path whose name begins with `.`**, directories included — so
  `.github/workflows/`, `.golangci.yml`, `.gitignore`, and dotfiles generally
  are absent;
- files containing a NUL byte or invalid UTF-8;
- files longer than 1 GB;
- files with **a line longer than 2000 bytes** — minified JavaScript, generated
  code, lockfiles, single-line JSON;
- files with more than 20000 distinct trigrams, which is the "probably not
  text" heuristic.

Demonstrated:

    $ cindex tree && csearch -l UNIQUETOKEN      $ grep -rl UNIQUETOKEN tree
    tree/sub/normal.txt                           tree/.hiddenrc
                                                  tree/sub/normal.txt
                                                  tree/.github/workflows/ci.yml

This matters more for an agent than for a person, because an agent reports
"no references found" and moves on. The snippets below all say to fall back to
`grep`/`find` for these cases; keep that clause if you edit them.

`cgrep` searches the files you name, so none of this applies to it. It has a
different discrepancy with grep, inherited from Go's regexp package: in
multi-line mode `$` also matches at the end of the text, so `^$` reports one
more line than `grep` does for a file that ends in a newline.

---

## Keeping the index fresh

An agent changes a batch of files and then searches. If the index has not been
refreshed in between, the search answers from the old contents: new code is
missing, deleted code is still there. The fix has to account for what a refresh
actually costs.

`cindex` has no per-file change tracking. Every run walks the named roots,
re-reads every file under them, and merges the result with the *entire* master
index. The merge dominates, so the cost tracks the size of the index rather
than the number of files that changed. Measured on an M2 Max, with the master
index built from a 93k-file Linux tree and the page cache warm:

| master index | re-index 1 file | re-index 685 files | full walk (93k files) |
|---|---|---|---|
| 186 KB (one repo) | 0.06 s | — | 0.06 s |
| 92 MB (Linux tree) | 2.4 s | 2.6 s | 10 s |
| 1.1 GB (whole machine) | 31 s | — | minutes |

To reproduce on your own tree: build an index of it, `touch` one file, and time
`cindex <root>`; then time it again after touching a few hundred.

Two rules follow.

**Give each repository its own index.** A single machine-wide index makes every
refresh cost seconds to minutes, and unrelated projects pay for each other's
size. Point `CSEARCHINDEX` at a per-repository file and the same refresh costs
milliseconds.

**Refresh once per batch of edits, not once per edit.** Re-indexing one file
costs the same as re-indexing the whole repository, so per-edit refreshes buy
nothing and multiply the cost. Refresh lazily — when a search is about to run
and something has changed since the last refresh.

Refreshing a *subtree* is safe and precise: `cindex <path>` on a path already
under an indexed root updates changed files, drops deleted ones, and does not
add a new root. But `cindex <path>` on a path *outside* every existing root
adds it as a permanent root. That is how throwaway worktrees accumulate:

    $ cindex -list
    /Users/me/src
    /tmp/pr-1234-review        <- deleted weeks ago, still indexed
    /tmp/pr-1235-review        <- likewise

Re-indexing whole roots rather than individual files avoids this entirely.

### Claude Code: automatic refresh

`cmd/csearch-project` implements the lazy-refresh scheme, and
`.claude/settings.json` in this repository wires it up:

- a `PostToolUse` hook on `Edit|Write|MultiEdit|NotebookEdit` records that the
  repository changed — one file created, no indexing;
- a `PreToolUse` hook on `Bash` re-indexes the repository, but only when the
  command about to run mentions `csearch` or `cgrep` *and* something has
  changed since the last refresh.

Sessions that never search pay nothing; a batch of fifty edits followed by one
search pays for exactly one refresh.

Install it alongside the other commands and set the repository up:

    $ go install github.com/google/codesearch/cmd/...@latest
    $ csearch-project init /path/to/repo

`init` builds the per-repository index under `$XDG_CACHE_HOME/csearch` (default
`~/.cache/csearch`) and merges `CSEARCHINDEX` into that repository's
`.claude/settings.local.json`, leaving the rest of that file alone. Copy the
`hooks` block from `.claude/settings.json` into the repository as well.

`CSEARCHINDEX` is what makes the two halves agree: the hooks refresh the index
that `csearch` will read. Without it, `csearch` reads the machine-wide index
while a refresh would write a per-repository one, so the hooks decline to run
and say so once rather than refreshing a file no search consults.

Other subcommands:

    csearch-project path      print the index file this repository uses
    csearch-project refresh   re-index now, unconditionally
    csearch-project prune     drop roots that no longer exist
    csearch-project shared    run a command against the machine-wide index

`prune` rebuilds the index over the surviving roots only; it asks first, and
requires `-y` when not run from a terminal. Refreshes are serialized by a lock
file and failures are appended to `$XDG_CACHE_HOME/csearch/log`, since a hook
that fails silently is indistinguishable from one that works.

### Searching outside the repository

Scoping `CSEARCHINDEX` to one repository is the point — it is what makes a
refresh cost milliseconds — but it also means `csearch` no longer reaches your
other projects. When you want the machine-wide sweep, ask for it explicitly:

    $ csearch-project shared csearch 'func Dial'
    $ csearch-project shared cgrep -i todo

That runs the given command with `CSEARCHINDEX` pointed at the machine-wide
index (`~/.csearchindex`, or `$CSEARCH_SHARED_INDEX`) and leaves the
per-repository one alone. With no command it just prints the path, so
`CSEARCHINDEX=$(csearch-project shared)` works in a script.

Nothing refreshes the machine-wide index — a refresh there costs seconds to
minutes, which is not something a search should trigger — so its answers are as
of the last explicit `cindex` run, and your recent edits will be missing. A
shared search does still refresh the *per-repository* index if the repository
is dirty, because the command names `csearch`: that costs a couple of seconds
and nothing else. Recognising the shared case would mean a narrower match, and
a narrower match is how a real search gets missed.

### Other agents

Without hooks, the equivalent instruction is to refresh after a batch of edits
and before searching — not after each edit. The snippets below say so.

---

## Claude Code

Save as `CLAUDE.md` at the repo root (or in `~/.claude/CLAUDE.md` for a global rule).

```markdown
## Code Search Tools

This codebase is indexed with codesearch. Prefer these tools over grep/find for searching:

- **`csearch <pattern>`** — index-backed search of the whole repository (fast, regex-aware); `-i` for case-insensitive, `-f <regexp>` to filter by filename, `-A`/`-B`/`-C` for context lines, `-l` for filenames only, `-c` for counts, `-html` for HTML output, `-json` for newline-delimited JSON (NDJSON)
  - `-json` emits one record per line, always with `file`, `line` and `text`; with `-A`/`-B`/`-C` it also carries `before` and `after` arrays, both always present and possibly empty
  - With `-l`, each record has only `file`; with `-c`, `file` and `count`
  - Parse line-by-line with `jq -c` or equivalent
- **`cgrep <pattern> [file...]`** — grep replacement for files you name; same patterns, flags and `-json` as csearch. It reads the files directly and does not use the index, so it always sees your latest edits
- **`cindex [path]`** — re-index files; `-list` to show indexed paths, `-reset` to discard and rebuild
- **`csweb`** — web UI for browsing search results, served at `localhost:2473`

The index refreshes itself: a hook re-indexes this repository before any `csearch`/`cgrep` run that follows an edit. You do not need to run `cindex` by hand, and you should not run it after each edit — a refresh costs the same whether one file changed or a thousand.

`csearch` does not index paths beginning with `.` (so `.github/` and dotfiles are invisible to it), files with lines longer than 2000 bytes, or non-text files. Use `grep`/`find` for those, and for a file you edited seconds ago outside the hook's view.

Searches are scoped to this repository. To search every indexed repository on the machine, run `csearch-project shared csearch <pattern>`; the machine-wide index is not auto-refreshed, so it will not reflect recent edits.
```

You may also want to pre-allow the commands in `.claude/settings.json` so the
agent doesn't prompt on every call:

```json
{
  "permissions": {
    "allow": ["Bash(csearch:*)", "Bash(cgrep:*)", "Bash(cindex:*)", "Bash(csearch-project:*)"]
  }
}
```

---

## Cursor

Save as `.cursor/rules/codesearch.mdc` (project rule) or paste into Cursor
Settings → Rules for AI (global). Cursor reads `.mdc` files with optional
frontmatter; the body is plain markdown.

```markdown
---
description: Prefer codesearch (csearch/cgrep) over grep for searching this repo
alwaysApply: true
---

This codebase is indexed with codesearch. Prefer these tools over grep/find:

- `csearch <pattern>` — index-backed regex search across the whole tree.
  Flags: `-i` case-insensitive, `-f <re>` filter filenames, `-A`/`-B`/`-C` context,
  `-l` files only, `-c` count, `-json` NDJSON output (preferred for tool parsing).
- `cgrep <pattern> [file...]` — grep replacement for files you name. Not
  index-backed, so it always reflects the current contents. Supports `-i`,
  `-A`/`-B`/`-C`, `-v`, `-json`.
- `cindex <repo-root>` — refresh the index. Run it after a batch of edits and
  before searching, not after each edit: a refresh costs the same whether one
  file changed or a thousand.

`-json` emits one record per line: always `file`, `line` and `text`, plus
`before` and `after` when a context flag is given. With `-l`: only `file`.
With `-c`: `file` and `count`. Parse with `jq -c`.

Fall back to `grep`/`find` when the index may not have the answer: it omits
paths beginning with `.` (including `.github/`), files with lines over 2000
bytes, non-text files, and anything edited since the last `cindex`.
```

---

## GitHub Copilot (Chat / Coding Agent)

Save as `.github/copilot-instructions.md` at the repo root. Copilot reads this
automatically for chat and the coding agent.

```markdown
# Repository instructions for Copilot

## Searching this codebase

This repo is indexed with codesearch. Use these instead of `grep`/`find`:

- `csearch <regexp>` for index-backed whole-repo regex search. Useful flags:
  `-i` (case-insensitive), `-f <re>` (filter filenames), `-A`/`-B`/`-C`
  (context lines), `-l` (files only), `-c` (counts), `-json` (NDJSON: one
  record per line with `file`, `line`, `text`, plus `before`/`after` when a
  context flag is given).
- `cgrep <regexp> [file...]` for grep-style search of files you name. It reads
  the files directly rather than the index.
- `cindex <repo-root>` to refresh the index. Run it after a batch of edits and
  before searching, not after each edit — a refresh costs the same whether one
  file changed or a thousand.

Prefer `-json` when piping search output into other tools. Fall back to
`grep`/`find` when the index may not have the answer: it omits paths beginning
with `.` (including `.github/`), files with lines over 2000 bytes, non-text
files, and edits made since the last `cindex`.
```

---

## Aider

Aider reads `CONVENTIONS.md` (or any file passed via `--read`). Add a section
like:

```markdown
## Searching the codebase

Use `csearch <regexp>` instead of `grep` for repo-wide search — it is
index-backed and much faster. Use `cgrep <regexp> [file...]` instead of `grep`
for specific files; it reads the files directly, so it always sees your latest
edits. Both support `-json` for newline-delimited JSON (`file`, `line`, `text`,
plus `before`/`after` with context flags). Run `cindex <repo-root>` to refresh
the index after a batch of edits and before searching — not after each edit,
since a refresh costs the same whether one file changed or a thousand.

`csearch` cannot see paths beginning with `.` (including `.github/`), files
with lines over 2000 bytes, or non-text files; use `grep`/`find` for those.
```

Then point Aider at it: `aider --read CONVENTIONS.md`, or add to `.aider.conf.yml`:

```yaml
read: CONVENTIONS.md
```

---

## Generic / multi-agent (`AGENTS.md`)

Several tools (Cursor, Aider, Continue, OpenAI Codex CLI, and others) have
converged on reading a top-level `AGENTS.md`. If you maintain one, include:

```markdown
## Search

This repo is indexed with [codesearch](https://github.com/google/codesearch).
Prefer `csearch` over `grep` for whole-repo search; it answers from a trigram
index. Use `cgrep` for specific files — it is a grep replacement rather than an
index reader, so it always reflects the current contents. Both support `-json`
(NDJSON) output suitable for tool parsing: each line is
`{"file":...,"line":...,"text":...}`, plus `before`/`after` arrays when
`-A`/`-B`/`-C` are passed. With `-l` only `file`; with `-c` only `file` and
`count`. Run `cindex <repo-root>` to refresh the index after a batch of edits
and before searching — not after each edit, since a refresh costs the same
whether one file changed or a thousand. `csearch` does not index paths
beginning with `.`, files with lines over 2000 bytes, or non-text files; fall
back to `grep`/`find` for those.
```

---

## Quick verification

After installing the rule, ask the agent something like *"find every reference
to `RegexpQuery` in this repo"* and confirm it runs `csearch` (or `csearch
-json`) rather than `grep -r`. If it still reaches for `grep`, the rule file
isn't being loaded — double-check the path and filename.

To check the refresh hooks are working, edit a file to add a unique token, then
ask the agent to search for it. If the search misses, look at
`$XDG_CACHE_HOME/csearch/log` (default `~/.cache/csearch/log`) — a failed
refresh is recorded there.
