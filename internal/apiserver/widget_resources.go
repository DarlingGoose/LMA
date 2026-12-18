package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

type widgetResourceCacheEntry struct {
	data    []byte
	mime    string
	expires time.Time
}

type widgetIPLookup func(context.Context, string) ([]net.IPAddr, error)
type widgetDial func(context.Context, string, string) (net.Conn, error)

var widgetVideoRange = regexp.MustCompile(`^bytes=(?:[0-9]+-[0-9]*|-[0-9]+)$`)
var widgetVideoContentRange = regexp.MustCompile(`^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`)

func logWidgetResourceFailure(w http.ResponseWriter, r *http.Request, stage string) {
	slog.Warn("widget resource delivery failed",
		"request_id", w.Header().Get("X-Request-ID"),
		"stage", stage,
		"connector_id", mux.Vars(r)["connectorId"],
		"plugin_id", mux.Vars(r)["pluginId"],
		"widget_id", mux.Vars(r)["widgetId"],
		"resource_id", mux.Vars(r)["resourceId"])
}

func widgetVideoResource(resource plugins.WidgetResource) bool {
	if resource.Kind == "connector_file" || len(resource.MIMETypes) == 0 {
		return false
	}
	for _, mediaType := range resource.MIMETypes {
		if !strings.HasPrefix(mediaType, "video/") {
			return false
		}
	}
	return true
}

func widgetHLSResource(resource plugins.WidgetResource) bool {
	if resource.Kind == "connector_file" || len(resource.MIMETypes) == 0 {
		return false
	}
	for _, mediaType := range resource.MIMETypes {
		if mediaType != "application/vnd.apple.mpegurl" && mediaType != "application/x-mpegurl" {
			return false
		}
	}
	return true
}

func (s *widgetRuntime) HandleResource(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeWidgetRequest(w, r)
	if !ok {
		return
	}
	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if !normalizeWidgetRequest(w, definition, &req) {
		return
	}
	var resource *plugins.WidgetResource
	for i := range definition.Resources {
		if definition.Resources[i].ID == mux.Vars(r)["resourceId"] {
			resource = &definition.Resources[i]
			break
		}
	}
	if resource == nil {
		widgetError(w, http.StatusNotFound, "resource not found")
		return
	}
	if widgetVideoResource(*resource) {
		widgetError(w, http.StatusMethodNotAllowed, "video requires the stream endpoint")
		return
	}
	if widgetHLSResource(*resource) {
		widgetError(w, http.StatusMethodNotAllowed, "HLS requires the playlist endpoint")
		return
	}
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	outcome := "denied"
	defer func() {
		if s.mcp.OnAudit != nil {
			s.mcp.OnAudit(r.Context(), session.UserID, "widget.resource.read", string(authz.UserScope), session.UserID, outcome, map[string]any{
				"connector_id": connectorID, "plugin_id": mux.Vars(r)["pluginId"], "widget_id": definition.ID, "revision": definition.Revision, "resource_id": resource.ID,
			})
		}
	}()
	rawURL, err := s.resolveWidgetResourceURL(r, req, *resource)
	if err != nil {
		logWidgetResourceFailure(w, r, "source_or_resolver:"+err.Error())
		widgetError(w, http.StatusNotFound, "resource unavailable")
		return
	}
	if resource.Kind == "connector_file" {
		if s.files == nil {
			widgetError(w, http.StatusServiceUnavailable, "file service unavailable")
			return
		}
		limit := resource.MaxBytes
		if limit <= 0 {
			limit = 4 << 20
		}
		data, err := s.files.ReadWidgetPDF(r, rawURL, limit)
		if err != nil {
			widgetError(w, http.StatusNotFound, "PDF unavailable")
			return
		}
		outcome = "allowed"
		writeWidgetResource(w, "application/pdf", data)
		return
	}
	if _, err := plugins.ValidateWidgetResourceURL(rawURL, resource.Origin); err != nil {
		logWidgetResourceFailure(w, r, "origin_validation")
		widgetError(w, http.StatusBadRequest, "resource URL is not approved")
		return
	}
	if resource.Resolver != nil {
		ctx, cancel := context.WithTimeout(
			r.Context(),
			20*time.Second,
		)
		defer cancel()

		data, contentType, err := s.fetchResource(
			ctx,
			*resource,
			rawURL,
		)

		if err != nil {
			logWidgetResourceFailure(w, r, "private_upstream_fetch_or_content_validation")
			widgetError(
				w,
				http.StatusBadGateway,
				"private resource fetch failed",
			)
			return
		}

		outcome = "allowed"
		writeWidgetResource(w, contentType, data)
		return
	}
	hash := sha256.Sum256([]byte(strings.Join([]string{session.UserID, connectorID, mux.Vars(r)["pluginId"], definition.ID, strconv.Itoa(definition.Revision), resource.ID, rawURL}, "\x00")))
	cacheKey := hex.EncodeToString(hash[:])
	s.mu.Lock()
	cached, hit := s.resourceCache[cacheKey]
	if hit && time.Now().After(cached.expires) {
		delete(s.resourceCache, cacheKey)
		hit = false
	}
	s.mu.Unlock()
	if hit {
		outcome = "allowed"
		writeWidgetResource(w, cached.mime, cached.data)
		return
	}
	data, contentType, err := s.fetchResource(
		r.Context(),
		*resource,
		rawURL,
	)
	if err != nil {
		logWidgetResourceFailure(w, r, "upstream_fetch_or_content_validation")
		widgetError(w, http.StatusBadGateway, "resource fetch failed")
		return
	}
	s.mu.Lock()
	if s.resourceCache == nil || len(s.resourceCache) >= 8 {
		s.resourceCache = make(map[string]widgetResourceCacheEntry)
	}
	s.resourceCache[cacheKey] = widgetResourceCacheEntry{data: data, mime: contentType, expires: time.Now().Add(30 * time.Second)}
	s.mu.Unlock()
	outcome = "allowed"
	writeWidgetResource(w, contentType, data)
}

