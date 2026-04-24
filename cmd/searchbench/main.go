package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type toolSpec struct {
	name string
	path string
	args func(query string) []string
}

type runResult struct {
	query     string
	tool      string
	duration  time.Duration
	exitCode  int
	lines     int
	bytes     int
	tokens    int
	stderr    int
	outputSHA string
}

type toolSummary struct {
	name            string
	totalDuration   time.Duration
	durations       []time.Duration
	totalLines      int
	totalBytes      int
	totalTokens     int
	totalStderr     int
	queryMismatches int
}

type querySummary struct {
	query string
	tools map[string]runResult
}

type indexBuildInfo struct {
	binary   string
	duration time.Duration
	path     string
	size     int64
	sha256   string
}

func main() {
	var (
		repoDir     = flag.String("repo", "", "repository root to search")
		queryFile   = flag.String("queries", "", "path to query file (one regex per line, # comments allowed)")
		toolList    = flag.String("tools", "grep,rg,csearch", "comma-separated tools to run: grep,rg,csearch")
		baseline    = flag.String("baseline", "grep", "tool to compare other outputs and timings against")
		grepPath    = flag.String("grep", "grep", "path to grep binary")
		rgPath      = flag.String("rg", "rg", "path to rg binary")
		csearchPath = flag.String("csearch", "csearch", "path to csearch binary")
		indexPath   = flag.String("index", os.Getenv("CSEARCHINDEX"), "path to csearch index (or set CSEARCHINDEX)")
		cindexPath  = flag.String("cindex", "", "optional path to cindex binary used to build a temporary index if -index is not set")
		runs        = flag.Int("runs", 3, "number of timed runs per query per tool")
		warmup      = flag.Bool("warmup", true, "run each tool once on the first query before timing")
		timeout     = flag.Duration("timeout", 2*time.Minute, "per-command timeout")
	)
	flag.Parse()

	if *repoDir == "" || *queryFile == "" {
		fmt.Fprintln(os.Stderr, "searchbench: -repo and -queries are required")
		os.Exit(2)
	}
	repoAbs, err := filepath.Abs(*repoDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "searchbench: %v\n", err)
		os.Exit(1)
	}
	queries, err := loadQueries(*queryFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "searchbench: %v\n", err)
		os.Exit(1)
	}
	if len(queries) == 0 {
		fmt.Fprintln(os.Stderr, "searchbench: no queries loaded")
		os.Exit(1)
	}

	var buildInfo *indexBuildInfo
	var tempIndex string
	if strings.Contains(*toolList, "csearch") && *indexPath == "" {
		if *cindexPath == "" {
			fmt.Fprintln(os.Stderr, "searchbench: csearch requested but neither -index nor -cindex was provided")
			os.Exit(1)
		}
		buildInfo, tempIndex, err = buildIndex(*cindexPath, repoAbs, *timeout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "searchbench: %v\n", err)
			os.Exit(1)
		}
		*indexPath = tempIndex
		defer os.Remove(tempIndex)
	}

	tools, err := selectedTools(*toolList, *grepPath, *rgPath, *csearchPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "searchbench: %v\n", err)
		os.Exit(1)
	}
	if !hasTool(tools, *baseline) {
		fmt.Fprintf(os.Stderr, "searchbench: baseline %q is not in -tools\n", *baseline)
		os.Exit(1)
	}

	if *warmup {
		for _, tool := range tools {
			if _, err := runTool(tool, queries[0], repoAbs, *indexPath, *timeout); err != nil {
				fmt.Fprintf(os.Stderr, "searchbench: warmup %s failed: %v\n", tool.name, err)
				os.Exit(1)
			}
		}
	}

	perQuery := make(map[string]*querySummary, len(queries))
	summaries := make(map[string]*toolSummary, len(tools))
	for _, tool := range tools {
		summaries[tool.name] = &toolSummary{name: tool.name}
	}

	for _, query := range queries {
		qs := &querySummary{query: query, tools: make(map[string]runResult, len(tools))}
		perQuery[query] = qs
		for _, tool := range tools {
			res, err := benchmarkTool(tool, query, repoAbs, *indexPath, *timeout, *runs)
			if err != nil {
				fmt.Fprintf(os.Stderr, "searchbench: %s %q failed: %v\n", tool.name, query, err)
				os.Exit(1)
			}
			qs.tools[tool.name] = res
			accumulateSummary(summaries[tool.name], res)
		}
		baseHash := qs.tools[*baseline].outputSHA
		for name, res := range qs.tools {
			if name == *baseline {
				continue
			}
			if res.outputSHA != baseHash {
				summaries[name].queryMismatches++
			}
		}
	}

	printReport(os.Stdout, queries, tools, *baseline, perQuery, summaries, buildInfo)
}

