package brief

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strings"
)

// esKeywordMax: a non-text value longer than this many bytes is indexed
// as esLongValue, a term every such value shares: the documents with
// such a value stay among a term query's candidates, which the engine
// then checks exactly.
const esKeywordMax = 256

// esLongValue is the term of every long non-text value.
const esLongValue = "\x00long"

// Goardex indexes a text field's tokens, as Brief's analyzers gave them,
// with their frequencies and positions, and any other field's distinct
// values as keywords. Both give us a dictionary for regex and prefix
// expansion.
type indexField struct {
	terms      []string // the values of a field that is not text
	numbers    []float64
	tokens     string // a text, as tokenList reads it
	unplaced   bool   // the tokens' positions say nothing
	dv         []byte
	incomplete bool
}
type indexRow struct {
	id     string
	fields map[string]indexField // nil for a delete
}

func indexDocument(id string, src map[string]any, fields map[string]*esField, all bool) indexRow {
	row := indexRow{id, make(map[string]indexField)}
	env := &esEnv{fields: fields}
	d := &esDoc{rec: &DocRec{ID: id}, src: src}
	var combined []string
	for path, f := range fields {
		if f.Type == "object" || f.Type == "nested" {
			continue
		}
		vals := env.docValues(d, path)
		if len(vals) == 0 {
			continue
		}
		var x indexField
		var words []string
		if isText(f) {
			words = x.analyze(f.indexAnalyzer(), vals, all)
		} else {
			if esHasDocValues(f) {
				x.dv = esEncodeDV(vals)
			}
			seen := map[string]bool{}
			for _, v := range vals {
				term := scalarString(v)
				if len(term) > esKeywordMax {
					term = esLongValue
				}
				if seen[term] {
					continue
				}
				seen[term] = true
				x.terms = append(x.terms, term)
				if n, ok := v.(float64); ok && isNumeric(f) {
					x.numbers = append(x.numbers, n)
				}
			}
		}
		if len(x.terms) > 0 || x.tokens != "" {
			row.fields[path] = x
			if all {
				combined = append(append(combined, x.terms...), words...)
			}
		}
	}
	if len(combined) > 0 {
		row.fields["_all"] = indexField{terms: combined}
	}
	return row
}

// analyze lists the field's tokens, and on request returns the distinct
// ones. Arrays and large fields use the source for phrase verification.
func (x *indexField) analyze(a *esAnalyzer, vals []any, distinct bool) (words []string) {
	sc := esAnaScratchPool.Get().(*esAnaScratch)
	defer func() {
		if cap(sc.buf) <= 1<<20 && cap(sc.out) <= 1<<20 && cap(sc.bounds) <= 1<<20 {
			esAnaScratchPool.Put(sc)
		}
	}()
	var tokens []byte
	var seen map[string]bool
	if distinct {
		seen = map[string]bool{}
	}
	positions := len(vals) == 1
	last := 0
	for _, v := range vals {
		s := scalarString(v)
		positions = positions && len(s) <= 1<<20
		// Limit scratch space on large files. ASCII whitespace is a
		// token boundary for every analyzer except keyword. We only
		// chunk fields whose phrase verification already uses source.
		for len(s) > 0 {
			part := s
			if !positions && a.split != 'k' && len(s) > 1<<20 {
				if i := strings.IndexAny(s[1<<20:], " \t\n\r"); i >= 0 {
					part = s[:(1<<20)+i+1]
				}
			}
			s = s[len(part):]
			sc.buf, sc.bounds = analyzeInto(a, part, sc, sc.buf[:0], sc.bounds[:0])
			for i := 0; i < len(sc.bounds); i += 2 {
				word := sc.buf[sc.bounds[i]:sc.bounds[i+1]]
				if len(word) == 0 {
					continue
				}
				if len(word) > math.MaxUint16 {
					x.incomplete = true
					word = []byte(esLongValue)
				}
				if distinct && !seen[string(word)] {
					t := string(word)
					seen[t] = true
					words = append(words, t)
				}
				step := 1
				if positions {
					step = i/2 + 1 - last
					last = i/2 + 1
				}
				tokens = appendToken(tokens, step, word)
			}
		}
	}
	x.tokens, x.unplaced = string(tokens), !positions && len(tokens) > 0
	return words
}

// esShardMap is an ES index's mappings, as a shard indexes under them.
type esShardMap struct {
	mappings map[string]any
	fields   map[string]*esField
}

// SetESDef gives the shard its index's Elasticsearch definition
// (esIndexDef JSON; empty: no mappings, every field dynamic). Documents
// indexed after are indexed under its mappings.
//
// As in OpenSearch, a change applies to documents indexed after it:
// those already indexed are not re-indexed (_update_by_query does that).
func (s *Shard) SetESDef(es []byte) {
	var def esIndexDef
	if len(es) > 0 && decodeJSONNumber(es, &def) != nil {
		return
	}
	if def.Mappings == nil {
		def.Mappings = map[string]any{}
	}
	s.esMap.Store(&esShardMap{mappings: def.Mappings, fields: esFieldTable(def.Mappings)})
}

// fieldsFor is the field table a document is indexed under: the
// mappings', with what dynamic mapping adds for src (as its write did)
// when src has a path they lack.
func (m *esShardMap) fieldsFor(src map[string]any) map[string]*esField {
	if !esNeedsDynamic(src, m.fields, "") {
		return m.fields
	}
	nm, changed, err := applyDynamic(m.mappings, src)
	if err != nil || !changed {
		return m.fields
	}
	return esFieldTable(nm)
}

// esNeedsDynamic reports whether obj (at prefix) has a path fields
// lacks.
func esNeedsDynamic(obj map[string]any, fields map[string]*esField, prefix string) bool {
	for k, v := range obj {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if fields[p] == nil {
			return true
		}
		if esValueNeedsDynamic(v, fields, p) {
			return true
		}
	}
	return false
}

func esValueNeedsDynamic(v any, fields map[string]*esField, p string) bool {
	switch x := v.(type) {
	case map[string]any:
		return esNeedsDynamic(x, fields, p)
	case []any:
		for _, e := range x {
			if esValueNeedsDynamic(e, fields, p) {
				return true
			}
		}
	}
	return false
}

// sourceOpts decode as encoding/json does (v1 semantics), numbers in an
// interface value as json.Number of their text (as Decoder.UseNumber).
var sourceOpts = jsonv2.JoinOptions(json.DefaultOptionsV1(), jsonv2.WithUnmarshalers(
	jsonv2.UnmarshalFromFunc(func(dec *jsontext.Decoder, v *any) error {
		if dec.PeekKind() != '0' {
			return errors.ErrUnsupported
		}
		val, err := dec.ReadValue()
		if err != nil {
			return err
		}
		*v = json.Number(val)
		return nil
	})))

// decodeSource decodes a stored _source as decodeJSONNumber does, from
// the bytes as they are (json.Decoder reads them into a buffer of its
// own first).
func decodeSource(b []byte) (map[string]any, error) {
	var m map[string]any
	if err := jsonv2.Unmarshal(b, &m, sourceOpts); err != nil {
		// what v1 tolerates and v2 does not (data after the value)
		m = nil
		if err := decodeJSONNumber(b, &m); err != nil {
			return nil, err
		}
	}
	return m, nil
}