// HandleVideoStream resolves each request against the current authorized source.
// Only parameter-free sources are supported, so source arguments never enter a URL.
func (s *widgetRuntime) HandleVideoStream(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 {
		widgetError(w, http.StatusBadRequest, "revision required")
		return
	}
	req := widgetRequest{Revision: revision}
	if itemID := r.URL.Query().Get("item_id"); itemID != "" {
		req.Event = itemID
	}
	if len(r.URL.Query().Get("item_id")) > 128 {
		widgetError(w, http.StatusBadRequest, "invalid item ID")
		return
	}
	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if len(definition.Parameters) != 0 {
		widgetError(w, http.StatusBadRequest, "video source requires a parameter-free widget")
		return
	}
	if !normalizeWidgetRequest(w, definition, &req) {
		return
	}
	var resource *plugins.WidgetResource
	for i := range definition.Resources {
		if definition.Resources[i].ID == mux.Vars(r)["resourceId"] {
			resource = &definition.Resources[i]
			break
		}
	}
	if resource == nil || !widgetVideoResource(*resource) {
		widgetError(w, http.StatusNotFound, "video resource unavailable")
		return
	}
	if resource.Resolver != nil {
		widgetError(w, http.StatusForbidden, "playback session required")
		return
	}
	for _, source := range definition.Sources {
		if source.ID == resource.Source && (len(source.Arguments) != 0 || source.When != "") {
			widgetError(w, http.StatusBadRequest, "video source must be parameter-free")
			return
		}
	}
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	outcome := "denied"
	defer func() {
		if s.mcp.OnAudit != nil {
			s.mcp.OnAudit(r.Context(), session.UserID, "widget.resource.read", string(authz.UserScope), session.UserID, outcome, map[string]any{"connector_id": connectorID, "plugin_id": mux.Vars(r)["pluginId"], "widget_id": definition.ID, "revision": definition.Revision, "resource_id": resource.ID})
		}
	}()
	rawURL, err := s.resolveWidgetResourceURL(r, req, *resource)
	if err != nil {
		widgetError(w, http.StatusNotFound, "video unavailable")
		return
	}
	rangeHeader := r.Header.Get("Range")
	if rangeHeader != "" && !widgetVideoRange.MatchString(rangeHeader) {
		widgetError(w, http.StatusBadRequest, "invalid video range")
		return
	}
	response, closeTransport, err := openWidgetResource(r.Context(), *resource, rawURL, rangeHeader, nil, nil, nil)
	if err != nil {
		widgetError(w, http.StatusBadGateway, "video fetch failed")
		return
	}
	defer closeTransport()
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		widgetError(w, http.StatusBadGateway, "video source unavailable")
		return
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		widgetError(w, http.StatusBadGateway, "video content type unavailable")
		return
	}
	allowed := false
	for _, item := range resource.MIMETypes {
		if item == mediaType {
			allowed = true
		}
	}
	if !allowed {
		widgetError(w, http.StatusBadGateway, "video content type not approved")
		return
	}
	limit := resource.MaxBytes
	if limit <= 0 {
		limit = 128 << 20
	}
	if response.ContentLength < 0 || response.ContentLength > int64(limit) {
		widgetError(w, http.StatusBadGateway, "video exceeds size limit")
		return
	}
	if response.StatusCode == http.StatusPartialContent {
		contentRange := response.Header.Get("Content-Range")
		parts := widgetVideoContentRange.FindStringSubmatch(contentRange)
		if parts == nil {
			widgetError(w, http.StatusBadGateway, "invalid video range response")
			return
		}
		start, startErr := strconv.ParseInt(parts[1], 10, 64)
		end, endErr := strconv.ParseInt(parts[2], 10, 64)
		total, totalErr := strconv.ParseInt(parts[3], 10, 64)
		if startErr != nil || endErr != nil || totalErr != nil || total < 1 || total > int64(limit) || start > end || end >= total || end-start+1 != response.ContentLength {
			widgetError(w, http.StatusBadGateway, "video exceeds size limit")
			return
		}
		w.Header().Set("Content-Range", contentRange)
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if response.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(response.ContentLength, 10))
	}
	w.WriteHeader(response.StatusCode)
	n, copyErr := io.Copy(w, io.LimitReader(response.Body, int64(limit)+1))
	if copyErr == nil && n == response.ContentLength {
		outcome = "allowed"
	}
}

