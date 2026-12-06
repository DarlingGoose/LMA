package chat

import (
	"strings"
	"testing"
)

func TestAppendSourcesFromSuccessfulToolResults(t *testing.T) {
	web := "Web search results:\n\n1. **Example guide**\n   URL: https://example.com/guide\n   Summary\n\n2. **Second**\n   URL: https://example.org/page"
	refs := sourceRefsFromTool(BuiltinServerID, BuiltinToolWebSearch, nil, web)
	refs = append(refs, sourceRefsFromTool(BuiltinServerID, BuiltinToolWebFetch, nil, "Title: Guide\nURL: https://example.com/guide\n\nContent")...)
	refs = append(refs, sourceRefsFromTool(BuiltinServerID, BuiltinToolDocsSearch, nil, "1. **docs/DEPLOYMENT.md — Storage**\nDetails")...)
	refs = append(refs, sourceRefsFromTool("lma_files", "read", map[string]any{"file": "notes/report.pdf"}, "content")...)
	got := appendSources("The answer.", refs)
	if strings.Count(got, "https://example.com/guide") != 1 || !strings.Contains(got, "### Sources\n\n") || !strings.Contains(got, "`docs/DEPLOYMENT.md`") || !strings.Contains(got, "`notes/report.pdf`") {
		t.Fatalf("unexpected sources section: %q", got)
	}
	if got := appendSources("", refs); got != "" {
		t.Fatalf("empty answer should stay empty, got %q", got)
	}
	if got := appendSources("The answer.\n", refs); !strings.HasPrefix(got, "The answer.\n") {
		t.Fatalf("source section must preserve streamed answer prefix, got %q", got)
	}
}
