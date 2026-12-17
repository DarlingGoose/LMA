package plugins

import "testing"

func TestWidgetResolverMediaClass(t *testing.T) {
	cases := []struct {
		name  string
		types []string
		want  string
	}{
		{
			"image",
			[]string{"image/png", "image/jpeg"},
			"image",
		},
		{
			"video",
			[]string{"video/mp4", "video/webm"},
			"video",
		},
		{
			"hls",
			[]string{
				"application/vnd.apple.mpegurl",
				"application/x-mpegurl",
			},
			"hls",
		},
		{
			"mixed image and video",
			[]string{"image/png", "video/mp4"},
			"",
		},
		{
			"mixed video and hls",
			[]string{
				"video/mp4",
				"application/vnd.apple.mpegurl",
			},
			"",
		},
		{
			"unsupported pdf",
			[]string{"application/pdf"},
			"",
		},
		{
			"empty",
			nil,
			"",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := widgetResolverMediaClass(tc.types)

			if tc.want == "" {
				if err == nil {
					t.Fatal("expected rejection")
				}
				return
			}

			if err != nil || got != tc.want {
				t.Fatalf(
					"got %q, %v; want %q",
					got, err, tc.want,
				)
			}
		})
	}
}

func TestVideoPosterRequiresImageResource(t *testing.T) {
	node := WidgetNode{Type: "video", Provider: "file", ResourceID: "clip", PosterResourceID: "poster"}
	resources := []WidgetResource{
		{ID: "clip", MIMETypes: []string{"video/mp4"}},
		{ID: "poster", MIMETypes: []string{"image/jpeg"}},
	}
	if err := validateWidgetMediaResources(node, resources); err != nil {
		t.Fatal(err)
	}
	resources[1].MIMETypes = []string{"video/mp4"}
	if err := validateWidgetMediaResources(node, resources); err == nil {
		t.Fatal("video-only poster resource was accepted")
	}
	if err := validateWidgetResourceRefs(node, map[string]bool{"clip": true}); err == nil {
		t.Fatal("undeclared poster resource was accepted")
	}
}

func TestResolverAuthorizationRequiresStreamedVideo(t *testing.T) {
	resource := WidgetResource{
		ID: "poster", Origin: "https://example.com", Source: "videos", Path: "items", ItemKey: "video_id",
		MIMETypes: []string{"image/jpeg"},
		Resolver:  &WidgetResourceResolver{Tool: "resolve", URLField: "url", AuthorizationField: "authorization", ExpiresAtField: "expires_at"},
	}
	if err := validateWidgetResource(resource, map[string]bool{"videos": true}); err == nil {
		t.Fatal("image resolver accepted unsupported authorization field")
	}
	resource.MIMETypes = []string{"video/mp4"}
	resource.MaxBytes = 1 << 20
	if err := validateWidgetResource(resource, map[string]bool{"videos": true}); err != nil {
		t.Fatalf("video resolver was rejected: %v", err)
	}
}
