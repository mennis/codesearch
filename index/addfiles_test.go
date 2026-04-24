package index

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAddFilesMatchesSequential(t *testing.T) {
	tmp := t.TempDir()
	files := map[string]string{
		"a.txt": "alpha\nbeta\n",
		"b.txt": "beta\ngamma\n",
		"c.txt": "gamma\ndelta\n",
	}
	var paths []string
	for name, data := range files {
		path := filepath.Join(tmp, name)
		if err := os.WriteFile(path, []byte(data), 0666); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)

	seqPath := filepath.Join(tmp, "seq.idx")
	seq := Create(seqPath)
	for _, path := range paths {
		if err := seq.AddFile(path); err != nil {
			t.Fatal(err)
		}
	}
	seq.Flush()

	parPath := filepath.Join(tmp, "par.idx")
	par := Create(parPath)
	par.AddFiles(paths)
	par.Flush()

	seqData, err := os.ReadFile(seqPath)
	if err != nil {
		t.Fatal(err)
	}
	parData, err := os.ReadFile(parPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(seqData, parData) {
		t.Fatal("parallel AddFiles output differs from sequential AddFile output")
	}
}
