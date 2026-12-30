package brief

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jpg/goardex"
	"github.com/jpg/goaring"
)

// Each batch declares its own schema. Dynamic fields and changes to the
// analyzer of a field therefore require no changes to older segments.
// Short physical names also accommodate ES paths longer than 255 bytes.
var indexKey = goardex.Key("id")
var tombstone = goardex.Bool("deleted")

type segmentFile struct {
	Name       string
	Paths      []string
	Incomplete []string `json:",omitempty"`
}

type indexManifest struct {
	Seq   uint64
	Files []segmentFile
}

type segmentField struct {
	terms      goardex.KeywordField
	numbers    goardex.Float64Field
	words      goardex.Column[string]
	nums       goardex.Column[float64]
	vector, dv goardex.Column[[]byte]
}

type indexSegment struct {
	file    segmentFile
	ix      *goardex.Index
	keys    goardex.Column[string]
	deleted goardex.Column[bool]
	fields  map[string]*segmentField
}

type indexBatch struct {
	rows []indexRow
	seq  uint64
}

type shardIndex struct {
	dir  string
	seq  uint64
	view *indexView
}

// Views own their visibility masks. Segment bytes and columns are
// immutable and remain readable even after compaction removes the file.
type segmentView struct {
	*indexSegment
	base   int32
	hidden []bool
}

type fieldLengths struct{ docs, total int }

type indexView struct {
	parts []segmentView
	stats map[string]fieldLengths
	count int
}

func buildSegment(rows []indexRow) (segmentFile, []byte, error) {
	type columns struct{ numeric, vector, dv, incomplete bool }
	paths := map[string]columns{}
	for _, r := range rows {
		for p, x := range r.fields {
			c := paths[p]
			c.numeric = c.numeric || len(x.numbers) > 0
			c.vector = c.vector || len(x.vector) > 0
			c.dv = c.dv || len(x.dv) > 0
			c.incomplete = c.incomplete || x.incomplete
			paths[p] = c
		}
	}
	file := segmentFile{Name: randomHex(16) + ".gdx", Paths: slices.Sorted(maps.Keys(paths))}
	fields := []goardex.Field{indexKey, tombstone}
	names := make(map[string]string, len(paths))
	for i, p := range file.Paths {
		c := paths[p]
		if c.incomplete {
			file.Incomplete = append(file.Incomplete, p)
		}
		n := strconv.Itoa(i)
		names[p] = n
		fields = append(fields, goardex.Keyword("t"+n))
		if c.numeric {
			fields = append(fields, goardex.Float64("n"+n))
		}
		if c.vector {
			fields = append(fields, goardex.Stored("v"+n))
		}
		if c.dv {
			fields = append(fields, goardex.Stored("d"+n))
		}
	}
	b, err := goardex.NewBuilder(fields...)
	if err != nil {
		return file, nil, err
	}
	var values []goardex.Value
	for _, r := range rows {
		values = append(values[:0], indexKey.Value(r.id))
		if r.fields == nil {
			values = append(values, tombstone.Value(true))
		}
		for path, x := range r.fields {
			n := names[path]
			values = append(values, goardex.Keyword("t"+n).Value(x.terms...))
			if len(x.numbers) > 0 {
				values = append(values, goardex.Float64("n"+n).Value(x.numbers...))
			}
			if len(x.vector) > 0 {
				values = append(values, goardex.Stored("v"+n).Value(x.vector))
			}
			if len(x.dv) > 0 {
				values = append(values, goardex.Stored("d"+n).Value(x.dv))
			}
		}
		if err := b.Add(values...); err != nil {
			return file, nil, err
		}
	}
	var buf bytes.Buffer
	_, err = b.WriteTo(&buf)
	return file, buf.Bytes(), err
}

func readSegment(file segmentFile, data []byte) (*indexSegment, error) {
	ix, err := goardex.Open(data)
	if err != nil {
		return nil, err
	}
	s := &indexSegment{ix: ix, file: file, fields: map[string]*segmentField{}}
	if s.keys, err = indexKey.Column(ix); err != nil {
		return nil, err
	}
	if s.deleted, err = tombstone.Column(ix); err != nil {
		return nil, err
	}
	for i, p := range file.Paths {
		n := strconv.Itoa(i)
		f := &segmentField{terms: goardex.Keyword("t" + n), numbers: goardex.Float64("n" + n)}
		if f.words, err = f.terms.Column(ix); err != nil {
			return nil, err
		}
		// A missing optional column has the zero Column value, for
		// which At and All return no values.
		if ix.Has(f.numbers) {
			if f.nums, err = f.numbers.Column(ix); err != nil {
				return nil, err
			}
		}
		if col := goardex.Stored("v" + n); ix.Has(col) {
			if f.vector, err = col.Column(ix); err != nil {
				return nil, err
			}
		}
		if col := goardex.Stored("d" + n); ix.Has(col) {
			if f.dv, err = col.Column(ix); err != nil {
				return nil, err
			}
		}
		s.fields[p] = f
	}
	return s, nil
}

