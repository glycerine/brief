package brief

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Force both a partial merge (an older, larger segment remains) and a
// full merge. Retained views must stay usable after their files are gone.
func TestGoardexGenerations(t *testing.T) {
	dir := t.TempDir()
	idx, _, err := openShardIndex(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	path := strings.Repeat("path", 80)
	fields := map[string]*esField{path: {Type: "text"}}
	row := func(id, s string) indexRow { return indexDocument(id, map[string]any{path: s}, fields, false) }
	publish := func(seq uint64, rows ...indexRow) {
		t.Helper()
		if err := idx.Batch(&indexBatch{seq: seq, rows: rows}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(v *indexView, term string, want ...string) {
		t.Helper()
		nums, ok := v.postings(path, term)
		var ids []string
		for _, n := range nums {
			ids = append(ids, v.id(n))
		}
		slices.Sort(ids)
		if !ok || !slices.Equal(ids, want) {
			t.Fatalf("term %s: got %v, want %v", term, ids, want)
		}
	}
	publish(1, row("a", "first first"), row("b", "other"), row("c", "unchanged"))
	pinned := idx.view
	publish(2, indexRow{id: "b"})
	for i := 3; i <= 9; i++ {
		publish(uint64(i), row("a", fmt.Sprintf("second v%d", i)))
	}
	if len(idx.view.parts) != 2 {
		t.Fatalf("expected partial merge, got %d segments", len(idx.view.parts))
	}
	for i := 10; i <= 14; i++ {
		publish(uint64(i), row("a", fmt.Sprintf("second v%d", i)))
	}
	publish(15, row("a", "second v15"), indexRow{id: "b"})
	if len(idx.view.parts) != 1 {
		t.Fatalf("expected full merge, got %d segments", len(idx.view.parts))
	}
	reopened, seq, err := openShardIndex(dir, 15)
	if err != nil || seq != 15 {
		t.Fatalf("reopen at %d: %v", seq, err)
	}
	for _, v := range []*indexView{idx.view, reopened.view} {
		check(v, "first")
		check(v, "other")
		check(v, "second", "a")
		check(v, "v15", "a")
		check(v, "unchanged", "c")
		if v.count != 2 || v.stats[path] != (fieldLengths{2, 3}) {
			t.Fatalf("live docs %d, stats %v", v.count, v.stats)
		}
	}
	check(pinned, "first", "a")
	check(pinned, "other", "b")
	check(pinned, "second")
	if pinned.count != 3 || pinned.stats[path] != (fieldLengths{3, 4}) {
		t.Fatalf("pinned stats %v", pinned.stats)
	}
}

// A failed build must leave both the searchable snapshot and the
// on-disk checkpoint unchanged.
func TestGoardexBatchFailure(t *testing.T) {
	dir := t.TempDir()
	idx, _, err := openShardIndex(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	row := indexRow{"a", map[string]indexField{}}
	if err = idx.Batch(&indexBatch{[]indexRow{row}, 1}); err != nil {
		t.Fatal(err)
	}
	before := idx.view
	if err = idx.Batch(&indexBatch{[]indexRow{row, row}, 2}); err == nil {
		t.Fatal("duplicate keys accepted")
	}
	if idx.view != before || idx.seq != 1 {
		t.Fatal("failed batch published")
	}
	reopened, seq, err := openShardIndex(dir, 2)
	if err != nil || seq != 1 || reopened.view.count != 1 {
		t.Fatalf("reopen at %d: %v", seq, err)
	}
}
