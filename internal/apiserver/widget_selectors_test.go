package apiserver

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func testWidgetSelector() plugins.WidgetParameterSelector {
	return plugins.WidgetParameterSelector{
		Items:            "$result.items",
		Value:            "$item.id",
		LabelField:       "$item.name",
		DescriptionField: "$item.description",
	}
}

func TestWidgetSelectorProjection(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{
				"id":          "video-1",
				"name":        "Example video",
				"description": "Description",
				"private":     "not projected",
			},
			map[string]any{
				"id":   "video-1",
				"name": "Duplicate",
			},
			map[string]any{
				"id":   123,
				"name": "Invalid identifier",
			},
			map[string]any{
				"id":   "",
				"name": "Empty identifier",
			},
		},
	}

	result, ok := projectWidgetSelectorOptions(
		data,
		testWidgetSelector(),
		"id",
		plugins.ParamSpec{
			Type:      "string",
			Required:  true,
			MaxLength: 128,
		},
		"",
	)

	if !ok || len(result.Options) != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}

	option := result.Options[0]

	if option.Value != "video-1" ||
		option.Label != "Example video" ||
		option.Description != "Description" {
		t.Fatalf("unexpected option: %+v", option)
	}

	encoded, _ := json.Marshal(result)

	if strings.Contains(string(encoded), "not projected") {
		t.Fatal("unprojected data leaked")
	}
}

func TestWidgetSelectorOptionLimit(t *testing.T) {
	items := make([]any, 100)

	for i := range items {
		items[i] = map[string]any{
			"id":   fmt.Sprintf("id-%d", i),
			"name": fmt.Sprintf("Item %d", i),
		}
	}

	result, ok := projectWidgetSelectorOptions(
		map[string]any{"items": items},
		testWidgetSelector(),
		"id",
		plugins.ParamSpec{Type: "string"},
		"",
	)

	if !ok ||
		len(result.Options) != plugins.MaxWidgetSelectorOptions ||
		!result.Truncated {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestWidgetSelectorLocalFiltering(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{
				"id": "1", "name": "Go programming",
			},
			map[string]any{
				"id": "2", "name": "Japanese grammar",
			},
		},
	}

	result, ok := projectWidgetSelectorOptions(
		data,
		testWidgetSelector(),
		"id",
		plugins.ParamSpec{Type: "string"},
		"JAPANESE",
	)

	if !ok || len(result.Options) != 1 ||
		result.Options[0].Value != "2" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestWidgetSelectorRejectsInvalidItems(t *testing.T) {
	for _, data := range []any{
		nil,
		map[string]any{},
		map[string]any{"items": "not an array"},
		map[string]any{"items": map[string]any{}},
	} {
		_, ok := projectWidgetSelectorOptions(
			data,
			testWidgetSelector(),
			"id",
			plugins.ParamSpec{Type: "string"},
			"",
		)

		if ok {
			t.Fatalf("accepted invalid items: %+v", data)
		}
	}
}

func TestWidgetSelectorParameterConstraints(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{
				"id": "too-long", "name": "Invalid",
			},
			map[string]any{
				"id": "ok", "name": "Valid",
			},
		},
	}

	result, ok := projectWidgetSelectorOptions(
		data,
		testWidgetSelector(),
		"id",
		plugins.ParamSpec{
			Type:      "string",
			MaxLength: 4,
		},
		"",
	)

	if !ok || len(result.Options) != 1 ||
		result.Options[0].Value != "ok" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestWidgetSelectorUTF8Truncation(t *testing.T) {
	value := widgetSelectorText(
		strings.Repeat("日本語", 200),
		256,
	)

	if len(value) > 256 || !utf8.ValidString(value) {
		t.Fatal("invalid UTF-8 truncation")
	}
}

func TestWidgetSelectorResponseBudget(t *testing.T) {
	result := widgetSelectorResponse{
		Options: []widgetSelectorOption{},
	}

	for i := 0; i < 50; i++ {
		result.Options = append(
			result.Options,
			widgetSelectorOption{
				Value: fmt.Sprintf(
					"%d-%s", i, strings.Repeat("x", 1000),
				),
				Label:       strings.Repeat("x", 256),
				Description: strings.Repeat("x", 512),
			},
		)
	}

	recorder := httptest.NewRecorder()

	writeWidgetSelectorResponse(recorder, result)

	if recorder.Body.Len() > widgetSelectorMaxResponseBytes {
		t.Fatal("response exceeds byte budget")
	}

	var decoded widgetSelectorResponse

	if err := json.Unmarshal(
		recorder.Body.Bytes(), &decoded,
	); err != nil {
		t.Fatal(err)
	}

	if !decoded.Truncated ||
		len(decoded.Options) == 0 ||
		len(decoded.Options) >= 50 {
		t.Fatalf("unexpected result: %+v", decoded)
	}
}
