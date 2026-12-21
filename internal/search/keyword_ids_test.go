package search

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
)

type countingEmbedder struct{ calls atomic.Int32 }

func (e *countingEmbedder) Model() string { return "count" }
func (e *countingEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.calls.Add(1)
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

// KeywordIDs ranks by keyword only on the index as it is: no embedding
// call, no refresh, and only among the given ids (none means none).
func TestKeywordIDs_NoEmbeddingNoRefreshOnlyGivenIDs(t *testing.T) {
	projects := newProjects(t)
	db := filepath.Join(t.TempDir(), "search.db")
	emb := &countingEmbedder{}
	svc := &Service{DBPath: db, ProjectsDir: projects, Embedder: emb}

	// Nothing indexed yet: a query must not index the projects itself.
	if got, err := svc.KeywordIDs(context.Background(), "Ying deck", 5, []string{sidDeck}); err != nil || len(got) != 0 {
		t.Fatalf("before any refresh: %v %v, want nothing (no refresh)", got, err)
	}
	if err := (&Service{DBPath: db, ProjectsDir: projects}).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := svc.KeywordIDs(context.Background(), "Ying deck", 5, []string{sidDeck})
	if err != nil || len(got) != 1 || got[0] != sidDeck {
		t.Fatalf("ids = %v %v, want [%s]", got, err, sidDeck)
	}
	for _, ids := range [][]string{{}, nil} {
		if got, _ := svc.KeywordIDs(context.Background(), "Ying deck", 5, ids); len(got) != 0 {
			t.Fatalf("ids %v gave %v, want none", ids, got)
		}
	}
	if n := emb.calls.Load(); n != 0 {
		t.Fatalf("%d embedding calls", n)
	}
}
