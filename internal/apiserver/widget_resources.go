package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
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
		widgetError(w, http.StatusNotFound, "resource unavailable")
		return
	}
	if _, err := plugins.ValidateWidgetResourceURL(rawURL, resource.Origin); err != nil {
		widgetError(w, http.StatusBadRequest, "resource URL is not approved")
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
	data, contentType, err := fetchWidgetResource(r.Context(), *resource, rawURL, nil, nil, nil)
	if err != nil {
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

func writeWidgetResource(w http.ResponseWriter, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(data)
}

func (s *widgetRuntime) resolveWidgetResourceURL(r *http.Request, req widgetRequest, resource plugins.WidgetResource) (string, error) {
	vars := make(map[string]string)
	for name, value := range mux.Vars(r) {
		vars[name] = value
	}
	vars["sourceId"] = resource.Source
	encoded, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	check := mux.SetURLVars(r.Clone(r.Context()), vars)
	check.Body = io.NopCloser(bytes.NewReader(encoded))
	w := httptest.NewRecorder()
	s.HandleSnapshot(w, check)
	if w.Code != http.StatusOK {
		return "", errors.New("resource source unavailable")
	}
	var envelope struct {
		Data any `json:"data"`
	}
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
		return "", errors.New("resource source invalid")
	}
	var value any = envelope.Data
	for _, field := range strings.Split(resource.Path, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return "", errors.New("resource path unavailable")
		}
		value, ok = object[field]
		if !ok {
			return "", errors.New("resource path unavailable")
		}
	}
	if resource.ItemKey != "" {
		key, ok := req.Event.(string)
		if !ok || key == "" || len(key) > 128 {
			return "", errors.New("resource item ID required")
		}
		rows, ok := value.([]any)
		if !ok {
			return "", errors.New("resource rows unavailable")
		}
		matches := 0
		for _, row := range rows {
			object, ok := row.(map[string]any)
			if !ok {
				continue
			}
			if id, ok := object[resource.ItemKey]; ok && widgetResourceScalar(id) == key {
				value = object[resource.URLField]
				matches++
			}
		}
		if matches != 1 {
			return "", errors.New("resource item unavailable")
		}
	} else if req.Event != nil {
		return "", errors.New("unexpected item ID")
	}
	rawURL, ok := value.(string)
	if !ok || rawURL == "" {
		return "", errors.New("resource URL unavailable")
	}
	return rawURL, nil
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
	u, err := plugins.ValidateWidgetResourceURL(rawURL, resource.Origin)
	if err != nil {
		return nil, "", err
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	limit := resource.MaxBytes
	if limit <= 0 {
		limit = 4 << 20
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: tlsConfig, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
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
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("resource redirect limit exceeded")
		}
		_, err := plugins.ValidateWidgetResourceURL(next.URL.String(), resource.Origin)
		return err
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("Accept", strings.Join(resource.MIMETypes, ", "))
	response, err := client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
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
