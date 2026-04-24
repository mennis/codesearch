# searchbench

`searchbench` replays a query file through `grep`, `rg`, and/or `csearch` and reports:

- wall-clock time per query
- aggregate time per tool
- output size in lines and bytes
- approximate prompt-token volume
- whether result content matches the chosen baseline tool

It is meant for answering questions like:

- Is `csearch` faster than `grep` or `rg` for the kinds of searches an AI agent actually does?
- Does the speedup survive once indexing cost is included?
- Does `csearch` return the same result set as the baseline tool?

## Query Files

Pass queries with `-queries`. The file format is simple:

- one regex per line
- blank lines are ignored
- lines starting with `#` are comments

Example query file:

```text
# common agent-style searches
if err != nil
TODO|FIXME|BUG
copy_to_user|copy_from_user
```

A starter Linux-oriented query set lives in [../../bench/ai-search-linux.txt](file:///Users/mennis/src/go/src/codesearch/bench/ai-search-linux.txt).

## Quick Start

Run against an existing `csearch` index:

```bash
go run ./cmd/searchbench \
  -repo /Users/mennis/src/linux-7.0 \
  -queries bench/ai-search-linux.txt \
  -tools grep,rg,csearch \
  -baseline rg \
  -csearch /tmp/csearch-new \
  -index /path/to/linux.idx \
  -runs 2
```

Let `searchbench` build a temporary index first:

```bash
go run ./cmd/searchbench \
  -repo /Users/mennis/src/linux-7.0 \
  -queries bench/ai-search-linux.txt \
  -tools grep,rg,csearch \
  -baseline rg \
  -csearch /tmp/csearch-new \
  -cindex /tmp/cindex-new \
  -runs 2
```

Compare stock binaries against your current builds:

```bash
go run ./cmd/searchbench \
  -repo /Users/mennis/src/linux-7.0 \
  -queries bench/ai-search-linux.txt \
  -tools grep,rg,csearch \
  -baseline rg \
  -grep /usr/bin/grep \
  -rg rg \
  -csearch "$HOME/bin/csearch" \
  -index /path/to/linux.idx \
  -runs 3
```

## Important Flags

- `-repo`: repository root to search
- `-queries`: query file to replay
- `-tools`: comma-separated tool list; supported values are `grep`, `rg`, and `csearch`
- `-baseline`: tool whose output and timing other tools are compared against
- `-grep`, `-rg`, `-csearch`: tool binary paths
- `-index`: existing `csearch` index path; if omitted and `csearch` is selected, `-cindex` must be provided
- `-cindex`: optional `cindex` binary path used to build a temporary index
- `-runs`: number of timed runs per query/tool pair
- `-warmup`: whether to run an untimed warmup query first
- `-timeout`: per-command timeout

## How Output Comparison Works

The tool normalizes output before comparing tools:

- relative paths are converted to absolute paths rooted at `-repo`
- hashes are computed from sorted output lines

That means a result is treated as a match even if two tools print the same lines in different orders.

## Reading The Report

For each query, the report shows:

- `lines`, `bytes`, and `tokens~`: rough indication of how much output an AI backend would have to consume
- `speedup`: relative to the baseline tool for that query
- `match` or `DIFF`: whether the result content matched the baseline

The aggregate section shows:

- total and average query time per tool
- median query time
- total output volume
- content mismatches versus the baseline

## AI-Oriented Interpretation

This harness helps answer two different questions:

1. Which tool is faster for the queries an agent tends to run?
2. Which tool produces less output for the model to read?

Those are related but not identical. A tool can be faster while returning the same amount of output, which improves latency but not token cost.

## Notes

- `csearch` results are only as fresh as the index passed via `-index` or built via `-cindex`.
- Very broad queries can still favor `rg` or `grep`, especially when almost every matching line must be printed.
- More selective, repo-wide regex searches are where `csearch` tends to help most.
