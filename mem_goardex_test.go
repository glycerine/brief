package brief

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jpg/goardex"
	"github.com/jpg/goardex/analysis/standard"
	"github.com/jpg/goardex/live"
)

// TestMemCorpusGoardex measures Goardex alone, on one node, indexing the
// same 100 MB as TestMemCorpus (BRIEF_MEM_CORPUS) with the work tantivy's
// benchmark does: standard analysis, positions indexed, text
// stored; n indexed and stored; no _all; one index on
// disk. No HTTP, no JSON, no op log, no document store: what is left is
// the search engine's own cost, to set beside tantivy's.
//
//	BRIEF_MEM_CORPUS=/path/to/english.txt go test -run TestMemCorpusGoardex -v .
func TestMemCorpusGoardex(t *testing.T) {
	path := os.Getenv("BRIEF_MEM_CORPUS")
	if path == "" {
		t.Skip("BRIEF_MEM_CORPUS names no text file")
	}
	docs := memCorpusDocs(t, path)
	const corpus = 100 << 20
	strs := make([]string, len(docs))
	for i, d := range docs {
		strs[i] = string(d)
	}

	body := goardex.Text("body", standard.Analyzer).WithPositions()
	source := goardex.Stored("source")
	num := goardex.Int64("n")
	dir := filepath.Join(t.TempDir(), "idx")

	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/allocs:bytes"}}
	read := func() (heap, alloc uint64) {
		metrics.Read(samples)
		return samples[0].Value.Uint64(), samples[1].Value.Uint64()
	}
	runtime.GC()
	debug.FreeOSMemory()
	h0, a0 := read()
	rss0 := procStatusKB("VmRSS")
	resetPeakRSS()
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tk := time.NewTicker(2 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				if h, _ := read(); h > peak.Load() {
					peak.Store(h)
				}
			}
		}
	}()
	t0 := time.Now()
	w, err := live.Open(dir, indexKey, body, source, num)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i, s := range strs {
		if err = w.Set(indexKey.Value(strconv.Itoa(i)), body.Value(s), source.Value([]byte(s)), num.Value(int64(i))); err != nil {
			t.Fatal(err)
		}
		if (i+1)%1000 == 0 || i == len(strs)-1 {
			if err = w.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	took := time.Since(t0)
	close(stop)
	<-done
	_, a1 := read()
	rssPeak := procStatusKB("VmHWM")
	var disk int64
	filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			disk += fi.Size()
		}
		return nil
	})
	idx, err := w.Index()
	if err != nil {
		t.Fatal(err)
	}
	if idx.Len() != len(strs) {
		t.Fatalf("got %d docs, want %d", idx.Len(), len(strs))
	}
	x := func(b float64) float64 { return b / corpus }
	ph := float64(peak.Load()) - float64(h0)
	t.Logf("goardex alone: %d docs of 100 MB: indexed %v", len(strs), took.Round(100*time.Millisecond))
	t.Logf("peak heap growth %.0f MB (%.2fx); allocated %.0f MB (%.2fx); RSS start %d MB, peak %d MB, growth %d MB (%.2fx); on disk %.0f MB (%.2fx)",
		ph/(1<<20), x(ph), float64(a1-a0)/(1<<20), x(float64(a1-a0)), rss0>>10, rssPeak>>10, (rssPeak-rss0)>>10, x(float64((rssPeak-rss0)<<10)),
		float64(disk)/(1<<20), x(float64(disk)))
}
