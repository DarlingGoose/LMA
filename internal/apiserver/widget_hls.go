package apiserver

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

const hlsPlaylistLimit = 512 << 10
const hlsSegmentLimit = 32 << 20
const hlsKeyLimit = 16 << 10

var hlsURIAttribute = regexp.MustCompile(`URI="([^"]+)"`)

type hlsToken struct {
	Target   string `json:"target"`
	Source   string `json:"source"`
	Owner    string `json:"owner"`
	Resource string `json:"resource"`
	Path     string `json:"path"`
	Expires  int64  `json:"expires"`
}

func (s *widgetRuntime) hlsCipher() (cipher.AEAD, error) {
	if len(s.hlsKey) < 32 {
		return nil, errors.New("HLS signing key unavailable")
	}
	key := sha256.Sum256(append([]byte("lma-widget-hls-v1\x00"), s.hlsKey...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *widgetRuntime) sealHLSURL(info hlsToken) (string, error) {
	aead, err := s.hlsCipher()
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, nil)), nil
}

func (s *widgetRuntime) openHLSURL(raw string) (hlsToken, error) {
	var info hlsToken
	if len(raw) > 8192 {
		return info, errors.New("HLS token too long")
	}
	aead, err := s.hlsCipher()
	if err != nil {
		return info, err
	}
	encoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(encoded) < aead.NonceSize()+aead.Overhead() {
		return info, errors.New("invalid HLS token")
	}
	plain, err := aead.Open(nil, encoded[:aead.NonceSize()], encoded[aead.NonceSize():], nil)
	if err != nil || json.Unmarshal(plain, &info) != nil {
		return info, errors.New("invalid HLS token")
	}
	if info.Expires < time.Now().Unix() || info.Expires > time.Now().Add(10*time.Minute).Unix() {
		return info, errors.New("expired HLS token")
	}
	return info, nil
}

