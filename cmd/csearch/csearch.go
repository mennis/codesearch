// Copyright 2011 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"archive/zip"
	"bytes"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"

	"github.com/google/codesearch/index"
	"github.com/google/codesearch/regexp"
)

var usageMessage = `usage: csearch [-c] [-f fileregexp] [-h] [-i] [-l] [-n] [-A n] [-B n] [-C n] [-json] regexp

Csearch behaves like grep over all indexed files, searching for regexp,
an RE2 (nearly PCRE) regular expression.

The -c, -h, -i, -l, and -n flags are as in grep, although note that as per Go's
flag parsing convention, they cannot be combined: the option pair -i -n
cannot be abbreviated to -in.

The -f flag restricts the search to files whose names match the RE2 regular
expression fileregexp.

The -A, -B, and -C flags control context lines printed around each match,
as in grep: -A prints n lines after, -B prints n lines before, and -C prints
n lines before and after.

The -json flag emits output as newline-delimited JSON (NDJSON), one record per
line.  A match record always carries file, line and text, so an empty matched
line reads "text":"" rather than dropping the field; with -A, -B or -C it also
carries before and after, both always present and possibly empty.  With -l each
record has only file; with -c, file and count.  The file field is always
present, including under -h.  This format is well-suited for consumption by AI
agents and other tooling.

Csearch reports only what the index contains.  Cindex skips paths whose name
begins with a dot, files containing NUL or invalid UTF-8, files with a line
longer than 2000 bytes, and files with more than 20000 distinct trigrams, so a
search will not find matches in .github, generated or minified sources, or
binary files.

Csearch relies on the existence of an up-to-date index created ahead of time.
To build or rebuild the index that csearch uses, run:

	cindex path...

where path... is a list of directories or individual files to be included in the index.
If no index exists, this command creates one.  If an index already exists, cindex
overwrites it.  Run cindex -help for more.

Csearch uses the index stored in $CSEARCHINDEX or, if that variable is unset or
empty, $HOME/.csearchindex.
`

func usage() {
	fmt.Fprintf(os.Stderr, usageMessage)
	os.Exit(2)
}

var (
	fFlag       = flag.String("f", "", "search only files with names matching this regexp")
	iFlag       = flag.Bool("i", false, "case-insensitive search")
	htmlFlag    = flag.Bool("html", false, "print HTML output")
	jsonFlag    = flag.Bool("json", false, "print results as newline-delimited JSON")
	verboseFlag = flag.Bool("verbose", false, "print extra information")
	bruteFlag   = flag.Bool("brute", false, "brute force - search all files in index")
	cpuProfile  = flag.String("cpuprofile", "", "write cpu profile to this file")

	matches bool
)

type searchJob struct {
	idx  int
	name string
}

type searchResult struct {
	idx     int
	stdout  []byte
	stderr  []byte
	match   bool
	matches int
}

type chainedReadCloser struct {
	io.ReadCloser
	extra io.Closer
}

func (c chainedReadCloser) Close() error {
	err := c.ReadCloser.Close()
	if c.extra != nil {
		if err2 := c.extra.Close(); err == nil {
			err = err2
		}
	}
	return err
}

func openSearchReader(name string) (io.ReadCloser, error) {
	if i := strings.Index(name, ".zip\x01"); i >= 0 {
		zfile, zname := name[:i+4], name[i+5:]
		zr, err := zip.OpenReader(zfile)
		if err != nil {
			return nil, err
		}
		for _, file := range zr.File {
			if file.Name != zname {
				continue
			}
			r, err := file.Open()
			if err != nil {
				zr.Close()
				return nil, err
			}
			return chainedReadCloser{ReadCloser: r, extra: zr}, nil
		}
		zr.Close()
		return nil, os.ErrNotExist
	}
	return os.Open(name)
}