func buildIndex(cindexPath, repo string, timeout time.Duration) (*indexBuildInfo, string, error) {
	file, err := os.CreateTemp("", "searchbench-*.idx")
	if err != nil {
		return nil, "", err
	}
	file.Close()
	os.Remove(file.Name())

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, cindexPath, "-reset", repo)
	cmd.Env = append(os.Environ(), "CSEARCHINDEX="+file.Name())
	cmd.Stdout = io.Discard
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now()
	err = cmd.Run()
	dur := time.Since(start)
	if err != nil {
		return nil, "", fmt.Errorf("cindex failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	data, err := os.ReadFile(file.Name())
	if err != nil {
		return nil, "", err
	}
	hash := sha256.Sum256(data)
	return &indexBuildInfo{
		binary:   cindexPath,
		duration: dur,
		path:     file.Name(),
		size:     int64(len(data)),
		sha256:   hex.EncodeToString(hash[:]),
	}, file.Name(), nil
}

func loadQueries(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var queries []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		queries = append(queries, line)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return queries, nil
}

func selectedTools(list, grepPath, rgPath, csearchPath string) ([]toolSpec, error) {
	var tools []toolSpec
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		switch name {
		case "":
			continue
		case "grep":
			tools = append(tools, toolSpec{
				name: name,
				path: grepPath,
				args: func(query string) []string {
					return []string{"-R", "-n", "-E", "--binary-files=without-match", "--exclude-dir=.*", query, "."}
				},
			})
		case "rg":
			tools = append(tools, toolSpec{
				name: name,
				path: rgPath,
				args: func(query string) []string {
					return []string{"--color=never", "--no-heading", "-n", "-e", query, "."}
				},
			})
		case "csearch":
			tools = append(tools, toolSpec{
				name: name,
				path: csearchPath,
				args: func(query string) []string {
					return []string{"-n", query}
				},
			})
		default:
			return nil, fmt.Errorf("unknown tool %q", name)
		}
	}
	if len(tools) == 0 {
		return nil, errors.New("no tools selected")
	}
	return tools, nil
}

func hasTool(tools []toolSpec, name string) bool {
	for _, tool := range tools {
		if tool.name == name {
			return true
		}
	}
	return false
}

func benchmarkTool(tool toolSpec, query, repo, index string, timeout time.Duration, runs int) (runResult, error) {
	var samples []runResult
	for i := 0; i < runs; i++ {
		res, err := runTool(tool, query, repo, index, timeout)
		if err != nil {
			return runResult{}, err
		}
		samples = append(samples, res)
	}
	out := samples[0]
	var total time.Duration
	for _, sample := range samples {
		total += sample.duration
	}
	out.duration = total / time.Duration(len(samples))
	return out, nil
}

func runTool(tool toolSpec, query, repo, index string, timeout time.Duration) (runResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, tool.path, tool.args(query)...)
	cmd.Dir = repo
	cmd.Env = os.Environ()
	if tool.name == "csearch" {
		cmd.Env = append(cmd.Env, "CSEARCHINDEX="+index)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	dur := time.Since(start)
	if ctx.Err() != nil {
		return runResult{}, fmt.Errorf("timeout after %s", timeout)
	}
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exit = exitErr.ExitCode()
		} else {
			return runResult{}, err
		}
	}
	if exit != 0 && exit != 1 {
		return runResult{}, fmt.Errorf("exit %d: %s", exit, strings.TrimSpace(stderr.String()))
	}
	normalized := normalizeOutput(stdout.Bytes(), repo)
	hash := semanticHash(normalized)
	return runResult{
		query:     query,
		tool:      tool.name,
		duration:  dur,
		exitCode:  exit,
		lines:     countLines(normalized),
		bytes:     len(normalized),
		tokens:    estimateTokens(normalized),
		stderr:    stderr.Len(),
		outputSHA: hash,
	}, nil
}