func (s *widgetRuntime) rewriteHLSPlaylist(data []byte, playlistURL string, resource plugins.WidgetResource, owner, endpoint string, baseQuery url.Values) ([]byte, error) {
	if len(data) == 0 || len(data) > hlsPlaylistLimit || !utf8.Valid(data) || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("#EXTM3U")) {
		return nil, errors.New("invalid HLS playlist")
	}
	base, err := url.Parse(playlistURL)
	if err != nil {
		return nil, err
	}
	rewrite := func(raw string) (string, error) {
		if len(raw) == 0 || len(raw) > 2048 || strings.ContainsAny(raw, "{}\r\n") {
			return "", errors.New("invalid HLS reference")
		}
		resolved, err := base.Parse(raw)
		if err != nil || resolved == nil {
			return "", errors.New("invalid HLS reference")
		}
		if _, err := plugins.ValidateWidgetResourceURL(resolved.String(), resource.Origin); err != nil {
			return "", err
		}
		token, err := s.sealHLSURL(hlsToken{Target: resolved.String(), Source: baseQuery.Get("source"), Owner: owner, Resource: resource.ID, Path: endpoint, Expires: time.Now().Add(10 * time.Minute).Unix()})
		if err != nil {
			return "", err
		}
		q := url.Values{}
		q.Set("revision", baseQuery.Get("revision"))
		if itemID := baseQuery.Get("item_id"); itemID != "" {
			q.Set("item_id", itemID)
		}
		q.Set("token", token)
		return endpoint + "?" + q.Encode(), nil
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i, line := range lines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			var replacementErr error
			lines[i] = hlsURIAttribute.ReplaceAllStringFunc(line, func(attribute string) string {
				if replacementErr != nil {
					return attribute
				}
				uri := strings.TrimSuffix(strings.TrimPrefix(attribute, `URI="`), `"`)
				var target string
				target, replacementErr = rewrite(uri)
				return `URI="` + target + `"`
			})
			if replacementErr != nil {
				return nil, replacementErr
			}
			continue
		}
		var err error
		lines[i], err = rewrite(strings.TrimSpace(line))
		if err != nil {
			return nil, err
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func hlsAssetType(target string) (string, int, bool) {
	u, err := url.Parse(target)
	if err != nil {
		return "", 0, false
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".m3u8":
		return "playlist", hlsPlaylistLimit, true
	case ".ts":
		return "video/mp2t", hlsSegmentLimit, true
	case ".m4s":
		return "video/iso.segment", hlsSegmentLimit, true
	case ".mp4":
		return "video/mp4", hlsSegmentLimit, true
	case ".aac":
		return "audio/aac", hlsSegmentLimit, true
	case ".vtt":
		return "text/vtt", hlsPlaylistLimit, true
	case ".key":
		return "application/octet-stream", hlsKeyLimit, true
	default:
		return "", 0, false
	}
}

// HandleHLSStream resolves the source on every playlist and segment request.
// Child references are opaque, short-lived, owner-bound URLs produced by the
// server while rewriting a validated same-origin playlist.
func (s *widgetRuntime) HandleHLSStream(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 || len(r.URL.Query().Get("item_id")) > 128 {
		widgetError(w, http.StatusBadRequest, "invalid HLS request")
		return
	}
	req := widgetRequest{Revision: revision}
	if itemID := r.URL.Query().Get("item_id"); itemID != "" {
		req.Event = itemID
	}
	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if len(definition.Parameters) != 0 {
		widgetError(w, http.StatusBadRequest, "HLS source requires a parameter-free widget")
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
	if resource == nil || !widgetHLSResource(*resource) {
		widgetError(w, http.StatusNotFound, "HLS resource unavailable")
		return
	}
	if resource.Resolver != nil {
		widgetError(w, http.StatusForbidden, "playback session required")
		return
	}
	for _, source := range definition.Sources {
		if source.ID == resource.Source && (len(source.Arguments) != 0 || source.When != "") {
			widgetError(w, http.StatusBadRequest, "HLS source must be parameter-free")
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
			s.mcp.OnAudit(r.Context(), session.UserID, "widget.resource.read", string(authz.UserScope), session.UserID, outcome, map[string]any{"connector_id": connectorID, "plugin_id": mux.Vars(r)["pluginId"], "widget_id": definition.ID, "revision": revision, "resource_id": resource.ID})
		}
	}()
	sourceURL, err := s.resolveWidgetResourceURL(r, req, *resource)
	if err != nil {
		widgetError(w, http.StatusNotFound, "HLS source unavailable")
		return
	}
	if _, err := plugins.ValidateWidgetResourceURL(sourceURL, resource.Origin); err != nil {
		widgetError(w, http.StatusBadRequest, "HLS source URL not approved")
		return
	}
	target := sourceURL
	if rawToken := r.URL.Query().Get("token"); rawToken != "" {
		info, err := s.openHLSURL(rawToken)
		if err != nil || info.Source != sourceURL || info.Owner != session.UserID || info.Resource != resource.ID || info.Path != r.URL.Path {
			widgetError(w, http.StatusForbidden, "HLS reference expired or invalid")
			return
		}
		target = info.Target
	} else if strings.Contains(r.URL.RawQuery, "token=") {
		widgetError(w, http.StatusForbidden, "invalid HLS reference")
		return
	}
	if _, err := plugins.ValidateWidgetResourceURL(target, resource.Origin); err != nil {
		widgetError(w, http.StatusForbidden, "HLS reference not approved")
		return
	}
	assetType, limit, ok := hlsAssetType(target)
	if !ok || (r.URL.Query().Get("token") == "" && assetType != "playlist") {
		widgetError(w, http.StatusBadRequest, "unsupported HLS asset")
		return
	}
	if assetType == "playlist" && resource.MaxBytes > 0 && resource.MaxBytes < limit {
		limit = resource.MaxBytes
	}
	rangeHeader := r.Header.Get("Range")
	if rangeHeader != "" && (assetType == "playlist" || !widgetVideoRange.MatchString(rangeHeader)) {
		widgetError(w, http.StatusBadRequest, "invalid HLS range")
		return
	}
	requestResource := *resource
	requestResource.MIMETypes = []string{"*/*"}
	response, closeTransport, err := openWidgetResource(r.Context(), requestResource, target, rangeHeader, nil, nil, nil)
	if err != nil {
		widgetError(w, http.StatusBadGateway, "HLS fetch failed")
		return
	}
	defer closeTransport()
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && !(rangeHeader != "" && response.StatusCode == http.StatusPartialContent) {
		widgetError(w, http.StatusBadGateway, "HLS asset unavailable")
		return
	}
	declared, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || !hlsMIMEAllowed(assetType, declared) {
		widgetError(w, http.StatusBadGateway, "HLS content type unavailable")
		return
	}
	if response.ContentLength > int64(limit) || (assetType != "playlist" && response.ContentLength < 0) {
		widgetError(w, http.StatusBadGateway, "HLS asset exceeds size limit")
		return
	}
	if assetType == "playlist" {
		body, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
		if err != nil || len(body) > limit {
			widgetError(w, http.StatusBadGateway, "HLS playlist unavailable")
			return
		}
		query := url.Values{"revision": {strconv.Itoa(revision)}, "source": {sourceURL}}
		if itemID := r.URL.Query().Get("item_id"); itemID != "" {
			query.Set("item_id", itemID)
		}
		rewritten, err := s.rewriteHLSPlaylist(body, target, *resource, session.UserID, r.URL.Path, query)
		if err != nil {
			widgetError(w, http.StatusBadGateway, "HLS playlist contains an unsupported reference")
			return
		}
		outcome = "allowed"
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		writeWidgetResource(w, "application/vnd.apple.mpegurl", rewritten)
		return
	}
	if response.StatusCode == http.StatusPartialContent {
		parts := widgetVideoContentRange.FindStringSubmatch(response.Header.Get("Content-Range"))
		if parts == nil {
			widgetError(w, http.StatusBadGateway, "invalid HLS range response")
			return
		}
		start, _ := strconv.ParseInt(parts[1], 10, 64)
		end, _ := strconv.ParseInt(parts[2], 10, 64)
		total, _ := strconv.ParseInt(parts[3], 10, 64)
		if total < 1 || total > int64(limit) || start > end || end >= total || end-start+1 != response.ContentLength {
			widgetError(w, http.StatusBadGateway, "invalid HLS range response")
			return
		}
		w.Header().Set("Content-Range", response.Header.Get("Content-Range"))
	}
	w.Header().Set("Content-Type", declared)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(response.ContentLength, 10))
	w.WriteHeader(response.StatusCode)
	n, err := io.Copy(w, io.LimitReader(response.Body, int64(limit)+1))
	if err == nil && n == response.ContentLength {
		outcome = "allowed"
	}
}

func hlsMIMEAllowed(assetType, declared string) bool {
	switch assetType {
	case "playlist":
		return declared == "application/vnd.apple.mpegurl" || declared == "application/x-mpegurl"
	case "video/mp2t":
		return declared == "video/mp2t"
	case "video/iso.segment":
		return declared == "video/iso.segment" || declared == "video/mp4"
	case "video/mp4":
		return declared == "video/mp4" || declared == "audio/mp4"
	case "audio/aac":
		return declared == "audio/aac"
	case "text/vtt":
		return declared == "text/vtt"
	case "application/octet-stream":
		return declared == "application/octet-stream"
	default:
		return false
	}
}