func (s *indexSegment) row(doc goardex.Doc, id string) indexRow {
	r := indexRow{id: id}
	if del, _ := s.deleted.At(doc); del {
		return r
	}
	r.fields = map[string]indexField{}
	for path, f := range s.fields {
		words := slices.Collect(f.words.All(doc))
		if len(words) == 0 {
			continue
		}
		vector, _ := f.vector.At(doc)
		dv, _ := f.dv.At(doc)
		r.fields[path] = indexField{
			terms: words, numbers: slices.Collect(f.nums.All(doc)), vector: vector, dv: dv,
			incomplete: slices.Contains(s.file.Incomplete, path) && slices.Contains(words, esLongValue),
		}
	}
	return r
}

func (v *indexView) adjust(s *indexSegment, doc goardex.Doc, sign int) {
	v.count += sign
	for path, f := range s.fields {
		length := 0
		if vec, ok := f.vector.At(doc); ok {
			header, _ := binary.Uvarint(vec)
			length = int(header >> 1)
		} else {
			for range f.words.All(doc) {
				length++
			}
		}
		if length > 0 {
			st := v.stats[path]
			st.docs += sign
			st.total += sign * length
			if st.docs == 0 {
				delete(v.stats, path)
			} else {
				v.stats[path] = st
			}
		}
	}
}

// appendSegment shadows earlier versions by key, copying only masks
// touched by the new segment. The receiver is private until publication.
func (v *indexView) appendSegment(s *indexSegment) error {
	var base int
	if n := len(v.parts); n > 0 {
		last := v.parts[n-1]
		base = int(last.base) + last.ix.Len()
	}
	if base+s.ix.Len() > math.MaxInt32 {
		return errors.New("brief: too many indexed documents")
	}
	part := segmentView{s, int32(base), make([]bool, s.ix.Len())}
	copied := make([]bool, len(v.parts))
	for i := range s.ix.Len() {
		d := goardex.Doc(i)
		id, _ := s.keys.At(d)
		for j := len(v.parts) - 1; j >= 0; j-- {
			old := &v.parts[j]
			prev, err := old.ix.Lookup(id)
			if err == goardex.ErrNoDocument {
				continue
			}
			if err != nil {
				return err
			}
			if !old.hidden[prev] {
				if !copied[j] {
					old.hidden = slices.Clone(old.hidden)
					copied[j] = true
				}
				old.hidden[prev] = true
				v.adjust(old.indexSegment, prev, -1)
			}
			break
		}
		if del, _ := s.deleted.At(d); del {
			part.hidden[d] = true
		} else {
			v.adjust(s, d, 1)
		}
	}
	v.parts = append(v.parts, part)
	return nil
}