func writeWidgetResource(w http.ResponseWriter, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(data)
}

func (s *widgetRuntime) resolveWidgetResourceURL(
	r *http.Request,
	req widgetRequest,
	resource plugins.WidgetResource,
) (string, error) {
	result, err := s.resolveWidgetResourceResult(
		r,
		req,
		resource,
	)
	if err != nil {
		return "", err
	}

	if result.Authorization != nil {
		return "", errPlaybackAuthorization
	}

	return result.URL, nil
}

func (s *widgetRuntime) resolveWidgetResourceResult(r *http.Request, req widgetRequest, resource plugins.WidgetResource) (resolvedWidgetResource, error) {
	vars := make(map[string]string)
	for name, value := range mux.Vars(r) {
		vars[name] = value
	}
	vars["sourceId"] = resource.Source
	encoded, err := json.Marshal(req)
	if err != nil {
		return resolvedWidgetResource{}, err
	}
	ctx := r.Context()
	if resource.Kind == "connector_file" {
		ctx = context.WithValue(ctx, widgetInternalResourceKey{}, true)
	}
	check := mux.SetURLVars(r.Clone(ctx), vars)
	check.Body = io.NopCloser(bytes.NewReader(encoded))
	w := httptest.NewRecorder()
	s.HandleSnapshot(w, check)
	if w.Code != http.StatusOK {
		return resolvedWidgetResource{}, fmt.Errorf("resource source HTTP %d", w.Code)
	}
	var envelope struct {
		Data any `json:"data"`
	}
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
		return resolvedWidgetResource{}, errors.New("resource source invalid")
	}
	value, err := resolveWidgetResourcePath(envelope.Data, resource)
	if err != nil {
		return resolvedWidgetResource{}, err
	}
	if resource.ItemKey != "" {
		key, ok := req.Event.(string)
		if !ok || key == "" || len(key) > 128 {
			return resolvedWidgetResource{}, errors.New("resource item ID required")
		}
		rows, ok := value.([]any)
		if !ok {
			return resolvedWidgetResource{}, errors.New("resource rows unavailable")
		}
		matches := 0
		var matchedItem map[string]any

		for _, row := range rows {
			object, ok := row.(map[string]any)
			if !ok {
				continue
			}

			if id, ok := object[resource.ItemKey]; ok &&
				widgetResourceScalar(id) == key {
				matchedItem = object
				matches++
			}
		}

		if matches != 1 {
			return resolvedWidgetResource{}, errors.New("resource item unavailable")
		}

		if resource.Resolver != nil {
			req.Item = matchedItem

			return s.invokeWidgetResourceResolverResult(
				r,
				req,
				resource,
			)
		}

		value = matchedItem[resource.URLField]
	} else if req.Event != nil {
		return resolvedWidgetResource{}, errors.New("unexpected item ID")
	}
	rawURL, ok := value.(string)
	if !ok || rawURL == "" {
		return resolvedWidgetResource{}, errors.New("resource URL unavailable")
	}
	return resolvedWidgetResource{URL: rawURL}, nil
}

