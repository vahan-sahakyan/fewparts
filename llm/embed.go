package llm

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Embedder turns texts into vectors with an OpenAI-style embeddings API. It implements core.Meaning.
type Embedder struct {
	Client
	// Many models want to be told whether a text is a question or something to find.
	// The model's page says how. Both may stay empty.
	Question, Text string

	mu   sync.Mutex
	last map[string][]float32 // of the last question, because one message is looked up more than once
}

func (e *Embedder) ID(kind core.TextKind) string {
	if kind == core.Question {
		return e.Name + "|" + e.Question
	}
	return e.Name + "|" + e.Text
}

func (e *Embedder) Vectors(ctx context.Context, kind core.TextKind, texts ...string) ([][]float32, error) {
	prefix := e.Text
	if kind == core.Question {
		prefix = e.Question
		e.mu.Lock()
		defer e.mu.Unlock()
		if v, ok := e.last[texts[0]]; ok && len(texts) == 1 {
			return [][]float32{v}, nil
		}
	}
	var in []string
	for _, t := range texts {
		in = append(in, prefix+strings.ToValidUTF8(t, ""))
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := e.post(ctx, "/embeddings", map[string]any{"model": e.Name, "input": in}, &out); err != nil {
		return nil, err
	}
	all := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(all) || !unit(d.Embedding) {
			return nil, fmt.Errorf("model server: a vector that can't be used")
		}
		all[d.Index] = d.Embedding
	}
	for i, v := range all {
		if v == nil {
			return nil, fmt.Errorf("model server: no vector for text %d of %d", i+1, len(all))
		}
	}
	if kind == core.Question && len(texts) == 1 {
		e.last = map[string][]float32{texts[0]: all[0]}
	}
	return all, nil
}

// unit makes a vector one long, so that comparing two is one multiplication.
func unit(v []float32) bool {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return false
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(sum))
	}
	return true
}
