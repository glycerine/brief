package brief

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

// esReply is an ES search reply, read for tests.
type esReply struct {
	Status int
	Total  int      // hits.total.value
	IDs    []string // the hits' ids, in order
	Hits   []map[string]any
	Raw    map[string]any
	Body   string
}

// esSearchOn runs an ES _search on node n, in process (no network, so it
// runs in a synctest bubble too): body is the request body. A reply other
// than 200 is an error carrying it.
func esSearchOn(ctx context.Context, n *Node, index, body string) (*esReply, error) {
	req := httptest.NewRequest("POST", "/"+index+"/_search?track_total_hits=true", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	NewESHandler(n, ESConfig{}).ServeHTTP(w, req)
	r := &esReply{Status: w.Code, Body: w.Body.String()}
	if w.Code != http.StatusOK {
		return r, fmt.Errorf("search %s: %d %s", index, w.Code, r.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &r.Raw); err != nil {
		return r, err
	}
	hits, _ := r.Raw["hits"].(map[string]any)
	if t, ok := hits["total"].(map[string]any); ok {
		r.Total = num(t["value"])
	}
	for _, h := range asList(hits["hits"]) {
		m, _ := h.(map[string]any)
		r.Hits = append(r.Hits, m)
		id, _ := m["_id"].(string)
		r.IDs = append(r.IDs, id)
	}
	return r, nil
}

// search is an ES search of index through any node; a failure fails the
// test.
func (c *testCluster) search(index, body string) *esReply {
	c.t.Helper()
	ctx, cancel := ctx5()
	defer cancel()
	r, err := esSearchOn(ctx, c.any(), index, body)
	if err != nil {
		c.t.Fatal(err)
	}
	return r
}

// search lists, by id, the documents of shard s whose text holds any word
// of q, as the ES standard analyzer splits it: "field:word" looks in that
// field, a bare word in every field.
func search(t *testing.T, s *Shard, q string) []string {
	t.Helper()
	s.imu.Lock()
	view := s.idx.view
	s.imu.Unlock()
	var fields []string
	for f := range view.stats {
		if !strings.HasPrefix(f, "_") {
			fields = append(fields, f)
		}
	}
	seen := map[string]bool{}
	for _, w := range strings.Fields(q) {
		in := fields
		if i := strings.IndexByte(w, ':'); i > 0 {
			in, w = []string{w[:i]}, w[i+1:]
		}
		for _, f := range in {
			for _, term := range analyze(w) {
				nums, ok := view.postings(f, term)
				if !ok {
					t.Fatal("postings lookup failed")
				}
				for _, n := range nums {
					seen[view.id(n)] = true
				}
			}
		}
	}
	var ids []string
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
