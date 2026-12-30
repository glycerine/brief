package brief

// File naming: es_*.go files hold the REST core that the OpenSearch and
// Elasticsearch dialects share (named for the API both inherited, not
// for Elasticsearch alone); os_*.go files hold what only OpenSearch has.
// See the header of es_http.go.

import (
	"bytes"
	"strconv"
)

// Doc values: what aggregations read of a document, without its source.
//
// A shard indexes, for each keyword, number, date and boolean field of a
// document, the field's values as the engine converts them
// (esEnv.docValues: in order, duplicates kept, a keyword's whole) as one
// stored Goardex column per field.

// esDVSep separates the values of one doc value: a byte UTF-8 never
// holds.
const esDVSep = 0xfe

// esHasDocValues: a field whose values are kept as doc values.
func esHasDocValues(f *esField) bool {
	if f == nil || f.Raw["doc_values"] == false {
		return false
	}
	switch f.Type {
	case "keyword", "constant_keyword", "wildcard", "version", "ip", "boolean",
		"long", "integer", "short", "byte", "double", "float", "half_float", "scaled_float", "unsigned_long",
		"date", "date_nanos":
		return true
	}
	return false
}

// esEncodeDV encodes converted values: each a tag ('s' string, 'n'
// number, 't' true, 'f' false) and its text, esDVSep between them; "x"
// when one cannot be (the source then gives them).
func esEncodeDV(vals []any) []byte {
	var b []byte
	for i, v := range vals {
		if i > 0 {
			b = append(b, esDVSep)
		}
		switch x := v.(type) {
		case string:
			if bytes.IndexByte([]byte(x), esDVSep) >= 0 {
				return []byte{'x'}
			}
			b = append(append(b, 's'), x...)
		case float64:
			b = strconv.AppendFloat(append(b, 'n'), x, 'g', -1, 64)
		case bool:
			if x {
				b = append(b, 't')
			} else {
				b = append(b, 'f')
			}
		default:
			return []byte{'x'}
		}
	}
	return b
}

// esDecodeDV decodes esEncodeDV's values, appending them to out; false
// for "x".
func esDecodeDV(b []byte, out []any) ([]any, bool) {
	if len(b) == 1 && b[0] == 'x' {
		return out, false
	}
	for len(b) > 0 {
		v := b
		if i := bytes.IndexByte(b, esDVSep); i >= 0 {
			v, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		switch v[0] {
		case 's':
			out = append(out, string(v[1:]))
		case 'n':
			x, err := strconv.ParseFloat(string(v[1:]), 64)
			if err != nil {
				return out, false
			}
			out = append(out, x)
		case 't':
			out = append(out, true)
		case 'f':
			out = append(out, false)
		default:
			return out, false
		}
	}
	return out, true
}

type esDVReader struct {
	view  *indexView
	paths []string
	raw   [][]byte
}

func (v *esIxView) dvReader(paths []string) *esDVReader {
	return &esDVReader{view: v.r, paths: paths, raw: make([][]byte, len(paths))}
}

func (r *esDVReader) load(num int32) {
	seg, d := r.view.locate(num)
	clear(r.raw)
	for i, p := range r.paths {
		if f := seg.fields[p]; f != nil {
			r.raw[i], _ = f.dv.At(d)
		}
	}
}

// values appends the loaded document's values of field i to out (none:
// it lacks the field); false if they must come from the source.
func (r *esDVReader) values(i int, out []any) ([]any, bool) {
	if len(r.raw[i]) == 0 {
		return out, true
	}
	return esDecodeDV(r.raw[i], out)
}
