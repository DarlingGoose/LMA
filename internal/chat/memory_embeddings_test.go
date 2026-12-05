package chat

import (
	"math"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestCosineSimilarityAndSemanticRanking(t *testing.T) {
	if sim := CosineSimilarity([]float32{1, 0}, []float32{1, 0}); math.Abs(sim-1.0) > 1e-6 {
		t.Fatalf("expected 1.0, got %v", sim)
	}
	if sim := CosineSimilarity([]float32{1, 0}, []float32{0, 1}); math.Abs(sim) > 1e-6 {
		t.Fatalf("expected 0.0, got %v", sim)
	}

	mems := []datastore.MemoryRecord{
		{ID: "m1", Content: "Likes dark mode", Embedding: []float32{0, 1}},
		{ID: "m2", Content: "Backend stack is Go and MariaDB", Embedding: []float32{0.99, 0.1}},
	}
	ranked := RankMemoriesBySimilarity(mems, []float32{1, 0}, "database server", 1)
	if len(ranked) != 1 || ranked[0].ID != "m2" {
		t.Fatalf("expected m2 top semantic hit, got %+v", ranked)
	}
}
