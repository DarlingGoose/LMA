package chat

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// toolSearchIndex is built from the current turn's authorized catalog. It
// indexes compact metadata, while full schemas stay out of the model prompt
// until a tool is selected.
type toolSearchIndex struct {
	docs      []toolSearchDoc
	df        map[string]int
	avgLength float64
}

type toolSearchDoc struct {
	alias  string
	name   string
	terms  map[string]float64
	length float64
}

type toolSearchHit struct {
	alias string
	score float64
}

func toolSearchTerms(s string) []string {
	parts := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	terms := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) < 2 {
			continue
		}
		switch part {
		case "the", "and", "for", "with", "from", "into", "this", "that", "tool", "tools", "use", "using", "get", "a", "an", "to", "of", "in", "on":
			continue
		}
		// Common English plurals are enough to match "commits" to "commit"
		// without adding a stemmer dependency or changing tool identifiers.
		if len(part) > 4 && strings.HasSuffix(part, "ies") {
			part = part[:len(part)-3] + "y"
		} else if len(part) > 3 && strings.HasSuffix(part, "s") && !strings.HasSuffix(part, "ss") {
			part = part[:len(part)-1]
		}
		terms = append(terms, part)
	}
	return terms
}

func newToolSearchIndex(entries []LazyToolEntry) *toolSearchIndex {
	idx := &toolSearchIndex{df: make(map[string]int)}
	for _, entry := range entries {
		doc := toolSearchDoc{alias: entry.Alias, name: strings.ToLower(entry.ToolName), terms: make(map[string]float64)}
		add := func(s string, weight float64) {
			for _, term := range toolSearchTerms(s) {
				doc.terms[term] += weight
				doc.length += weight
			}
		}
		add(entry.ToolName, 4)
		add(entry.ServerID, 2)
		description := entry.Description
		if len(description) > 1024 {
			description = description[:1024]
		}
		add(description, 1)
		if fn, ok := entry.Definition["function"].(map[string]any); ok {
			if params, ok := fn["parameters"].(map[string]any); ok {
				if props, ok := params["properties"].(map[string]any); ok {
					// Schemas can be large; keep indexing bounded and deterministic.
					keys := make([]string, 0, len(props))
					for name := range props {
						keys = append(keys, name)
					}
					sort.Strings(keys)
					if len(keys) > 64 {
						keys = keys[:64]
					}
					for _, name := range keys {
						raw := props[name]
						add(name, 0.75)
						if field, ok := raw.(map[string]any); ok {
							if desc, ok := field["description"].(string); ok {
								if len(desc) > 256 {
									desc = desc[:256]
								}
								add(desc, 0.25)
							}
						}
					}
				}
			}
		}
		for term := range doc.terms {
			idx.df[term]++
		}
		idx.avgLength += doc.length
		idx.docs = append(idx.docs, doc)
	}
	if len(idx.docs) > 0 {
		idx.avgLength /= float64(len(idx.docs))
	}
	return idx
}

func (idx *toolSearchIndex) search(query string, excluded map[string]bool) []toolSearchHit {
	if idx == nil || len(idx.docs) == 0 {
		return nil
	}
	queryTerms := toolSearchTerms(query)
	seen := make(map[string]bool, len(queryTerms))
	var hits []toolSearchHit
	for _, doc := range idx.docs {
		if excluded[doc.alias] {
			continue
		}
		if len(queryTerms) == 0 {
			hits = append(hits, toolSearchHit{alias: doc.alias, score: 1})
			continue
		}
		clear(seen)
		var score float64
		for _, term := range queryTerms {
			if seen[term] {
				continue
			}
			seen[term] = true
			tf := doc.terms[term]
			if tf == 0 {
				continue
			}
			idf := math.Log(1 + (float64(len(idx.docs)-idx.df[term])+0.5)/(float64(idx.df[term])+0.5))
			lengthRatio := 1.0
			if idx.avgLength > 0 {
				lengthRatio = doc.length / idx.avgLength
			}
			score += idf * tf * 2.2 / (tf + 1.2*(0.25+0.75*lengthRatio))
		}
		if score > 0 {
			hits = append(hits, toolSearchHit{alias: doc.alias, score: score})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].alias < hits[j].alias
	})
	return hits
}
