package compaction

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// SlidingWindowStrategy is the deterministic emergency baseline. It removes
// complete oldest groups and leaves all remaining messages unchanged.
type SlidingWindowStrategy struct{}

func (SlidingWindowStrategy) Name() string { return "sliding_window" }

func (SlidingWindowStrategy) Compact(ctx context.Context, in Input) (Result, error) {
	if in.Counter == nil {
		in.Counter = ConservativeCounter{}
	}
	if in.TargetTokens <= 0 {
		return Result{}, ErrImpossibleBudget
	}
	cut := historicalPrefix(in.Items)
	if cut == 0 {
		return Result{}, ErrImpossibleBudget
	}
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		summary := fmt.Sprintf("Earlier conversation omitted (%d messages); recover source IDs from this checkpoint.", cut)
		if strings.TrimSpace(in.PriorSummary) != "" {
			candidate := "Prior checkpoint summary:\n" + in.PriorSummary + "\n" + summary
			if in.Counter.Count(candidate)+4+itemsTokens(in.Counter, in.Items[cut:]) <= in.TargetTokens {
				summary = candidate
			}
		}
		if in.Counter.Count(summary)+4+itemsTokens(in.Counter, in.Items[cut:]) <= in.TargetTokens {
			return Result{Summary: summary, CoveredIDs: itemIDs(in.Items[:cut]), Retained: append([]Item(nil), in.Items[cut:]...)}, nil
		}
		if cut == len(in.Items) || in.Items[cut].Class != Historical {
			return Result{}, ErrImpossibleBudget
		}
		cut = advanceGroup(in.Items, cut)
	}
}

func historicalPrefix(items []Item) int {
	i := 0
	for i < len(items) && items[i].Class == Historical {
		i++
	}
	for i > 0 && i < len(items) && items[i-1].GroupID != "" && items[i-1].GroupID == items[i].GroupID {
		i--
	}
	return i
}

func advanceGroup(items []Item, start int) int {
	i := start + 1
	for i < len(items) && items[i-1].GroupID != "" && items[i].GroupID == items[i-1].GroupID {
		i++
	}
	return i
}

func itemIDs(items []Item) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return ids
}

func itemsTokens(counter TokenCounter, items []Item) int {
	n := 0
	for _, item := range items {
		n += counter.Count(item.Content) + 4
	}
	return n
}

// ExtractiveOptions controls the scoring and diversity of verbatim passages.
// Zero-valued weights use defaults. Negative weights are rejected.
type ExtractiveOptions struct {
	BM25Weight       float64 `json:"bm25_weight,omitempty"`
	TFIDFWeight      float64 `json:"tfidf_weight,omitempty"`
	TextRankWeight   float64 `json:"textrank_weight,omitempty"`
	RecencyWeight    float64 `json:"recency_weight,omitempty"`
	ImportanceWeight float64 `json:"importance_weight,omitempty"`
	MMRLambda        float64 `json:"mmr_lambda,omitempty"`
}

func (o ExtractiveOptions) defaults() (ExtractiveOptions, error) {
	if o.BM25Weight < 0 || o.TFIDFWeight < 0 || o.TextRankWeight < 0 || o.RecencyWeight < 0 || o.ImportanceWeight < 0 || o.MMRLambda < 0 || o.MMRLambda > 1 {
		return o, fmt.Errorf("invalid extractive scoring weights")
	}
	if o.BM25Weight == 0 && o.TFIDFWeight == 0 && o.TextRankWeight == 0 && o.RecencyWeight == 0 && o.ImportanceWeight == 0 {
		o.BM25Weight, o.TFIDFWeight, o.TextRankWeight, o.RecencyWeight, o.ImportanceWeight = 1, .7, .5, .3, .5
	}
	if o.MMRLambda == 0 {
		o.MMRLambda = .7
	}
	return o, nil
}

// RankedExtractiveStrategy selects original passages using BM25, TF-IDF,
// TextRank, recency, importance and MMR. It never generates a paraphrase.
type RankedExtractiveStrategy struct{}

func (RankedExtractiveStrategy) Name() string { return "extractive" }

