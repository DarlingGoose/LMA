package plugins

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

var widgetResourcePath = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}(\.[A-Za-z_][A-Za-z0-9_]{0,63}){0,3}$`)
var widgetResourceMIME = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true,
	"application/pdf": true, "text/plain": true,
	"video/mp4": true, "video/webm": true, "video/ogg": true, "video/quicktime": true,
	"application/vnd.apple.mpegurl": true, "application/x-mpegurl": true,
}
var widgetBlockedIPs = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// WidgetPublicIP is the IP policy used both for manifest origins and pinned dials.
func WidgetPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return false
	}
	for _, prefix := range widgetBlockedIPs {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func widgetURL(raw string) (*url.URL, error) {
	if len(raw) > 2048 || strings.ContainsAny(raw, "\\\r\n\x00") {
		return nil, errors.New("invalid URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return nil, errors.New("HTTPS URL without credentials or fragment is required")
	}
	if u.Port() != "" && u.Port() != "443" {
		return nil, errors.New("resource URL must use HTTPS port 443")
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || host == "localhost" || strings.HasSuffix(host, ".internal") {
		return nil, errors.New("local resource host is forbidden")
	}
	if ip := net.ParseIP(host); ip != nil && !WidgetPublicIP(ip) {
		return nil, errors.New("non-public resource IP is forbidden")
	}
	return u, nil
}

// ValidateWidgetResourceURL requires an exact approved origin on every URL and redirect.
func ValidateWidgetResourceURL(raw, origin string) (*url.URL, error) {
	u, err := widgetURL(raw)
	if err != nil {
		return nil, err
	}
	base, err := widgetURL(origin)
	if err != nil || (base.Path != "" && base.Path != "/") || base.RawQuery != "" {
		return nil, errors.New("invalid approved resource origin")
	}
	if !strings.EqualFold(u.Hostname(), base.Hostname()) || u.Port() != base.Port() {
		return nil, errors.New("resource origin is not approved")
	}
	return u, nil
}

func validateWidgetResource(resource WidgetResource, sources map[string]bool) error {
	if resource.Kind == "connector_file" {
		if resource.Origin != "" || len(resource.MIMETypes) != 1 || resource.MIMETypes[0] != "application/pdf" {
			return errors.New("connector file resource requires a PDF-only MIME type and no HTTPS origin")
		}
	} else {
		if resource.Kind != "" && resource.Kind != "https" {
			return errors.New("unknown resource kind")
		}
		if _, err := ValidateWidgetResourceURL(resource.Origin, resource.Origin); err != nil {
			return err
		}
	}
	if !sources[resource.Source] || !widgetResourcePath.MatchString(resource.Path) {
		return errors.New("resource requires declared source and simple path")
	}
	if resource.Resolver != nil {
		if resource.Kind == "connector_file" {
			return errors.New(
				"connector file resources cannot use a resolver",
			)
		}

		if !reWidgetField.MatchString(resource.ItemKey) {
			return errors.New(
				"resource resolver requires a valid item_key",
			)
		}

		if resource.URLField != "" {
			return errors.New(
				"resource cannot declare both url_field and resolver",
			)
		}

		mediaClass, err := widgetResolverMediaClass(
			resource.MIMETypes,
		)
		if err != nil {
			return err
		}

		resolver := resource.Resolver

		if resolver.AuthorizationField != "" &&
			!reWidgetField.MatchString(resolver.AuthorizationField) {
			return errors.New("invalid resolver authorization_field")
		}

		if resolver.ExpiresAtField != "" &&
			!reWidgetField.MatchString(resolver.ExpiresAtField) {
			return errors.New("invalid resolver expires_at_field")
		}

		if resolver.AuthorizationField != "" &&
			resolver.ExpiresAtField == "" {
			return errors.New(
				"resolver authorization requires expires_at_field",
			)
		}
		if resolver.AuthorizationField != "" && mediaClass == "image" {
			return errors.New("authorization_field requires streamed video delivery")
		}

		fields := map[string]bool{}

		for _, field := range []string{
			resolver.URLField,
			resolver.AuthorizationField,
			resolver.ExpiresAtField,
		} {
			if field == "" {
				continue
			}
			if fields[field] {
				return errors.New("resolver response fields must be distinct")
			}
			fields[field] = true
		}

	} else {
		if (resource.ItemKey == "") != (resource.URLField == "") {
			return errors.New(
				"item_key and url_field must be declared together",
			)
		}

		if resource.ItemKey != "" &&
			(!reWidgetField.MatchString(resource.ItemKey) ||
				!reWidgetField.MatchString(resource.URLField)) {
			return errors.New("invalid resource item fields")
		}
	}
	if len(resource.MIMETypes) == 0 || len(resource.MIMETypes) > 6 {
		return errors.New("resource requires 1–6 MIME types")
	}
	seen := map[string]bool{}
	for _, mime := range resource.MIMETypes {
		if !widgetResourceMIME[mime] || seen[mime] {
			return fmt.Errorf("unsupported or duplicate resource MIME %q", mime)
		}
		seen[mime] = true
	}
	videoOnly := true
	for _, mediaType := range resource.MIMETypes {
		if !strings.HasPrefix(mediaType, "video/") {
			videoOnly = false
		}
	}
	maxBytes := 8 << 20
	if videoOnly && resource.Kind != "connector_file" {
		maxBytes = 512 << 20
	}
	if resource.MaxBytes < 0 || resource.MaxBytes > maxBytes {
		return fmt.Errorf("resource max_bytes exceeds %d MiB", maxBytes>>20)
	}
	return nil
}

func validateWidgetResourceRefs(node WidgetNode, resources map[string]bool) error {
	if node.PosterResourceID != "" && (node.Type != "video" || !resources[node.PosterResourceID]) {
		return fmt.Errorf("invalid poster resource reference %q", node.PosterResourceID)
	}
	if node.ResourceID != "" {
		if !resources[node.ResourceID] || (node.Type != "image" && node.Type != "gallery" && node.Type != "file" && node.Type != "pdf" && node.Type != "video") {
			return fmt.Errorf("invalid resource reference %q", node.ResourceID)
		}
	}
	for _, child := range node.Children {
		if err := validateWidgetResourceRefs(child, resources); err != nil {
			return err
		}
	}
	if node.Detail != nil {
		if err := validateWidgetResourceRefs(*node.Detail, resources); err != nil {
			return err
		}
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if err := validateWidgetResourceRefs(child, resources); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateWidgetMediaResources(node WidgetNode, resources []WidgetResource) error {
	if node.Type == "video" && node.PosterResourceID != "" {
		valid := false
		for _, resource := range resources {
			if resource.ID != node.PosterResourceID || len(resource.MIMETypes) == 0 {
				continue
			}
			valid = true
			for _, mediaType := range resource.MIMETypes {
				if !map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}[mediaType] {
					valid = false
				}
			}
		}
		if !valid {
			return errors.New("video poster requires an image-only resource")
		}
	}
	if node.Type == "gallery" {
		valid := false
		binding := strings.TrimPrefix(node.Items, "$sources.")
		sourceID, resourcePath, found := strings.Cut(binding, ".")
		for _, resource := range resources {
			if !found || resource.ID != node.ResourceID || resource.Source != sourceID || resource.Path != resourcePath || resource.ItemKey != node.ItemKey || resource.Kind == "connector_file" || len(resource.MIMETypes) == 0 {
				continue
			}
			valid = true
			for _, mediaType := range resource.MIMETypes {
				if !map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}[mediaType] {
					valid = false
				}
			}
		}
		if !valid {
			return errors.New("gallery requires a keyed image-only resource for its source items")
		}
	}
	if node.Type == "video" && node.Provider == "file" {
		valid := false
		for _, resource := range resources {
			if resource.ID == node.ResourceID && resource.Kind != "connector_file" && len(resource.MIMETypes) > 0 {
				valid = true
				for _, mediaType := range resource.MIMETypes {
					if !map[string]bool{"video/mp4": true, "video/webm": true, "video/ogg": true, "video/quicktime": true}[mediaType] {
						valid = false
					}
				}
			}
		}
		if !valid {
			return errors.New("file video requires a video-only resource")
		}
	}
	if node.Type == "video" && node.Provider == "hls" {
		valid := false
		for _, resource := range resources {
			if resource.ID != node.ResourceID || resource.Kind == "connector_file" || len(resource.MIMETypes) == 0 {
				continue
			}
			valid = true
			for _, mediaType := range resource.MIMETypes {
				if mediaType != "application/vnd.apple.mpegurl" && mediaType != "application/x-mpegurl" {
					valid = false
				}
			}
		}
		if !valid {
			return errors.New("HLS video requires a playlist-only resource")
		}
	}
	if node.Type == "pdf" {
		valid := false
		for _, resource := range resources {
			if resource.ID == node.ResourceID && len(resource.MIMETypes) == 1 && resource.MIMETypes[0] == "application/pdf" {
				valid = true
				break
			}
		}
		if !valid {
			return errors.New("pdf node requires an application/pdf-only resource")
		}
	}
	for _, child := range node.Children {
		if err := validateWidgetMediaResources(child, resources); err != nil {
			return err
		}
	}
	if node.Detail != nil {
		if err := validateWidgetMediaResources(*node.Detail, resources); err != nil {
			return err
		}
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if err := validateWidgetMediaResources(child, resources); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateLocalWidgetAction(action WidgetAction, state, resources map[string]bool) error {
	if action.Tool != "" || len(action.Arguments) != 0 || action.Confirm || action.ResultSource != "" {
		return errors.New("local action cannot invoke a tool or require tool approval")
	}
	if action.Kind != "refresh" && len(action.RefreshSources) != 0 {
		return errors.New("refresh_sources is only valid on tool or refresh actions")
	}
	switch action.Kind {
	case "refresh":
		if action.Target != "" || action.Value != nil {
			return errors.New("refresh action cannot have target or value")
		}
	case "state":
		if !state[action.Target] || action.Value == nil {
			return errors.New("state action requires an input ID and value")
		}
		switch value := action.Value.(type) {
		case string:
			if len(value) > 512 {
				return errors.New("state action value is too long")
			}
		case bool, int, int64, float64:
		default:
			return errors.New("state action value must be scalar")
		}
	case "navigate":
		if !safeWidgetLocalPath(action.Target) || action.Value != nil {
			return errors.New("navigate action requires a fixed local path")
		}
	case "link":
		link, err := widgetURL(action.Target)
		if err != nil || link == nil || net.ParseIP(link.Hostname()) != nil || action.Value != nil {
			return errors.New("link action requires a fixed public HTTPS URL")
		}
	case "dialog", "copy", "send_to_chat":
		value, ok := action.Value.(string)
		if action.Target != "" || !ok || value == "" || len(value) > 2000 {
			return errors.New("text action requires a short value")
		}
	case "download":
		if !resources[action.Target] {
			return errors.New("download action requires a resource ID")
		}
		if action.Value != nil {
			if value, ok := action.Value.(string); !ok || len(value) > 512 {
				return errors.New("download item ID must be a short binding or string")
			}
		}
	case "auth":
		if action.Target != "" || action.Value != nil {
			return errors.New("auth action uses the current plugin identity")
		}
	default:
		return fmt.Errorf("unsupported action kind %q", action.Kind)
	}
	return nil
}

func safeWidgetLocalPath(value string) bool {
	if len(value) == 0 || len(value) > 512 || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "\\\r\n\x00") {
		return false
	}
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "" && u.Host == "" && u.Fragment == "" && !strings.Contains(u.Path, "..")
}

// widgetResolverMediaClass prevents a sensitive resource
// from mixing incompatible delivery mechanisms.
func widgetResolverMediaClass(
	mimeTypes []string,
) (string, error) {
	class := ""

	for _, mediaType := range mimeTypes {
		var current string

		switch mediaType {
		case "image/jpeg", "image/png",
			"image/webp", "image/gif":
			current = "image"

		case "video/mp4", "video/webm",
			"video/ogg", "video/quicktime":
			current = "video"

		case "application/vnd.apple.mpegurl",
			"application/x-mpegurl":
			current = "hls"

		default:
			return "", errors.New(
				"unsupported resolver media type",
			)
		}

		if class != "" && class != current {
			return "", errors.New(
				"resolver cannot mix media classes",
			)
		}

		class = current
	}

	if class == "" {
		return "", errors.New(
			"resolver requires a media type",
		)
	}

	return class, nil
}
