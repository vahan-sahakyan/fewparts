package llm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestEmbedder(t *testing.T) {
	var asked []string
	reply := func(texts []string) any {
		var data []any
		for i, text := range slices.Backward(texts) { // the order is up to the server
			v := make([]float32, 26)
			for _, r := range strings.ToLower(text) {
				if r >= 'a' && r <= 'z' {
					v[r-'a'] += 3
				}
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		return map[string]any{"data": data}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Input []string }
		json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		asked = append(asked, in.Input...)
		json.NewEncoder(w).Encode(reply(in.Input))
	}))
	defer srv.Close()
	e := &Embedder{Client: Client{URL: srv.URL + "/v1", Timeout: time.Second}, Question: "query: ", Text: "text: "}
	coretest.Meaning(t, e)

	asked = nil
	for range 3 {
		e.Vectors(t.Context(), core.Question, "Where?")
	}
	e.Vectors(t.Context(), core.Text, "Here")
	if want := []string{"query: Where?", "text: Here"}; !slices.Equal(asked, want) {
		t.Errorf("asked for %q, want %q", asked, want)
	}

	for _, bad := range []any{map[string]any{"data": []any{}}, map[string]any{"data": []any{map[string]any{"index": 4, "embedding": []float32{1}}}},
		map[string]any{"data": []any{map[string]any{"index": 0, "embedding": []float32{0, 0}}}}} {
		reply = func([]string) any { return bad }
		if _, err := e.Vectors(t.Context(), core.Text, "a"); err == nil {
			t.Errorf("took %v", bad)
		}
	}
}

// Runs against a real server: EMBED_URL=http://127.0.0.1:8082/v1 go test ./llm
func TestRealEmbedder(t *testing.T) {
	url := os.Getenv("EMBED_URL")
	if url == "" {
		t.Skip("EMBED_URL is not set")
	}
	coretest.Meaning(t, &Embedder{Client: Client{URL: url, Timeout: time.Minute}, Question: os.Getenv("EMBED_QUESTION"), Text: os.Getenv("EMBED_TEXT")})
}
