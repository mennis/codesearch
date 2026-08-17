# Using codesearch with AI coding agents

`csearch` and `cgrep` are dramatically faster than `grep`/`ripgrep` on large
repos because they use a trigram index. Most coding agents will reach for
`grep` by default. To redirect them, drop the appropriate snippet below into
the file that agent reads on startup.

The `-json` flag (NDJSON output) on both tools is specifically intended for
agent consumption — one JSON object per line, easy to parse with `jq -c`.

Before adopting any of the snippets, run `cindex <repo-root>` once to build
the initial index. The agents will keep it fresh from there.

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

Only fall back to `grep` or `find` if the index might be stale for very recently modified files.

Keep the index fresh: run `cindex .` when starting work on a new area.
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
- `cindex .` — refresh the index when working in a new area.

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
- `cindex .` to refresh the index in a directory.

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
`text`, plus `before`/`after` with context flags). Run `cindex .` to refresh
the index.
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
`file` and `count`. Run `cindex .` to refresh the index for a new area.
```

---

## Quick verification

After installing the rule, ask the agent something like *"find every reference
to `RegexpQuery` in this repo"* and confirm it runs `csearch` (or `csearch
-json`) rather than `grep -r`. If it still reaches for `grep`, the rule file
isn't being loaded — double-check the path and filename.