func resolveWidgetResourcePath(data any, resource plugins.WidgetResource) (any, error) {
	var value any = data
	for _, field := range strings.Split(resource.Path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("resource path unavailable")
		}
		value, ok = object[field]
		if !ok {
			// Older video-detail manifests declare "items" even though get_video
			// returns one top-level video. The item ID must still match the
			// currently authorized snapshot before invoking its resolver.
			if resource.Resolver != nil && resource.Path == "items" && field == "items" {
				if id, present := object[resource.ItemKey]; present && widgetResourceScalar(id) != "" {
					value = []any{object}
					break
				}
			}
			return nil, errors.New("resource path unavailable")
		}
	}
	// Detail tools can return one authorized item as an object rather than
	// an array. Keep the same exact item-ID check used for collection resources.
	if resource.Resolver != nil && resource.ItemKey != "" {
		if item, ok := value.(map[string]any); ok {
			if id, present := item[resource.ItemKey]; present && widgetResourceScalar(id) != "" {
				return []any{item}, nil
			}
			return nil, errors.New("resource item unavailable")
		}
	}
	return value, nil
}

func widgetResourceScalar(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

func fetchWidgetResource(ctx context.Context, resource plugins.WidgetResource, rawURL string, lookup widgetIPLookup, dial widgetDial, tlsConfig *tls.Config) ([]byte, string, error) {
	response, closeTransport, err := openWidgetResource(ctx, resource, rawURL, "", lookup, dial, tlsConfig)
	if err != nil {
		return nil, "", err
	}
	defer closeTransport()
	defer response.Body.Close()
	limit := resource.MaxBytes
	if limit <= 0 {
		limit = 4 << 20
	}
	if response.StatusCode != http.StatusOK {
		return nil, "", errors.New("resource returned non-200 status")
	}
	if response.ContentLength > int64(limit) {
		return nil, "", errors.New("resource exceeds size limit")
	}
	declared, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return nil, "", errors.New("resource content type is missing")
	}
	allowed := false
	for _, item := range resource.MIMETypes {
		if item == declared {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, "", errors.New("resource content type is not approved")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil || len(body) == 0 || len(body) > limit {
		return nil, "", errors.New("resource body is unavailable or oversized")
	}
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(body))
	if detected != declared {
		return nil, "", errors.New("resource content type does not match bytes")
	}
	return body, declared, nil
}

func openWidgetResource(
	ctx context.Context,
	resource plugins.WidgetResource,
	rawURL, rangeHeader string,
	lookup widgetIPLookup,
	dial widgetDial,
	tlsConfig *tls.Config,
) (*http.Response, func(), error) {
	return openAuthorizedWidgetResource(
		ctx,
		resource,
		rawURL,
		rangeHeader,
		nil,
		lookup,
		dial,
		tlsConfig,
	)
}

func openAuthorizedWidgetResource(ctx context.Context, resource plugins.WidgetResource, rawURL, rangeHeader string,
	authorization *widgetMediaAuthorization, lookup widgetIPLookup, dial widgetDial, tlsConfig *tls.Config) (*http.Response, func(), error) {
	u, err := plugins.ValidateWidgetResourceURL(rawURL, resource.Origin)
	if err != nil {
		return nil, nil, err
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: 10 * time.Second, TLSClientConfig: tlsConfig, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, errors.New("invalid resource destination")
		}
		ips, err := lookup(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("resource DNS unavailable")
		}
		for _, ip := range ips {
			if !plugins.WidgetPublicIP(ip.IP) {
				return nil, errors.New("resource DNS resolved to private address")
			}
		}
		return dial(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}}
	client := &http.Client{Transport: transport, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if resource.Resolver != nil || authorization != nil {
			return errors.New(
				"private resource redirects are forbidden",
			)
		}
		if len(via) >= 3 {
			return errors.New("resource redirect limit exceeded")
		}
		_, err := plugins.ValidateWidgetResourceURL(next.URL.String(), resource.Origin)
		return err
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		transport.CloseIdleConnections()
		return nil, nil, err
	}
	request.Header.Set("Accept", strings.Join(resource.MIMETypes, ", "))

	if authorization != nil {
		if authorization.Type != "bearer" ||
			authorization.Token == "" {
			transport.CloseIdleConnections()
			return nil, nil, errPlaybackAuthorization
		}

		request.Header.Set(
			"Authorization",
			"Bearer "+authorization.Token,
		)
	}

	if rangeHeader != "" {
		request.Header.Set("Range", rangeHeader)
	}
	response, err := client.Do(request)
	if err != nil {
		transport.CloseIdleConnections()
		if resource.Resolver != nil || authorization != nil {
			return nil, nil, errors.New(
				"private resource request failed",
			)
		}

		return nil, nil, err
	}
	return response, transport.CloseIdleConnections, nil
}

type widgetResourceFetcher func(
	context.Context,
	plugins.WidgetResource,
	string,
) ([]byte, string, error)
