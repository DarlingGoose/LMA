package plugins

import (
	"encoding/json"
	"net"
	"testing"
)

func TestWidgetResourceOriginAndActionContract(t *testing.T) {
	valid := WidgetResource{ID: "cover", Origin: "https://assets.example.com", Source: "catalog", Path: "items", ItemKey: "id", URLField: "url", MIMETypes: []string{"image/png"}, MaxBytes: 1024}
	if err := validateWidgetResource(valid, map[string]bool{"catalog": true}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"http://assets.example.com/cover.png", "https://127.0.0.1/cover.png", "https://169.254.169.254/latest/meta-data", "https://100.64.0.1/cover.png", "https://198.18.0.1/cover.png", "https://user@assets.example.com/cover.png", "https://other.example.com/cover.png", "https://assets.example.com:8443/cover.png", "https://assets.example.com\\@other.example.com/cover.png",
	} {
		if _, err := ValidateWidgetResourceURL(raw, valid.Origin); err == nil {
			t.Errorf("accepted resource URL %q", raw)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "169.254.169.254", "100.64.1.1", "198.18.0.1", "::1", "fc00::1"} {
		if WidgetPublicIP(net.ParseIP(ip)) {
			t.Errorf("accepted private IP %s", ip)
		}
	}
	if !WidgetPublicIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("public IP blocked")
	}
	resources := map[string]bool{"cover": true}
	state := map[string]bool{"query": true}
	for _, action := range []WidgetAction{
		{ID: "refresh", Kind: "refresh"},
		{ID: "state", Kind: "state", Target: "query", Value: "hello"},
		{ID: "navigate", Kind: "navigate", Target: "/overview"},
		{ID: "dialog", Kind: "dialog", Value: "Details"},
		{ID: "copy", Kind: "copy", Value: "$sources.catalog.value"},
		{ID: "download", Kind: "download", Target: "cover", Value: "$event.value"},
		{ID: "link", Kind: "link", Target: "https://example.com/item"},
		{ID: "auth", Kind: "auth"},
		{ID: "send", Kind: "send_to_chat", Value: "Inspect this"},
	} {
		if err := validateLocalWidgetAction(action, state, resources); err != nil {
			t.Errorf("%s: %v", action.Kind, err)
		}
	}
	for _, action := range []WidgetAction{
		{Kind: "navigate", Target: "//evil.example.com"}, {Kind: "navigate", Target: "/../secret"},
		{Kind: "link", Target: "javascript:alert(1)"}, {Kind: "link", Target: "https://127.0.0.1/"},
		{Kind: "state", Target: "unknown", Value: "hi"}, {Kind: "download", Target: "unknown"},
		{Kind: "copy", Value: "hi", Tool: "hidden"}, {Kind: "auth", Target: "other"},
	} {
		if err := validateLocalWidgetAction(action, state, resources); err == nil {
			t.Errorf("accepted invalid action %+v", action)
		}
	}
}

func TestWidgetHostDocumentActionContract(t *testing.T) {
	manifest := `
version: 1
id: document_fixture
kind: command
enabled: true
tools:
  - name: inspect
    command: /bin/echo
    args: ['{{content}}']
    read_only: true
    parameters:
      content: {type: string, required: true, max_length: 12000}
widgets:
  - id: document
    name: Document
    revision: 1
    actions:
      - id: inspect_canvas
        tool: inspect
        host_button: true
        label: Inspect document
        document_input: true
        arguments: {content: '$document.content'}
    root: {type: text, text: Document}
`
	p, err := ParseYAML(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Widgets[0].Actions[0].DocumentInput {
		t.Fatal("document input lost")
	}
	p.Widgets[0].Actions[0].HostButton = false
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("accepted document binding without host button")
	}
	p.Widgets[0].Actions[0].HostButton = true
	p.Widgets[0].Actions[0].Arguments["content"] = "$document.secret"
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("accepted undeclared document field")
	}
}

func TestWidgetLocalActionsAndResourcesManifestRoundTrip(t *testing.T) {
	manifest := `
version: 1
id: catalog_fixture
kind: command
enabled: true
tools:
  - {name: catalog, description: Catalog, command: /bin/echo, args: ['{"items":[]}'], read_only: true}
widgets:
  - id: catalog
    name: Catalog
    revision: 1
    state: {query: {type: string}}
    sources: [{id: catalog, tool: catalog, decoder: json}]
    resources:
      - {id: cover, origin: 'https://assets.example.com', source: catalog, path: items, item_key: id, url_field: image_url, mime_types: [image/png], max_bytes: 4096}
    actions:
      - {id: refresh, kind: refresh, refresh_sources: [catalog]}
      - {id: search, kind: state, target: query, value: hello}
      - {id: copy, kind: copy, value: '$state.query'}
    root:
      type: column
      children:
        - {type: input, id: query}
        - {type: button, label: Refresh, action_id: refresh}
        - {type: list, items: '$sources.catalog.items', item_key: id, children: [{type: image, resource_id: cover, value: '$item.id'}]}
`
	p, err := ParseYAML(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Widgets) != 1 || len(p.Widgets[0].Resources) != 1 || p.Widgets[0].Actions[0].Kind != "refresh" {
		t.Fatal("local contracts lost while parsing")
	}
	encoded, err := json.Marshal(p.Widgets[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded WidgetDefinition
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Root.Children[2].Children[0].ResourceID != "cover" {
		t.Fatal("resource reference lost in catalog round trip")
	}
	for _, raw := range []string{"$item.name", "$item.url"} {
		if err := validateWidgetActionBindings(raw, map[string]bool{"catalog": true}, nil, nil, false, false); err == nil {
			t.Errorf("accepted item binding without collection selection: %s", raw)
		}
		if err := validateWidgetActionBindings(raw, map[string]bool{"catalog": true}, nil, nil, true, false); err != nil {
			t.Errorf("rejected item binding for keyed collection: %v", err)
		}
	}
}
