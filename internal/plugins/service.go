package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type UserLookup interface {
	GetUserByID(ctx context.Context, id string) (*user.User, error)
}

type DeviceTokenLookup interface {
	ValidateBearer(ctx context.Context, rawToken string) (userID string, err error)
}

type StoreService struct {
	Store       Store
	Skills      SkillStore
	Connectors  tunnel.Store
	Hub         *tunnel.Hub
	Users       UserLookup
	SessionUser func(*http.Request) (*session.UserSessionData, error)
	IsAdmin     func(ctx context.Context, userID string) bool
	DeviceAuth  func(ctx context.Context, rawToken string) (string, error)
}

func (s StoreService) resolveActor(r *http.Request) (userID, username string, ok bool) {
	if authzHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authzHdr), "bearer ") && s.DeviceAuth != nil {
		tok := strings.TrimSpace(authzHdr[7:])
		if uid, err := s.DeviceAuth(r.Context(), tok); err == nil && uid != "" {
			uname := uid
			if s.Users != nil {
				if u, err := s.Users.GetUserByID(r.Context(), uid); err == nil && u != nil && u.Username != "" {
					uname = u.Username
				}
			}
			return uid, uname, true
		}
	}
	if s.SessionUser != nil {
		if ses, err := s.SessionUser(r); err == nil && ses != nil && ses.UserID != "" {
			uname := ses.UserID
			if s.Users != nil {
				if u, err := s.Users.GetUserByID(r.Context(), ses.UserID); err == nil && u != nil && u.Username != "" {
					uname = u.Username
				}
			}
			return ses.UserID, uname, true
		}
	}
	return "", "", false
}

func writePluginJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// HandleList serves GET /v1/plugins/store?q=&tag=&kind=&trust=&sort=popular|new
func (s StoreService) HandleList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.resolveActor(r); !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if view := q.Get("view"); view != "" {
		if view != "all" && view != "plugins" && view != "widgets" {
			writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid browse view"})
			return
		}
		offset, err := strconv.Atoi(q.Get("offset"))
		if q.Get("offset") == "" {
			offset = 0
			err = nil
		}
		if err != nil || offset < 0 || offset > 10000 {
			writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid browse offset"})
			return
		}
		entries, more, err := s.Store.Browse(r.Context(), StoreBrowseFilter{StoreListFilter: StoreListFilter{Query: q.Get("q"), Tag: q.Get("tag"), Capability: q.Get("capability"), Kind: q.Get("kind"), Trust: q.Get("trust"), Sort: q.Get("sort"), Limit: limit}, View: view, Offset: offset})
		if err != nil {
			writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_, tags, err := s.Store.List(r.Context(), StoreListFilter{Limit: 100})
		if err != nil {
			writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"entries": entries, "has_more": more, "offset": offset, "tags": tags})
		return
	}
	items, tags, err := s.Store.List(r.Context(), StoreListFilter{
		Query:      q.Get("q"),
		Tag:        q.Get("tag"),
		Capability: q.Get("capability"),
		Kind:       q.Get("kind"),
		Trust:      q.Get("trust"),
		Sort:       q.Get("sort"),
		Limit:      limit,
	})
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if items == nil {
		items = []StorePlugin{}
	}
	if tags == nil {
		tags = []TagCount{}
	}
	writePluginJSON(w, http.StatusOK, map[string]any{
		"plugins": items,
		"tags":    tags,
	})
}