func (RankedExtractiveStrategy) Compact(ctx context.Context, in Input) (Result, error) {
	if in.Counter == nil {
		in.Counter = ConservativeCounter{}
	}
	opts, err := in.Extractive.defaults()
	if err != nil {
		return Result{}, err
	}
	cut := historicalPrefix(in.Items)
	if cut == 0 {
		return Result{}, ErrImpossibleBudget
	}
	for cut < len(in.Items) && in.Items[cut].Class == Historical && itemsTokens(in.Counter, in.Items[cut:])+24 > in.TargetTokens {
		cut = advanceGroup(in.Items, cut)
	}
	available := in.TargetTokens - itemsTokens(in.Counter, in.Items[cut:])
	if available < 24 {
		return Result{}, ErrImpossibleBudget
	}
	old := in.Items[:cut]
	docs := make([]map[string]float64, len(old))
	df := make(map[string]int)
	lens := make([]float64, len(old))
	for i, item := range old {
		docs[i] = termFreq(item.Content)
		for term, tf := range docs[i] {
			lens[i] += tf
			df[term]++
		}
	}
	q := termFreq(in.Query)
	if len(q) == 0 && len(in.Items) > cut {
		q = termFreq(in.Items[len(in.Items)-1].Content)
	}
	avgLen := 1.0
	if len(old) > 0 {
		avgLen = 0
		for _, n := range lens {
			avgLen += n
		}
		avgLen /= float64(len(old))
		if avgLen == 0 {
			avgLen = 1
		}
	}
	graph := textRank(docs)
	scores := make([]float64, len(old))
	for i, item := range old {
		bm, tfidf := 0.0, 0.0
		for term, qtf := range q {
			tf := docs[i][term]
			if tf == 0 {
				continue
			}
			idf := math.Log(1 + (float64(len(old))-float64(df[term])+.5)/(float64(df[term])+.5))
			bm += qtf * idf * tf * 2.2 / (tf + 1.2*(.25+.75*lens[i]/avgLen))
			tfidf += qtf * tf * math.Log(1+float64(len(old))/float64(df[term]))
		}
		recency := float64(i+1) / float64(len(old))
		scores[i] = opts.BM25Weight*bm + opts.TFIDFWeight*tfidf + opts.TextRankWeight*graph[i] + opts.RecencyWeight*recency + opts.ImportanceWeight*item.Importance
	}
	selected := make(map[int]bool)
	used := in.Counter.Count("Earlier conversation excerpts (verbatim):\n") + 4
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		best, bestScore := -1, math.Inf(-1)
		for i, item := range old {
			if selected[i] {
				continue
			}
			cost := in.Counter.Count(passage(item)) + 4
			if used+cost > available {
				continue
			}
			redundancy := 0.0
			for j := range selected {
				if sim := cosine(docs[i], docs[j]); sim > redundancy {
					redundancy = sim
				}
			}
			mmr := opts.MMRLambda*scores[i] - (1-opts.MMRLambda)*redundancy
			if mmr > bestScore || (mmr == bestScore && i > best) {
				best, bestScore = i, mmr
			}
		}
		if best < 0 {
			break
		}
		selected[best] = true
		used += in.Counter.Count(passage(old[best])) + 4
	}
	var b strings.Builder
	b.WriteString("Earlier conversation excerpts (verbatim):\n")
	for i, item := range old {
		if selected[i] {
			b.WriteString(passage(item))
		}
	}
	if len(selected) == 0 {
		b.Reset()
		b.WriteString("Earlier conversation omitted; recover source IDs from this checkpoint.")
	}
	summary := b.String()
	if in.Counter.Count(summary)+4+itemsTokens(in.Counter, in.Items[cut:]) > in.TargetTokens {
		return Result{}, ErrImpossibleBudget
	}
	return Result{Summary: summary, CoveredIDs: itemIDs(old), Retained: append([]Item(nil), in.Items[cut:]...)}, nil
}

func passage(item Item) string {
	return fmt.Sprintf("[source=%s role=%s]\n%s\n", item.ID, item.Role, item.Content)
}

func termFreq(s string) map[string]float64 {
	freq := make(map[string]float64)
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			freq[b.String()]++
			b.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return freq
}

func cosine(a, b map[string]float64) float64 {
	dot, an, bn := 0.0, 0.0, 0.0
	for t, v := range a {
		an += v * v
		dot += v * b[t]
	}
	for _, v := range b {
		bn += v * v
	}
	if an == 0 || bn == 0 {
		return 0
	}
	return dot / math.Sqrt(an*bn)
}

func textRank(docs []map[string]float64) []float64 {
	n := len(docs)
	scores := make([]float64, n)
	if n == 0 {
		return scores
	}
	weights := make([][]float64, n)
	for i := range docs {
		weights[i] = make([]float64, n)
		scores[i] = 1 / float64(n)
		for j := 0; j < i; j++ {
			weights[i][j] = cosine(docs[i], docs[j])
			weights[j][i] = weights[i][j]
		}
	}
	degree := make([]float64, n)
	for i := range docs {
		for j := range docs {
			degree[i] += weights[i][j]
		}
	}
	for iteration := 0; iteration < 20; iteration++ {
		next := make([]float64, n)
		for i := range docs {
			next[i] = .15 / float64(n)
			for j := range docs {
				if i == j {
					continue
				}
				if degree[j] > 0 {
					next[i] += .85 * scores[j] * weights[j][i] / degree[j]
				}
			}
		}
		scores = next
	}
	return scores
}

// SortedSelectedIDs makes deterministic selection visible to callers/tests.
func SortedSelectedIDs(summary string, items []Item) []string {
	var ids []string
	for _, item := range items {
		if strings.Contains(summary, "[source="+item.ID+" role=") {
			ids = append(ids, item.ID)
		}
	}
	sort.Strings(ids)
	return ids
}
