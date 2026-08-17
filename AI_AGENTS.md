# Using codesearch with AI coding agents

`csearch` and `cgrep` are dramatically faster than `grep`/`ripgrep` on large
repos because they use a trigram index. Most coding agents will reach for
`grep` by default. To redirect them, drop the appropriate snippet below into
the file that agent reads on startup.

The `-json` flag (NDJSON output) on both tools is specifically intended for
agent consumption — one JSON object per line, easy to parse with `jq -c`.

Before adopting any of the snippets, run `cindex <repo-root>` once to build
the initial index, then read the next section — an agent that edits code will
outrun its index within seconds, and nothing refreshes it automatically.

---

## Keeping the index fresh

An agent changes a batch of files and then searches. If the index has not been
refreshed in between, the search answers from the old contents: new code is
missing, deleted code is still there. The fix has to account for what a refresh
actually costs.

`cindex` has no per-file change tracking. Every run walks the named roots,
re-reads every file under them, and merges the result with the *entire* master
index. The merge dominates, so the cost tracks the size of the index rather
than the number of files that changed. Measured on an M2 Max:

| master index | re-index 1 file | re-index 685 files | full walk (93k files) |
|---|---|---|---|
| 186 KB (one repo) | 0.06 s | — | 0.06 s |
| 92 MB (Linux tree) | 2.4 s | 2.6 s | 10 s |
| 1.1 GB (whole machine) | 31 s | — | minutes |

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

`contrib/claude-code/csearch-project` implements the lazy-refresh scheme, and
`.claude/settings.json` in this repository wires it up:

- a `PostToolUse` hook on `Edit|Write|MultiEdit|NotebookEdit` records that the
  repository changed — a single `touch`, no indexing;
- a `PreToolUse` hook on `Bash` re-indexes the repository, but only when the
  command about to run is a `csearch`/`cgrep` invocation *and* something has
  changed since the last refresh.

Sessions that never search pay nothing; a batch of fifty edits followed by one
search pays for exactly one refresh.

To set this up in another repository:

    $ contrib/claude-code/csearch-project init /path/to/repo

That builds the per-repository index under `$XDG_CACHE_HOME/csearch` (default
`~/.cache/csearch`) and prints the `CSEARCHINDEX` snippet to add to that
repository's `.claude/settings.local.json`. Copy `contrib/claude-code` and the
`hooks` block from `.claude/settings.json` alongside it.

Other subcommands:

    csearch-project path      print the index file this repository uses
    csearch-project refresh   re-index now, unconditionally
    csearch-project prune     drop roots that no longer exist
    csearch-project shared    run a command against the machine-wide index

`prune` rebuilds the index over the surviving roots only; it asks first, and
requires `-y` when not run from a terminal.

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

Two caveats. Nothing refreshes the machine-wide index — a refresh there costs
seconds to minutes, which is not something a search should trigger — so its
answers are as of the last explicit `cindex` run, and your recent edits will be
missing. And because the escape hatch runs `csearch` as an argument rather than
as the command, the `PreToolUse` hook correctly ignores it; a shared search
never re-indexes anything.

### Other agents

Without hooks, the equivalent instruction is to refresh after a batch of edits
and before searching — not after each edit. The snippets below say so.

---

## Claude Code

Save as `CLAUDE.md` at the repo root (or in `~/.claude/CLAUDE.md` for a global rule).

