package brief

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// BRIEF_SEARCH_WINDOW=3s go test . -run '^TestSearchThroughput$' -count=1 -v
// Use a fixed time window so even slow runs keep all clients busy.
// Each client sends its next request as soon as it consumes the last reply.
func TestSearchThroughput(t *testing.T) {
	setting := os.Getenv("BRIEF_SEARCH_WINDOW")
	if setting == "" {
		t.Skip("set BRIEF_SEARCH_WINDOW to the duration per concurrency level")
	}
	window, err := time.ParseDuration(setting)
	if err != nil || window <= 0 {
		t.Fatal("expected a positive BRIEF_SEARCH_WINDOW duration")
	}
	t.Run("filtered", func(t *testing.T) {
		r := rand.New(rand.NewSource(1))
		docs := make([]WriteReq, 5000)
		for i := range docs {
			docs[i] = corpusDoc(r, i)
			docs[i].ID = fmt.Sprintf("d%05d", i)
		}
		measureSearch(t, window, 1, corpusMapping, docs, []string{`{"bool":{"must":[{"match":{"body":"fox river"}}],"filter":[{"term":{"tag":"b"}}]}}`})
	})
	t.Run("files", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "files")
		if err := untarGz("test_vectors/corpus.tar.gz", dir); err != nil {
			t.Fatal(err)
		}
		docs, err := DocsFromDir(filepath.Join(dir, "corpus"), nil)
		if err != nil || len(docs) != 20869 {
			t.Fatalf("got %d files: %v", len(docs), err)
		}
		// Paths in temporary directories change between runs. Fix the IDs so
		// shard placement and score tie breaking stay the same.
		for i := range docs {
			docs[i].ID = fmt.Sprintf("f%05d", i)
		}
		var queries []string
		for _, q := range []string{"shard index", "search query", "cluster node", "request error", "context time", "file data", "eap", "bgf"} {
			queries = append(queries, fmt.Sprintf(`{"match":{"body":%q}}`, q))
		}
		measureSearch(t, window, 4, FilesMappings, docs, queries)
	})
}

func measureSearch(t *testing.T, window time.Duration, shards int, mapping string, docs []WriteReq, queries []string) {
	ctx := context.Background()
	lc, err := StartLocalCluster(ctx, LocalClusterConfig{Nodes: 1, HTTPHost: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	defer lc.Close()
	const name = "bench"
	spec := IndexSpec{Name: name, Shards: shards, ES: []byte(`{"mappings":` + mapping + `}`)}
	node := lc.Nodes[0]
	if err = node.CreateIndex(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err = lc.LoadDocs(ctx, name, shards, docs); err != nil {
		t.Fatal(err)
	}
	for i := range shards {
		s := node.local(ShardKey{name, i}).sh
		if err = s.WaitIndexed(ctx, s.Meta().LCP); err != nil {
			t.Fatal(err)
		}
	}
	tr := &http.Transport{MaxIdleConnsPerHost: 64, DisableCompression: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 30 * time.Second}
	url := lc.URLs[0] + "/" + name + "/_search"
	bodies := make([]string, len(queries))
	totals := make([]int, len(queries))
	search := func(i int) error {
		resp, err := client.Post(url, "application/json", strings.NewReader(bodies[i]))
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		var result struct {
			Shards struct{ Successful int } `json:"_shards"`
			Hits   struct {
				Total struct{ Value int }
				Hits  []json.RawMessage
			}
		}
		if resp.StatusCode != 200 || json.Unmarshal(data, &result) != nil || result.Shards.Successful != shards || len(result.Hits.Hits) != 10 {
			return fmt.Errorf("bad reply for %s: %.500s", queries[i], data)
		}
		n := result.Hits.Total.Value
		if totals[i] == 0 {
			totals[i] = n
		}
		if n < 10 || n != totals[i] {
			return fmt.Errorf("query %d: got %d hits, expected %d", i, n, totals[i])
		}
		return nil
	}
	for i, q := range queries {
		bodies[i] = `{"size":10,"track_total_hits":true,"query":` + q + `}`
		if err = search(i); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("docs=%d shards=%d totals=%v", len(docs), shards, totals)
	for _, clients := range []int{1, 4, 16, 32, 64} {
		t.Run(fmt.Sprintf("clients_%d", clients), func(t *testing.T) {
			searchWindow(t, window, clients, len(queries), search)
		})
	}
}

func searchWindow(t *testing.T, window time.Duration, clients, nq int, search func(int) error) {
	var ready, done sync.WaitGroup
	ready.Add(clients)
	done.Add(clients)
	start := make(chan struct{})
	var deadline time.Time
	var next atomic.Uint64
	times := make([][]time.Duration, clients)
	for i := range clients {
		go func() {
			defer done.Done()
			err := search(i % nq)
			ready.Done()
			<-start
			var samples []time.Duration
			for err == nil {
				now := time.Now()
				if !now.Before(deadline) {
					break
				}
				err = search(int(next.Add(1)-1) % nq)
				samples = append(samples, time.Since(now))
			}
			if err != nil {
				t.Error(err)
				return
			}
			times[i] = samples
		}()
	}
	ready.Wait()
	begin := time.Now()
	deadline = begin.Add(window)
	close(start)
	done.Wait()
	elapsed := time.Since(begin)
	if t.Failed() {
		t.FailNow()
	}
	var samples []time.Duration
	var total time.Duration
	for _, ts := range times {
		if len(ts) == 0 {
			t.Fatal("client completed no requests, increase BRIEF_SEARCH_WINDOW")
		}
		samples = append(samples, ts...)
		for _, d := range ts {
			total += d
		}
	}
	slices.Sort(samples)
	n := len(samples)
	t.Logf("clients=%d searches=%d elapsed=%.4fs qps=%.2f mean_ms=%.3f p50_ms=%.3f p95_ms=%.3f", clients, n, elapsed.Seconds(), float64(n)/elapsed.Seconds(), float64(total)/float64(n)/1e6, float64(samples[(n-1)/2])/1e6, float64(samples[(95*n-1)/100])/1e6)
}
