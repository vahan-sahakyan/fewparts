package sqlite

import (
	"cmp"
	"context"
	"encoding/binary"
	"math"
	"slices"

	"github.com/vahan-sahakyan/fewparts/core"
)

// A shared word is a hint that an item fits. It makes up for a meaning that is this much further away.
const wordHelps = 0.15

// near compares the question with every item. That sounds slow, but 1,000 items take about 10 milliseconds.
func (d *DB) near(ctx context.Context, question string, words []string, limit int, kinds []string) ([]core.Item, error) {
	if err := d.addVectors(ctx, kinds); err != nil {
		return nil, err
	}
	q, err := d.Meaning.Vectors(ctx, core.Question, question)
	if err != nil {
		return nil, err
	}
	shared, err := d.byWords(ctx, words, 100, kinds)
	if err != nil {
		return nil, err
	}

	type hit struct {
		id   int64
		near float64
	}
	var hits []hit
	in, args := oneOf(kinds)
	rows, err := d.db.QueryContext(ctx, "SELECT v.id, v.vector FROM vectors v JOIN items i ON i.id = v.id WHERE i.kind IN "+in, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h hit
		var raw []byte
		if err := rows.Scan(&h.id, &raw); err != nil {
			return nil, err
		}
		h.near = core.Near(q[0], decode(raw))
		if slices.ContainsFunc(shared, func(i core.Item) bool { return i.ID == h.id }) {
			h.near += wordHelps
		}
		if h.near >= d.Least {
			hits = append(hits, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(hits, func(a, b hit) int { return cmp.Or(cmp.Compare(b.near, a.near), cmp.Compare(a.id, b.id)) })

	var found []core.Item
	for _, h := range hits[:min(limit, len(hits))] {
		one, err := d.query(ctx, "SELECT "+columns+" FROM items i WHERE id = ?", h.id)
		if err != nil {
			return nil, err
		}
		for _, i := range one {
			i.Near = h.near
			found = append(found, i)
		}
	}
	return found, nil
}

// addVectors makes the vectors that are missing: for new items, and for all of them after a change of model.
func (d *DB) addVectors(ctx context.Context, kinds []string) error {
	in, args := oneOf(kinds)
	args = append(args, d.Meaning.ID())
	for {
		items, err := d.query(ctx, "SELECT "+columns+" FROM items i LEFT JOIN vectors v ON v.id = i.id WHERE i.kind IN "+in+
			" AND (v.id IS NULL OR v.made_by <> ?) LIMIT 8", args...)
		if err != nil || len(items) == 0 {
			return err
		}
		var texts []string
		for _, i := range items {
			texts = append(texts, i.Text)
		}
		vectors, err := d.Meaning.Vectors(ctx, core.Text, texts...)
		if err != nil {
			return err
		}
		for n, i := range items { // nothing, if the item was deleted meanwhile
			if _, err := d.db.ExecContext(ctx, "INSERT OR REPLACE INTO vectors SELECT id, ?, ? FROM items WHERE id = ?",
				d.Meaning.ID(), encode(vectors[n]), i.ID); err != nil {
				return err
			}
		}
	}
}

func encode(v []float32) []byte {
	raw := make([]byte, 0, 4*len(v))
	for _, x := range v {
		raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(x))
	}
	return raw
}

func decode(raw []byte) []float32 {
	v := make([]float32, len(raw)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return v
}
