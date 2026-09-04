# codesearch

A set of command-line programs for indexing and regex-searching large bodies of
source code. Go, no external module dependencies — keep it that way.

## Code search tools

This repository indexes itself. Prefer these over grep/find:

- **`csearch <pattern>`** — index-backed regex search of the whole repository;
  `-i` case-insensitive, `-f <regexp>` filter by filename, `-A`/`-B`/`-C`
  context lines, `-l` filenames only, `-c` counts, `-json` NDJSON output.
  - `-json` emits one record per line, always with `file`, `line` and `text`;
    with `-A`/`-B`/`-C` it also carries `before` and `after` arrays, both
    always present and possibly empty. With `-l`, only `file`; with `-c`,
    `file` and `count`. Parse with `jq -c`.
- **`cgrep <pattern> [file...]`** — grep replacement for files you name. Same
  patterns and flags as csearch. It reads the files directly and does *not*
  use the index, so it always sees the current contents.
- **`cindex [path]`** — re-index; `-list` shows indexed roots, `-reset`
  discards and rebuilds.
- **`csearch-project`** — keeps this repository's index fresh; see AI_AGENTS.md.

`csearch` answers only from the index, which omits paths beginning with `.`
(so `.github/` and dotfiles are invisible to it), files with lines longer than
2000 bytes, and non-text files. Use `grep`/`find` for those.

The index refreshes itself when `csearch-project` is installed and
`CSEARCHINDEX` is set for this repository (see AI_AGENTS.md): a hook re-indexes
before any `csearch`/`cgrep` run that follows an edit. Do not run `cindex` after
each edit — a refresh costs the same whether one file changed or a thousand. If
a search seems to miss a recent edit, check `~/.cache/csearch/log`.

Searches are scoped to this repository. To search every indexed repository on
the machine, run `csearch-project shared csearch <pattern>`; that index is not
auto-refreshed.

## Go symbol lookup

When you need the signature, doc comment, receiver type, or exported shape of a
Go function, type, or method, use `go doc` rather than chaining `sed`, `grep`,
or broad file reads:

	go doc ./index.IndexWriter.Flush
	go doc -src ./regexp.Grep.Reader
	go doc -all ./index

Use `csearch`/`cgrep` to find which package owns a symbol, then switch to
`go doc` for the declaration. Do not run repeated `sed`/`grep` commands just to
recover something `go doc` returns directly.

## Conventions

- `gofmt` everything; `go vet ./...` and `go test ./...` must pass.
- The module has no dependencies outside the standard library. Adding one is a
  decision to argue for, not a convenience.
- Comments explain why, not what.
