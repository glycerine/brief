package brief

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// The Goardex document of an ES document (indexDocument) indexes each mapped
// field as the ES engine's own field index has it: a text field's
// tokens by the standard analyzer, any other field's distinct values
// (as the mapping converts them); Goardex's postings of each term are the
// engine's, and its field statistics (documents with the field, their
// total length) the engine's BM25 statistics.
func TestESGoardexDocMatchesEngineIndex(t *testing.T) {
	mappingsJSON := `{"properties":{
		"title":{"type":"text","fields":{"raw":{"type":"keyword","ignore_above":20}}},
		"tag":{"type":"keyword"},
		"lc":{"type":"keyword","normalizer":"lowercase"},
		"n":{"type":"long"},
		"when":{"type":"date"},
		"ok":{"type":"boolean"},
		"obj":{"properties":{"inner":{"type":"text"}}}
	}}`
	var mappings map[string]any
	if err := decodeJSONNumber([]byte(mappingsJSON), &mappings); err != nil {
		t.Fatal(err)
	}
	srcs := []string{
		`{"title":"The Quick brown fox, don't stop","tag":"a","lc":"MiXed","n":3,"when":"2024-01-02","ok":true,"obj":{"inner":"deep words here"}}`,
		`{"title":["fox one","fox two two"],"tag":["a","b","a"],"n":"7","ok":"false"}`,
		`{"title":"a title longer than twenty characters","tag":"` + strings.Repeat("z", 300) + `","when":1700000000000}`,
		`{"other":"unmapped","obj":{"inner":["x","y y"]}}`,
		// a text value analyzed in many chunks
		`{"title":"` + strings.Repeat("Don't stop, 1,000.5 Word\u4e2d\u6587 caf\u00e9's \\t\\nnext\u0301 ", 20000) + `"}`,
		`{}`,
	}
	fields := esFieldTable(mappings)
	env := &esEnv{fields: fields}
	idx, _, err := openShardIndex(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	b := new(indexBatch)
	var docs []*esDoc
	for i, s := range srcs {
		var src map[string]any
		if err := decodeJSONNumber([]byte(s), &src); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("d%d", i)
		docs = append(docs, &esDoc{rec: &DocRec{ID: id}, src: src})
		b.rows = append(b.rows, indexDocument(id, src, fields, false))
	}
	if err := idx.Batch(b); err != nil {
		t.Fatal(err)
	}
	r := idx.view
	paths := make([]string, 0, len(fields))
	for p := range fields {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		f := fields[p]
		if f.Type == "object" || f.Type == "nested" {
			continue
		}
		// the engine's index of the field (esCorpusView.shared's)
		want := map[string][]string{}
		docCount, total := 0, 0
		for _, d := range docs {
			seen := map[string]bool{}
			l := 0
			for _, v := range env.docValues(d, p) {
				var terms []string
				if isText(f) {
					terms = analyze(scalarString(v))
					l += len(terms)
				} else {
					s := scalarString(v)
					if seen[s] {
						continue
					}
					seen[s] = true
					l++
					if len(s) > esKeywordMax {
						s = esLongValue
					}
					terms = []string{s}
				}
				for _, t := range terms {
					if ds := want[t]; len(ds) == 0 || ds[len(ds)-1] != d.rec.ID {
						want[t] = append(ds, d.rec.ID)
					}
				}
			}
			if l > 0 {
				docCount++
				total += l
			}
		}
		got := map[string][]string{}
		ts, ok := r.terms(p, "")
		if !ok {
			t.Fatal("dictionary failed")
		}
		for _, term := range ts {
			nums, ok := r.postings(p, term)
			if !ok {
				t.Fatal("postings failed")
			}
			for _, num := range nums {
				got[term] = append(got[term], r.id(num))
			}
			sort.Strings(got[term])
		}
		wb, _ := json.Marshal(want)
		gb, _ := json.Marshal(got)
		if string(wb) != string(gb) {
			t.Errorf("%s: goardex postings %s, the engine's %s", p, gb, wb)
		}
		gd, gt := r.stats[p].docs, r.stats[p].total
		if int(gd) != docCount || int(gt) != total {
			t.Errorf("%s: goardex %d docs, total %d; the engine's %d, %d", p, gd, gt, docCount, total)
		}
	}

}