func searchNamesSequential(g *regexp.Grep, pat string, names []string) {
	for _, name := range names {
		if g.L && (pat == "(?m)" || pat == "(?i)(?m)") {
			g.Reader(bytes.NewReader(nil), name)
			continue
		}
		r, err := openSearchReader(name)
		if err != nil {
			continue
		}
		g.Reader(r, name)
		r.Close()
	}
}

func searchNamesParallel(g *regexp.Grep, pat string, names []string) {
	workers := min(runtime.GOMAXPROCS(0), len(names))
	if workers < 2 || g.Limit > 0 {
		searchNamesSequential(g, pat, names)
		return
	}

	template := *g
	jobs := make(chan searchJob)
	results := make(chan searchResult, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			re, err := regexp.Compile(pat)
			if err != nil {
				panic(err)
			}
			for job := range jobs {
				var stdout bytes.Buffer
				var stderr bytes.Buffer
				local := template
				local.Regexp = re
				local.Stdout = &stdout
				local.Stderr = &stderr
				local.Match = false
				local.Matches = 0
				local.Limited = false
				if local.L && (pat == "(?m)" || pat == "(?i)(?m)") {
					local.Reader(bytes.NewReader(nil), job.name)
				} else if r, err := openSearchReader(job.name); err == nil {
					local.Reader(r, job.name)
					r.Close()
				}
				results <- searchResult{
					idx:     job.idx,
					stdout:  append([]byte(nil), stdout.Bytes()...),
					stderr:  append([]byte(nil), stderr.Bytes()...),
					match:   local.Match,
					matches: local.Matches,
				}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	go func() {
		for idx, name := range names {
			jobs <- searchJob{idx: idx, name: name}
		}
		close(jobs)
	}()

	pending := make(map[int]searchResult, workers)
	next := 0
	for result := range results {
		pending[result.idx] = result
		for {
			result, ok := pending[next]
			if !ok {
				break
			}
			if len(result.stdout) > 0 {
				g.Stdout.Write(result.stdout)
			}
			if len(result.stderr) > 0 {
				g.Stderr.Write(result.stderr)
			}
			g.Match = g.Match || result.match
			g.Matches += result.matches
			delete(pending, next)
			next++
		}
	}
}

func Main() {
	log.SetPrefix("csearch: ")
	g := regexp.Grep{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
	g.AddFlags()

	flag.Usage = usage
	flag.Parse()
	if *htmlFlag {
		g.HTML = true
	}
	if *jsonFlag {
		g.JSON = true
	}
	args := flag.Args()

	if len(args) != 1 {
		usage()
	}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		pprof.StartCPUProfile(f)
		defer pprof.StopCPUProfile()
	}

	pat := "(?m)" + args[0]
	if *iFlag {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		log.Fatal(err)
	}
	g.Regexp = re
	var fre *regexp.Regexp
	if *fFlag != "" {
		fre, err = regexp.Compile(*fFlag)
		if err != nil {
			log.Fatal(err)
		}
	}
	q := index.RegexpQuery(re.Syntax)
	if *verboseFlag {
		log.Printf("query: %s\n", q)
	}

	ix := index.Open(index.File())
	ix.Verbose = *verboseFlag
	var post []int
	if *bruteFlag {
		post = ix.PostingQuery(&index.Query{Op: index.QAll})
	} else {
		post = ix.PostingQuery(q)
	}
	if *verboseFlag {
		log.Printf("post query identified %d possible files\n", len(post))
	}

	names := make([]string, 0, len(post))
	if fre != nil {
		for _, fileid := range post {
			name := ix.Name(fileid).String()
			if fre.MatchString(name, true, true) < 0 {
				continue
			}
			names = append(names, name)
		}

		if *verboseFlag {
			log.Printf("filename regexp matched %d files\n", len(names))
		}
	} else {
		for _, fileid := range post {
			names = append(names, ix.Name(fileid).String())
		}
	}
	searchNamesParallel(&g, pat, names)

	matches = g.Match
}

func main() {
	Main()
	if !matches {
		os.Exit(1)
	}
	os.Exit(0)
}