```markdown
## Code Search Tools

This codebase is indexed with codesearch. Prefer these tools over grep/find for searching:

- **`csearch <pattern>`** — search the index (fast, regex-aware, whole-codebase); `-i` for case-insensitive, `-f <regexp>` to filter by filename, `-A`/`-B`/`-C` for context lines, `-html` for HTML output, `-json` for newline-delimited JSON (NDJSON) output
  - `-json` emits one JSON object per line with fields `file`, `line`, `text`, and optionally `before`/`after` for context lines
  - With `-l`, each object has only a `file` field; with `-c`, each object has `file` and `count` fields
  - NDJSON is well-suited for agent/tool consumption — parse line-by-line with `jq -c` or equivalent
- **`cgrep <pattern>`** — like grep but uses the index; `-i` for case-insensitive, `-A`/`-B`/`-C` for context lines
- **`cindex [path]`** — re-index files; `-zip` to index zip file contents, `-list` to show indexed paths, `-reset` to discard and rebuild
- **`csweb`** — web UI for browsing search results, served at `localhost:2473`

The index refreshes itself: a hook re-indexes this repository before any `csearch`/`cgrep` run that follows an edit. You do not need to run `cindex` by hand, and you should not run it after each edit — a refresh costs the same whether one file changed or a thousand.

Searches are scoped to this repository. To search every indexed repository on the machine, run `csearch-project shared csearch <pattern>` (or `... cgrep ...`); note that the machine-wide index is not auto-refreshed, so it will not reflect recent edits.
```

You may also want to pre-allow the commands in `.claude/settings.json` so the
agent doesn't prompt on every call:

```json
{
  "permissions": {
    "allow": ["Bash(csearch:*)", "Bash(cgrep:*)", "Bash(cindex:*)"]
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
- `cgrep <pattern> [file...]` — grep replacement; supports `-i`, `-A`/`-B`/`-C`,
  `-json`. Use when you already know the file(s).
- `cindex <repo-root>` — refresh the index. Run it after a batch of edits and
  before searching, not after each edit: a refresh costs the same whether one
  file changed or a thousand.

`-json` emits one JSON object per match with `file`, `line`, `text`, and
optional `before`/`after`. With `-l`: only `file`. With `-c`: `file` and `count`.
Parse with `jq -c`.

Fall back to `grep`/`find` only if the index may be stale for very recently
modified files.
```

---

## GitHub Copilot (Chat / Coding Agent)

Save as `.github/copilot-instructions.md` at the repo root. Copilot reads this
automatically for chat and the coding agent.

```markdown
# Repository instructions for Copilot

## Searching this codebase

This repo is indexed with codesearch. Use these instead of `grep`/`find`:

- `csearch <regexp>` for whole-repo regex search. Useful flags: `-i`
  (case-insensitive), `-f <re>` (filter filenames), `-A`/`-B`/`-C` (context
  lines), `-l` (files only), `-c` (counts), `-json` (NDJSON: one JSON object
  per line with `file`, `line`, `text`, optional `before`/`after`).
- `cgrep <regexp> [file...]` for grep-style search of specific files.
- `cindex <repo-root>` to refresh the index. Run it after a batch of edits and
  before searching, not after each edit — a refresh costs the same whether one
  file changed or a thousand.

Prefer `-json` when piping search output into other tools. Fall back to
`grep`/`find` only when the index may not yet contain very recent edits.
```

---

## Aider

Aider reads `CONVENTIONS.md` (or any file passed via `--read`). Add a section
like:

```markdown
## Searching the codebase

Use `csearch <regexp>` instead of `grep` for repo-wide search — it's index-backed
and much faster. Use `cgrep <regexp> [file...]` instead of `grep` for specific
files. Both support `-json` for newline-delimited JSON output (`file`, `line`,
`text`, plus `before`/`after` with context flags). Run `cindex <repo-root>` to
refresh the index after a batch of edits and before searching — not after each
edit, since a refresh costs the same whether one file changed or a thousand.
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
Prefer `csearch` over `grep` for whole-repo search and `cgrep` over `grep` for
specific files. Both support `-json` (NDJSON) output suitable for tool parsing:
each line is `{"file":...,"line":...,"text":...}` with optional `before`/`after`
arrays when `-A`/`-B`/`-C` are passed. With `-l` only `file`; with `-c` only
`file` and `count`. Run `cindex <repo-root>` to refresh the index after a batch
of edits and before searching — not after each edit, since a refresh costs the
same whether one file changed or a thousand.
```

---

## Quick verification

After installing the rule, ask the agent something like *"find every reference
to `RegexpQuery` in this repo"* and confirm it runs `csearch` (or `csearch
-json`) rather than `grep -r`. If it still reaches for `grep`, the rule file
isn't being loaded — double-check the path and filename.
