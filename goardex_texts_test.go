package brief

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jpg/goardex"
)

// A merge has only the index to read a text back from. Every token must
// come back in its place, also after a change of mapping made one path
// text in some documents and a keyword in others.
func TestGoardexRowsComeBack(t *testing.T) {
	text := map[string]*esField{"p": {Type: "text", Analyzer: esAnalyzers["english"]}, "q": {Type: "text"}}
	keyword := map[string]*esField{"p": {Type: "keyword"}, "q": {Type: "text"}}
	long := strings.Repeat("x", 70_000)
	rows := []indexRow{
		indexDocument("a", map[string]any{"p": "the fox and the other fox", "q": "one two one"}, text, false),
		indexDocument("b", map[string]any{"p": "the fox and the other fox", "q": []any{"one", "two one"}}, keyword, false),
		indexDocument("c", map[string]any{"p": strings.Repeat("the fox ran ", 100_000)}, text, false),
		indexDocument("d", map[string]any{"p": "foxes " + long + " fox"}, text, false),
		{id: "e"},
		indexDocument("f", map[string]any{"q": "two"}, text, true),
	}
	file, data, err := buildSegment(rows)
	if err != nil {
		t.Fatal(err)
	}
	s, err := readSegment(file, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		d, err := s.ix.Lookup(r.id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.rows([]goardex.Doc{d})
		if err != nil {
			t.Fatal(err)
		}
		if a, b := fmt.Sprintf("%.300q", fmt.Sprint(got[0])), fmt.Sprintf("%.300q", fmt.Sprint(r)); a != b {
			t.Errorf("%s: got %s, want %s", r.id, a, b)
		}
		for p, x := range r.fields {
			g := got[0].fields[p]
			if g.tokens != x.tokens || g.unplaced != x.unplaced || g.incomplete != x.incomplete || !slices.Equal(g.terms, x.terms) {
				t.Errorf("%s: field %s differs", r.id, p)
			}
		}
	}
}

// An index of an older layout is not read. Its documents are indexed again.
func TestGoardexOldLayout(t *testing.T) {
	dir := t.TempDir()
	idx, _, err := openShardIndex(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = idx.Batch(&indexBatch{seq: 3, rows: []indexRow{{"a", map[string]indexField{"p": {terms: []string{"x"}}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, seq, err := openShardIndex(dir, 3); err != nil || seq != 3 {
		t.Fatalf("reopen at %d: %v", seq, err)
	}
	old := fmt.Sprintf(`{"Seq":3,"Files":[{"Name":%q}]}`, idx.view.parts[0].file.Name)
	if err = writeIndexFile(dir, "manifest", []byte(old)); err != nil {
		t.Fatal(err)
	}
	if idx, seq, err := openShardIndex(dir, 3); err != nil || seq != 0 || idx.view.count != 0 {
		t.Fatalf("old layout read at %d: %v", seq, err)
	}
}
