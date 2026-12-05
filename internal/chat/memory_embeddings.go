package chat

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
)

// CosineSimilarity computes the cosine similarity in [-1, 1] between two equal-length vectors.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// RankMemoriesBySimilarity scores confirmed memories by cosine similarity (when query & memory
// embeddings are present) plus a lightweight keyword overlap boost, returning up to `limit`.
func RankMemoriesBySimilarity(mems []datastore.MemoryRecord, queryVec []float32, queryText string, limit int) []datastore.MemoryRecord {
	if len(mems) == 0 || limit <= 0 {
		return nil
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(queryText)))
	type scored struct {
		mem   datastore.MemoryRecord
		score float64
	}
	ranked := make([]scored, 0, len(mems))
	for _, m := range mems {
		s := 0.0
		if len(queryVec) > 0 && len(m.Embedding) == len(queryVec) {
			s += CosineSimilarity(queryVec, m.Embedding)
		}
		lower := strings.ToLower(m.Content + " " + m.Category)
		for _, t := range terms {
			if len(t) >= 3 && strings.Contains(lower, t) {
				s += 0.2
			}
		}
		ranked = append(ranked, scored{mem: m, score: s})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].mem.UpdatedAt.After(ranked[j].mem.UpdatedAt)
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]datastore.MemoryRecord, 0, len(ranked))
	for _, r := range ranked {
		out = append(out, r.mem)
	}
	return out
}

// computeOllamaEmbedding calls Ollama's /api/embed endpoint over the user's connector.
func (s *Service) computeOllamaEmbedding(ctx context.Context, actor authz.Principal, connID, embedModel, text string) []float32 {
	if s.Hub == nil || connID == "" || strings.TrimSpace(embedModel) == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	payload, _ := json.Marshal(map[string]any{
		"model": embedModel,
		"input": text,
	})
	var out strings.Builder
	err := s.Hub.RouteStream(ctx, tunnel.RouteRequest{
		ConnectorID: connID,
		StreamType:  tunnel.StreamModel,
		Actor:       actor,
		Action:      authz.ModelUse,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "ollama",
			TargetID:    "/api/embed",
			Method:      "POST",
			ContentType: "application/json",
		},
		Body: payload,
	}, nil, func(chunk []byte) error {
		out.Write(chunk)
		return nil
	})
	if err != nil {
		return nil
	}
	var resp struct {
		Embeddings [][]float32 `json:"embeddings"`
		Embedding  []float32   `json:"embedding"`
	}
	if json.Unmarshal([]byte(out.String()), &resp) != nil {
		return nil
	}
	if len(resp.Embeddings) > 0 && len(resp.Embeddings[0]) > 0 {
		return resp.Embeddings[0]
	}
	return resp.Embedding
}