// HandlePreview serves only validated, stored raster bytes. Publisher URLs are never loaded.
func (s StoreService) HandlePreview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.resolveActor(r); !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	mime, data, err := s.Store.PreviewImage(r.Context(), mux.Vars(r)["slug"])
	if errors.Is(err, ErrStoreNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": "preview unavailable"})
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

// HandleGet serves GET /v1/plugins/store/{slug} (includes full yaml_manifest for pre-install review).
func (s StoreService) HandleGet(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.resolveActor(r); !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	slug := strings.TrimSpace(mux.Vars(r)["slug"])
	p, err := s.Store.GetBySlug(r.Context(), slug)
	if errors.Is(err, ErrStoreNotFound) {
		writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writePluginJSON(w, http.StatusOK, p)
}

// HandleVerify serves POST /v1/plugins/store/verify.
// Runs pre-publish verification checks on a plugin/skill manifest and returns a structured pass/fail report.
func (s StoreService) HandleVerify(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.resolveActor(r); !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	var req struct {
		Slug              string                    `json:"slug"`
		Description       string                    `json:"description"`
		YAMLManifest      string                    `json:"yaml_manifest"`
		Summary           string                    `json:"summary"`
		PreviewImage      string                    `json:"preview_image"`
		WidgetPreviews    map[string]map[string]any `json:"widget_previews"`
		WidgetPackages    map[string]string         `json:"widget_packages"`
		DependencyBundles []StoreDependencyBundle   `json:"dependency_bundles"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	report := VerifyManifest(req.Slug, req.Description, req.YAMLManifest)
	if parsed, err := ParseYAML(req.YAMLManifest); err == nil {
		_, packageErr := ValidateWidgetPackageAssets(parsed, req.WidgetPackages)
		packageCheck := VerifyCheck{Name: "Widget package", Passed: packageErr == nil, Message: "Pinned widget package assets are valid"}
		if packageErr != nil {
			packageCheck.Message = packageErr.Error()
			report.OK = false
		}
		report.Checks = append(report.Checks, packageCheck)
		if len(req.DependencyBundles) > 0 {
			dependencyErr := ValidateStoreDependencyBundles(parsed, req.YAMLManifest, req.DependencyBundles)
			dependencyCheck := VerifyCheck{Name: "Dependency bundles", Passed: dependencyErr == nil, Message: "Pinned dependency graph is valid"}
			if dependencyErr != nil {
				dependencyCheck.Message = dependencyErr.Error()
				report.OK = false
			}
			report.Checks = append(report.Checks, dependencyCheck)
		}
		_, _, err = ValidateStorePreview(parsed, req.Summary, req.PreviewImage, req.WidgetPreviews)
		check := VerifyCheck{Name: "Store previews", Passed: err == nil, Message: "Preview metadata is valid"}
		if err != nil {
			check.Message = err.Error()
			report.OK = false
		}
		report.Checks = append(report.Checks, check)
	}
	writePluginJSON(w, http.StatusOK, report)
}

// HandlePublish serves POST /v1/plugins/store.
func (s StoreService) HandlePublish(w http.ResponseWriter, r *http.Request) {
	userID, username, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	var req struct {
		Slug              string                    `json:"slug"`
		Name              string                    `json:"name"`
		Description       string                    `json:"description"`
		Tags              []string                  `json:"tags"`
		YAMLManifest      string                    `json:"yaml_manifest"`
		TrustTier         string                    `json:"trust_tier"`
		VerifiedSHA256    string                    `json:"verified_sha256"`
		Summary           string                    `json:"summary"`
		PreviewImage      string                    `json:"preview_image"`
		WidgetPreviews    map[string]map[string]any `json:"widget_previews"`
		WidgetPackages    map[string]string         `json:"widget_packages"`
		DependencyBundles []StoreDependencyBundle   `json:"dependency_bundles"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	report := VerifyManifest(req.Slug, req.Description, req.YAMLManifest)
	if !report.OK {
		var failed []string
		for _, c := range report.Checks {
			if !c.Passed {
				failed = append(failed, c.Name+": "+c.Message)
			}
		}
		writePluginJSON(w, http.StatusBadRequest, map[string]any{
			"error":  "verification failed: " + strings.Join(failed, "; "),
			"report": report,
		})
		return
	}
	if req.VerifiedSHA256 != "" && !strings.EqualFold(strings.TrimSpace(req.VerifiedSHA256), report.ManifestSHA256) {
		writePluginJSON(w, http.StatusConflict, map[string]string{
			"error": "manifest changed after verification; please re-verify before publishing",
		})
		return
	}
	parsed, err := ParseYAML(req.YAMLManifest)
	if err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	packageAssets, err := ValidateWidgetPackageAssets(parsed, req.WidgetPackages)
	if err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(req.DependencyBundles) > 0 {
		if err := ValidateStoreDependencyBundles(parsed, req.YAMLManifest, req.DependencyBundles); err != nil {
			writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	mime, imageData, err := ValidateStorePreview(parsed, req.Summary, req.PreviewImage, req.WidgetPreviews)
	if err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	trust := TrustCommunity
	if s.IsAdmin != nil && s.IsAdmin(r.Context(), userID) {
		if req.TrustTier == TrustOfficial || req.TrustTier == TrustVerified {
			trust = req.TrustTier
		}
	}
	published, err := s.Store.Publish(r.Context(), req.Slug, req.Name, req.Description, req.Tags, req.YAMLManifest, userID, username, trust)
	if err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.Store.SaveWidgetPackages(r.Context(), published.ID, packageAssets); err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save widget package"})
		return
	}
	if err := s.Store.SaveDependencyBundles(r.Context(), published.ID, req.DependencyBundles); err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save dependency bundles"})
		return
	}
	if err := s.Store.SavePreview(r.Context(), published.ID, req.Summary, mime, imageData, req.WidgetPreviews); err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save preview"})
		return
	}
	published, err = s.Store.GetBySlug(r.Context(), published.Slug)
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not read published plugin"})
		return
	}
	writePluginJSON(w, http.StatusCreated, published)
}

// HandleInstall serves POST /v1/plugins/store/{slug}/install.
func (s StoreService) HandleInstall(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	slug := strings.TrimSpace(mux.Vars(r)["slug"])
	p, err := s.Store.RecordInstall(r.Context(), slug, userID)
	if errors.Is(err, ErrStoreNotFound) {
		writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// If this store item is a server-side skill, install/enable it directly in
	// the user's account without requiring a local connector.
	if strings.EqualFold(p.Kind, "skill") && s.Skills.DB != nil {
		if parsed, perr := ParseYAML(p.YAMLManifest); perr == nil && strings.TrimSpace(parsed.Instructions) != "" {
			_, _ = s.Skills.Upsert(r.Context(), UserSkill{
				UserID:       userID,
				Slug:         p.Slug,
				Name:         p.Name,
				Description:  p.Description,
				Instructions: parsed.Instructions,
				Source:       "store",
				Enabled:      true,
			})
		}
	}
	writePluginJSON(w, http.StatusOK, p)
}

// HandleDelete serves DELETE /v1/plugins/store/{slug}.
func (s StoreService) HandleDelete(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.resolveActor(r)
	if !ok {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	slug := strings.TrimSpace(mux.Vars(r)["slug"])
	isAdmin := s.IsAdmin != nil && s.IsAdmin(r.Context(), userID)
	if err := s.Store.Delete(r.Context(), slug, userID, isAdmin); err != nil {
		if errors.Is(err, ErrStoreNotFound) {
			writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
			return
		}
		writePluginJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	writePluginJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": slug})
}

// HandleValidateRemoteYAML serves POST /v1/connectors/{connectorId}/configs/validate.
// Strictly owner-only browser session dry-run validator for plugin and device config YAML.
func (s StoreService) HandleValidateRemoteYAML(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "browser session required"})
		return
	}
	if s.SessionUser == nil || s.Connectors.DB == nil {
		writePluginJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "validation unavailable"})
		return
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	rec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	if rec.OwnerUserID != ses.UserID {
		writePluginJSON(w, http.StatusForbidden, map[string]string{"error": "only the connector owner can validate configs for this device"})
		return
	}
	var req struct {
		Kind         string `json:"kind"` // plugin | web | files | opencode
		ID           string `json:"id"`
		YAMLManifest string `json:"yaml_manifest"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	res := ValidateRemoteYAML(req.Kind, req.ID, req.YAMLManifest)
	writePluginJSON(w, http.StatusOK, res)
}

// HandleRemoteManage serves POST /v1/connectors/{connectorId}/plugins/manage.
// Strictly owner-only (browser session required) and only succeeds if the target
// connector opted in via `lma connect --allow-remote-plugin-install`.
func (s StoreService) HandleRemoteManage(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "browser session required"})
		return
	}
	if s.SessionUser == nil || s.Hub == nil || s.Connectors.DB == nil {
		writePluginJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "remote plugin management unavailable"})
		return
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writePluginJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}

	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	rec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	// Strictly owner-only: friends/shared recipients can NEVER manage owner plugins.
	if rec.OwnerUserID != ses.UserID {
		writePluginJSON(w, http.StatusForbidden, map[string]string{"error": "only the connector owner can manage plugins on this device"})
		return
	}

	var req struct {
		Action             string `json:"action"` // install | enable | disable | uninstall | get_plugin | save_plugin | get_config | save_config
		Slug               string `json:"slug"`
		PluginID           string `json:"plugin_id"`
		ConfigKind         string `json:"config_kind"` // web | files | opencode
		YAMLManifest       string `json:"yaml_manifest"`
		ApprovedLockSHA256 string `json:"approved_lock_sha256"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	wireReq := RemoteManageRequest{
		Action:             action,
		ID:                 strings.TrimSpace(req.PluginID),
		ConfigKind:         strings.ToLower(strings.TrimSpace(req.ConfigKind)),
		YAMLManifest:       req.YAMLManifest,
		ApprovedLockSHA256: strings.TrimSpace(req.ApprovedLockSHA256),
	}
	if wireReq.ID == "" {
		wireReq.ID = strings.TrimSpace(req.Slug)
	}

	// Pre-validate YAML strictly on the API server before sending any write over the tunnel.
	if action == "save_plugin" {
		val := ValidateRemoteYAML("plugin", wireReq.ID, req.YAMLManifest)
		if !val.OK {
			writePluginJSON(w, http.StatusBadRequest, map[string]any{
				"error":      strings.Join(val.Errors, "; "),
				"validation": val,
			})
			return
		}
	} else if action == "save_config" {
		val := ValidateRemoteYAML(wireReq.ConfigKind, "", req.YAMLManifest)
		if !val.OK {
			writePluginJSON(w, http.StatusBadRequest, map[string]any{
				"error":      strings.Join(val.Errors, "; "),
				"validation": val,
			})
			return
		}
	}

	var storeItem StorePlugin
	if action == "install" || action == "preview_install" {
		sp, err := s.Store.GetBySlug(r.Context(), req.Slug)
		if err != nil {
			writePluginJSON(w, http.StatusNotFound, map[string]string{"error": "store plugin not found"})
			return
		}
		storeItem = sp
		wireReq.ID = sp.Slug
		wireReq.YAMLManifest = sp.YAMLManifest
		wireReq.ExpectedSHA256 = sp.ManifestSHA256
		wireReq.WidgetPackages = sp.WidgetPackages
		wireReq.Origin = "store:" + sp.Slug
		wireReq.Trust = sp.TrustTier
		if parsed, err := ParseYAML(sp.YAMLManifest); err == nil && parsed.ComponentContractVersion == 1 {
			if len(sp.DependencyBundles) > 0 {
				if err := ValidateStoreDependencyBundles(parsed, sp.YAMLManifest, sp.DependencyBundles); err != nil {
					writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
					return
				}
				for _, dependency := range sp.DependencyBundles {
					wireReq.ComponentBundles = append(wireReq.ComponentBundles, RemoteComponentBundle{YAMLManifest: dependency.YAMLManifest, ManifestSHA256: dependency.ManifestSHA256, WidgetPackages: dependency.WidgetPackages, Origin: "store:" + sp.Slug, Trust: sp.TrustTier})
				}
			} else {
				wireReq.ComponentBundles, err = s.Store.ComponentDependencyBundles(r.Context(), parsed)
			}
			if err != nil {
				writePluginJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
	}

	wireBody, err := json.Marshal(wireReq)
	if err != nil {
		writePluginJSON(w, http.StatusInternalServerError, map[string]string{"error": "encode request failed"})
		return
	}

	var respBuf bytes.Buffer
	var hdrErrCode, hdrErrMsg string
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: ses.UserID}
	routeErr := s.Hub.RouteStream(r.Context(), tunnel.RouteRequest{
		ConnectorID: connID,
		Actor:       actor,
		Action:      authz.MCPCall,
		StreamType:  tunnel.StreamPluginManage,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "plugins",
			TargetID:    wireReq.ID,
			Method:      action,
			ContentType: "application/json",
		},
		Body: wireBody,
	}, func(hdr tunnel.StreamEnvelope) error {
		hdrErrCode = hdr.ErrorCode
		hdrErrMsg = hdr.ErrorMessage
		return nil
	}, func(chunk []byte) error {
		if respBuf.Len()+len(chunk) <= 256<<10 {
			respBuf.Write(chunk)
		}
		return nil
	})
	if routeErr != nil {
		if tunnel.IsCode(routeErr, tunnel.ErrCodeForbidden) {
			writePluginJSON(w, http.StatusForbidden, map[string]string{"error": routeErr.Error()})
			return
		}
		if tunnel.IsCode(routeErr, tunnel.ErrCodeConnectorOffline) {
			writePluginJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector is offline"})
			return
		}
		writePluginJSON(w, http.StatusBadGateway, map[string]string{"error": routeErr.Error()})
		return
	}
	if hdrErrCode != "" {
		status := http.StatusBadGateway
		if hdrErrCode == tunnel.ErrCodeForbidden {
			status = http.StatusForbidden
		}
		writePluginJSON(w, status, map[string]string{"error": hdrErrMsg, "code": hdrErrCode})
		return
	}

	var manageResp RemoteManageResponse
	_ = json.Unmarshal(respBuf.Bytes(), &manageResp)

	if action == "install" && storeItem.Slug != "" {
		if updated, err := s.Store.RecordInstall(r.Context(), storeItem.Slug, ses.UserID); err == nil {
			storeItem = updated
		}
	}

	writePluginJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"action":            action,
		"plugin_id":         manageResp.PluginID,
		"config_kind":       manageResp.ConfigKind,
		"config_name":       manageResp.ConfigName,
		"yaml_manifest":     manageResp.YAMLManifest,
		"installed":         manageResp.Installed,
		"install_count":     storeItem.InstallCount,
		"component_preview": manageResp.ComponentPreview,
		"component_lock":    manageResp.ComponentLock,
	})
}