func normalizeOutput(out []byte, repo string) []byte {
	if len(out) == 0 {
		return nil
	}
	var buf bytes.Buffer
	s := bufio.NewScanner(bytes.NewReader(out))
	for s.Scan() {
		buf.WriteString(normalizeLine(s.Text(), repo))
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

func normalizeLine(line, repo string) string {
	first := strings.IndexByte(line, ':')
	if first < 0 {
		return line
	}
	secondRel := strings.IndexByte(line[first+1:], ':')
	if secondRel < 0 {
		return line
	}
	second := first + 1 + secondRel
	if _, err := strconv.Atoi(line[first+1 : second]); err != nil {
		return line
	}
	path := line[:first]
	if path != "" && !filepath.IsAbs(path) {
		path = filepath.Clean(filepath.Join(repo, path))
	}
	return path + line[first:]
}

func countLines(out []byte) int {
	if len(out) == 0 {
		return 0
	}
	n := bytes.Count(out, []byte{'\n'})
	if out[len(out)-1] != '\n' {
		n++
	}
	return n
}

func estimateTokens(out []byte) int {
	if len(out) == 0 {
		return 0
	}
	runes := utf8.RuneCount(out)
	return int(math.Ceil(float64(runes) / 4.0))
}

func semanticHash(out []byte) string {
	if len(out) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	sort.Strings(lines)
	hash := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(hash[:])
}

func accumulateSummary(sum *toolSummary, res runResult) {
	sum.totalDuration += res.duration
	sum.durations = append(sum.durations, res.duration)
	sum.totalLines += res.lines
	sum.totalBytes += res.bytes
	sum.totalTokens += res.tokens
	sum.totalStderr += res.stderr
}

func printReport(w io.Writer, queries []string, tools []toolSpec, baseline string, perQuery map[string]*querySummary, summaries map[string]*toolSummary, buildInfo *indexBuildInfo) {
	if buildInfo != nil {
		fmt.Fprintf(w, "Index build: %s\n", buildInfo.binary)
		fmt.Fprintf(w, "  time:   %s\n", buildInfo.duration.Round(time.Millisecond))
		fmt.Fprintf(w, "  index:  %s\n", buildInfo.path)
		fmt.Fprintf(w, "  size:   %d bytes\n", buildInfo.size)
		fmt.Fprintf(w, "  sha256: %s\n\n", buildInfo.sha256)
	}

	fmt.Fprintf(w, "Per-query results (baseline: %s)\n", baseline)
	for _, query := range queries {
		fmt.Fprintf(w, "\nQuery: %s\n", query)
		base := perQuery[query].tools[baseline]
		for _, tool := range tools {
			res := perQuery[query].tools[tool.name]
			speedup := 1.0
			if res.duration > 0 {
				speedup = float64(base.duration) / float64(res.duration)
			}
			match := "baseline"
			if tool.name != baseline {
				if res.outputSHA == base.outputSHA {
					match = "match"
				} else {
					match = "DIFF"
				}
			}
			fmt.Fprintf(w, "  %-8s %8s  lines=%-7d bytes=%-8d tokens~=%-7d speedup=%5.2fx %s\n",
				tool.name,
				res.duration.Round(time.Millisecond),
				res.lines,
				res.bytes,
				res.tokens,
				speedup,
				match,
			)
		}
	}

	fmt.Fprintln(w, "\nAggregate")
	baseSummary := summaries[baseline]
	for _, tool := range tools {
		res := summaries[tool.name]
		durs := append([]time.Duration(nil), res.durations...)
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		median := time.Duration(0)
		if len(durs) > 0 {
			median = durs[len(durs)/2]
		}
		speedup := 1.0
		if res.totalDuration > 0 {
			speedup = float64(baseSummary.totalDuration) / float64(res.totalDuration)
		}
		fmt.Fprintf(w, "  %-8s total=%8s avg/query=%8s median=%8s lines=%-9d tokens~=%-9d speedup=%5.2fx mismatches=%d stderr-bytes=%d\n",
			tool.name,
			res.totalDuration.Round(time.Millisecond),
			(res.totalDuration / time.Duration(len(queries))).Round(time.Millisecond),
			median.Round(time.Millisecond),
			res.totalLines,
			res.totalTokens,
			speedup,
			res.queryMismatches,
			res.totalStderr,
		)
	}
}