func openShardIndex(dir string, lcp uint64) (*shardIndex, uint64, error) {
	idx := &shardIndex{dir: dir, view: &indexView{stats: map[string]fieldLengths{}}}
	if dir == "" {
		return idx, 0, nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, 0, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest"))
	if errors.Is(err, os.ErrNotExist) {
		return idx, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var m indexManifest
	if err = json.Unmarshal(data, &m); err != nil {
		return nil, 0, err
	}
	if m.Seq > lcp {
		return idx, 0, nil
	}
	for _, f := range m.Files {
		if filepath.Base(f.Name) != f.Name || !strings.HasSuffix(f.Name, ".gdx") {
			return nil, 0, errors.New("brief: invalid segment name")
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name))
		if err != nil {
			return nil, 0, err
		}
		s, err := readSegment(f, b)
		if err != nil {
			return nil, 0, err
		}
		if err = s.ix.Verify(); err != nil {
			return nil, 0, err
		}
		if err = idx.view.appendSegment(s); err != nil {
			return nil, 0, err
		}
	}
	idx.seq = m.Seq
	return idx, m.Seq, nil
}

// Merge a suffix when enough batches of comparable size accumulate.
// Replay Goardex columns, preserving the mapping at the original write.
// Tombstones are needed until the merge includes the oldest segment.
func (idx *shardIndex) compact(rows []indexRow) (int, []indexRow) {
	parts := idx.view.parts
	keep := len(parts)
	size := len(rows)
	for keep >= 7 {
		largest := 0
		for _, p := range parts[keep-7 : keep] {
			largest = max(largest, p.ix.Len())
		}
		if largest > size*2 {
			break
		}
		for _, p := range parts[keep-7 : keep] {
			size += p.ix.Len()
		}
		keep -= 7
	}
	if keep == len(parts) {
		return keep, rows
	}
	seen := make(map[string]bool, size)
	out := make([]indexRow, 0, size)
	for _, r := range rows {
		seen[r.id] = true
		if keep > 0 || r.fields != nil {
			out = append(out, r)
		}
	}
	for j := len(parts) - 1; j >= keep; j-- {
		s := parts[j]
		for i := range s.ix.Len() {
			d := goardex.Doc(i)
			id, _ := s.keys.At(d)
			if seen[id] {
				continue
			}
			seen[id] = true
			if keep == 0 && s.hidden[i] {
				continue
			}
			out = append(out, s.row(d, id))
		}
	}
	return keep, out
}

func (idx *shardIndex) Batch(b *indexBatch) error {
	keep, rows := idx.compact(b.rows)
	old := idx.view
	v := &indexView{parts: slices.Clone(old.parts[:keep]), stats: maps.Clone(old.stats), count: old.count}
	// A merged suffix keeps the newest row or tombstone for every key.
	// Earlier versions therefore stay hidden. Subtract only the live rows
	// being replaced, without rescanning the retained prefix.
	for _, p := range old.parts[keep:] {
		for i, hidden := range p.hidden {
			if !hidden {
				v.adjust(p.indexSegment, goardex.Doc(i), -1)
			}
		}
	}
	var data []byte
	var file segmentFile
	if len(rows) > 0 {
		var err error
		file, data, err = buildSegment(rows)
		if err != nil {
			return err
		}
		s, err := readSegment(file, data)
		if err != nil {
			return err
		}
		if err = v.appendSegment(s); err != nil {
			return err
		}
	}
	seq := b.seq
	if idx.dir != "" {
		m := indexManifest{Seq: seq}
		for _, p := range v.parts {
			m.Files = append(m.Files, p.file)
		}
		manifest, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if len(data) > 0 {
			if err = writeIndexFile(idx.dir, file.Name, data); err != nil {
				return err
			}
		}
		if err = writeIndexFile(idx.dir, "manifest", manifest); err != nil {
			return err
		}
		for _, p := range old.parts[keep:] {
			os.Remove(filepath.Join(idx.dir, p.file.Name))
		}
	}
	idx.view, idx.seq = v, seq
	return nil
}

// Install the checkpoint only after the segment and its directory entry
// are durable. A crash can leave an unreferenced file, never a half batch.
func writeIndexFile(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (v *indexView) locate(num int32) (*segmentView, goardex.Doc) {
	for j := len(v.parts) - 1; j >= 0; j-- {
		p := &v.parts[j]
		if num >= p.base {
			return p, goardex.Doc(num - p.base)
		}
	}
	panic(fmt.Sprintf("brief: invalid document number %d", num))
}

func (v *indexView) id(num int32) string {
	p, d := v.locate(num)
	id, _ := p.keys.At(d)
	return id
}

func (v *indexView) lookup(id string) (int32, bool) {
	for j := len(v.parts) - 1; j >= 0; j-- {
		p := v.parts[j]
		if d, err := p.ix.Lookup(id); err == nil {
			return p.base + int32(d), !p.hidden[d]
		}
	}
	return 0, false
}

// Goardex limits a single term to 65535 bytes. An ES keyword
// analyzer can exceed that limit. The evaluator handles those fields.
func (v *indexView) incomplete(path string) bool {
	for _, p := range v.parts {
		if slices.Contains(p.file.Incomplete, path) {
			return true
		}
	}
	return false
}

func (v *indexView) matches(path string, filter func(*segmentField) goardex.Filter) ([]int32, bool) {
	var out []int32
	var scratch goaring.Bitmap
	for _, p := range v.parts {
		f := p.fields[path]
		if f == nil {
			continue
		}
		set, err := p.ix.NewSearcher().Matches(context.Background(), &scratch, goardex.Query{}, filter(f))
		if err != nil {
			return nil, false
		}
		for d := range set.All() {
			if !p.hidden[d] {
				out = append(out, p.base+int32(d))
			}
		}
	}
	return out, true
}

func (v *indexView) postings(path, term string) ([]int32, bool) {
	return v.matches(path, func(f *segmentField) goardex.Filter { return f.terms.In(term) })
}

func (v *indexView) terms(path, prefix string) ([]string, bool) {
	seen := map[string]bool{}
	for _, p := range v.parts {
		f := p.fields[path]
		if f == nil {
			continue
		}
		counts, err := f.terms.Counts(p.ix)
		if err != nil {
			return nil, false
		}
		checkHidden := slices.Contains(p.hidden, true)
		for _, c := range counts {
			if c.Value == esLongValue && prefix != "" {
				return nil, false
			}
			if !strings.HasPrefix(c.Value, prefix) || seen[c.Value] {
				continue
			}
			if checkHidden {
				docs, ok := v.postings(path, c.Value)
				if !ok {
					return nil, false
				}
				if len(docs) == 0 {
					continue
				}
			}
			seen[c.Value] = true
		}
	}
	return slices.Sorted(maps.Keys(seen)), true
}
