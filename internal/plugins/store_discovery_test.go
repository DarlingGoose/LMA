package plugins

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func TestStorePreviewRejectsUnsafeImagesAndSamples(t *testing.T) {
	raw, err := os.ReadFile("../../configs/plugins/system-widgets.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	encoded := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	fixtures := map[string]map[string]any{"machine": {"metrics": map[string]any{"cpu_usage": 0.42}}}
	mime, data, err := ValidateStorePreview(p, "Sample system metrics", encoded, fixtures)
	if err != nil || mime != "image/png" || !bytes.Equal(data, buf.Bytes()) {
		t.Fatalf("valid preview: %s %d %v", mime, len(data), err)
	}
	for _, bad := range []string{"https://publisher.example/preview.png", "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte("<svg/>")), "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("not a png"))} {
		if _, _, err := ValidateStorePreview(p, "", bad, nil); err == nil {
			t.Fatalf("unsafe image accepted: %s", bad)
		}
	}
	if _, _, err := ValidateStorePreview(p, "", "", map[string]map[string]any{"other": {}}); err == nil {
		t.Fatal("unknown widget accepted")
	}
	if _, _, err := ValidateStorePreview(p, "", "", map[string]map[string]any{"machine": {"secret": "value"}}); err == nil {
		t.Fatal("unknown source accepted")
	}
	if _, _, err := ValidateStorePreview(p, "", "", map[string]map[string]any{"machine": {"metrics": map[string]any{"token": "sk-123456789012345678901234567890"}}}); err == nil {
		t.Fatal("secret sample accepted")
	}
}
