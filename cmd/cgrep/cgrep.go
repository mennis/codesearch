// Copyright 2011 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"runtime/pprof"

	"github.com/google/codesearch/regexp"
)

var usageMessage = `usage: cgrep [-c] [-h] [-i] [-l] [-n] [-v] [-json] regexp [file...]

Cgrep behaves like grep, searching for regexp, an RE2 (nearly PCRE) regular expression.

The -c, -h, -i, -l, -n, and -v flags are as in grep, although note that as per Go's
flag parsing convention, they cannot be combined: the option pair -i -n
cannot be abbreviated to -in.

The -json flag emits output as newline-delimited JSON (NDJSON), one record per
line.  A match record always carries file, line and text, so an empty matched
line reads "text":"" rather than dropping the field; with -A, -B or -C it also
carries before and after, both always present and possibly empty.  With -l each
record has only file; with -c, file and count.  The file field is always
present, including under -h.

Note that regexp is an RE2 pattern matched with Go's regexp semantics, which
differ from grep in one visible way: in multi-line mode $ also matches at the
end of the text, so a pattern like ^$ reports one more line than grep does for
a file ending in a newline.
`

func usage() {
	fmt.Fprintf(os.Stderr, usageMessage)
	os.Exit(2)
}

var (
	iflag      = flag.Bool("i", false, "case-insensitive match")
	jsonFlag   = flag.Bool("json", false, "print results as newline-delimited JSON")
	cpuProfile = flag.String("cpuprofile", "", "write cpu profile to this file")
)

func main() {
	log.SetPrefix("cgrep: ")
	var g regexp.Grep
	g.AddFlags()
	g.AddVFlag()
	g.Stdout = os.Stdout
	g.Stderr = os.Stderr
	flag.Usage = usage
	flag.Parse()
	if *jsonFlag {
		g.JSON = true
	}
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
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
	if *iflag {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		log.Fatal(err)
	}
	g.Regexp = re
	if len(args) == 1 {
		g.Reader(os.Stdin, "<standard input>")
	} else {
		for _, arg := range args[1:] {
			g.File(arg)
		}
	}
	if !g.Match {
		os.Exit(1)
	}
}
