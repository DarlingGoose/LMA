package files

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

type Service struct {
	DB              *sql.DB
	Connectors      tunnel.Store
	Hub             *tunnel.Hub
	Policy          authz.Policy
	FileShares      *FileShareStore
	ShareUsers      FileShareUserLookup
	ShareWorkspaces FileShareWorkspaceLookup
	SessionUser     func(r *http.Request) (*session.UserSessionData, error)
}

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (authz.Principal, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return authz.Principal{}, false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return authz.Principal{}, false
	}
	return authz.Principal{Kind: authz.BrowserPrincipal, UserID: u.UserID}, true
}

func (s Service) requireActor(w http.ResponseWriter, r *http.Request, action authz.Action) (authz.Principal, string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return authz.Principal{}, "", false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return authz.Principal{}, "", false
	}
	connID := mux.Vars(r)["connectorId"]
	rec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		http.Error(w, "connector not found", http.StatusNotFound)
		return authz.Principal{}, "", false
	}
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: u.UserID}
	if err := s.Policy.Check(r.Context(), actor, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     rec.OwnerUserID,
		ConnectorID: rec.ID,
	}, action); err != nil {
		// Allow non-owners only for read/write when they hold an active file location share on this connector.
		// Path-prefix containment is strictly enforced inside invokeFileOp.
		if s.FileShares != nil && (action == authz.FilesRead || action == authz.FilesWrite) {
			_, shares := s.FileShares.CheckAccess(r.Context(), u.UserID, rec.ID, ".", action == authz.FilesWrite)
			if len(shares) > 0 {
				return actor, connID, true
			}
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return authz.Principal{}, "", false
	}
	return actor, connID, true
}

func (s Service) invokeFileOp(ctx context.Context, actor authz.Principal, action authz.Action, connID string, env FileStreamEnvelope, uploadReader io.Reader) (FileStreamResponse, []byte, error) {
	routeActor := actor
	if s.Connectors.DB != nil {
		if rec, cerr := s.Connectors.GetConnector(ctx, connID); cerr == nil && rec.OwnerUserID != "" && rec.OwnerUserID != actor.UserID {
			if s.FileShares == nil || (action != authz.FilesRead && action != authz.FilesWrite) {
				return FileStreamResponse{}, nil, ErrPermissionDenied
			}
			needWrite := action == authz.FilesWrite
			allowed, matching := s.FileShares.CheckAccess(ctx, actor.UserID, connID, env.Path, needWrite)
			if !allowed {
				// If a shared user lists the root of a shared connector, return only their shared prefix entries.
				if env.Op == "list" && (strings.TrimSpace(env.Path) == "" || strings.TrimSpace(env.Path) == ".") && len(matching) > 0 {
					var synth []FileEntry
					seenPrefix := make(map[string]bool)
					for _, sh := range matching {
						if seenPrefix[sh.PathPrefix] {
							continue
						}
						seenPrefix[sh.PathPrefix] = true
						synth = append(synth, FileEntry{
							ID:    fileIDForRel(sh.PathPrefix),
							Name:  sh.PathPrefix,
							Path:  sh.PathPrefix,
							IsDir: true,
						})
					}
					return FileStreamResponse{OK: true, Entries: synth, Total: len(synth)}, nil, nil
				}
				return FileStreamResponse{}, nil, ErrPermissionDenied
			}
			// Route through tunnel under connector owner after path-prefix share check succeeded,
			// keeping env.Actor.UserID as the actual shared user for local audit logs.
			routeActor = authz.Principal{Kind: authz.BrowserPrincipal, UserID: rec.OwnerUserID}
		}
	}

	var rawUpload []byte
	if uploadReader != nil {
		var err error
		rawUpload, err = io.ReadAll(uploadReader)
		if err != nil {
			return FileStreamResponse{}, nil, err
		}
	}
	framedReq, err := EncodeFramedPayload(env, rawUpload)
	if err != nil {
		return FileStreamResponse{}, nil, err
	}

	var respBuf bytes.Buffer
	var hdrErrCode, hdrErrMsg string
	routeErr := s.Hub.RouteStream(
		ctx,
		tunnel.RouteRequest{
			ConnectorID: connID,
			StreamType:  tunnel.StreamFile,
			Actor:       routeActor,
			Action:      action,
			Body:        framedReq,
		},
		func(hdr tunnel.StreamEnvelope) error {
			hdrErrCode = hdr.ErrorCode
			hdrErrMsg = hdr.ErrorMessage
			return nil
		},
		func(chunk []byte) error {
			respBuf.Write(chunk)
			return nil
		},
	)
	if routeErr != nil {
		return FileStreamResponse{}, nil, routeErr
	}
	var resp FileStreamResponse
	payload, decErr := DecodeFramedPayload(respBuf.Bytes(), &resp)
	if decErr != nil {
		if hdrErrCode != "" {
			return FileStreamResponse{OK: false, ErrorCode: hdrErrCode, Error: hdrErrMsg}, nil, nil
		}
		return FileStreamResponse{}, nil, decErr
	}
	return resp, payload, nil
}

// ListFilesForTool allows the chat engine to list authorized files in a connected
// sandboxed directory through StreamFile (0x05).
func (s Service) ListFilesForTool(ctx context.Context, actor authz.Principal, connID, relPath, search string, limit int, convID string) ([]FileEntry, int, error) {
	if relPath != "" {
		if _, err := SanitizeRelPath(relPath); err != nil {
			return nil, 0, err
		}
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	resp, _, err := s.invokeFileOp(ctx, actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:     "list",
		Path:   relPath,
		Search: search,
		Limit:  limit,
		Actor: ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    connID,
			ConversationID: convID,
			ToolName:       "lma_files__list",
		},
	}, nil)
	if err != nil {
		return nil, 0, err
	}
	if !resp.OK {
		return nil, 0, errors.New(resp.Error)
	}
	return resp.Entries, resp.Total, nil
}

// WriteFileForTool allows the chat engine to write a bounded text file into an
// authorized sandboxed directory (when AllowWrite is enabled in files.yaml).
func (s Service) WriteFileForTool(ctx context.Context, actor authz.Principal, connID, relPath, content, convID string) (FileEntry, error) {
	return s.WriteBytesForTool(ctx, actor, connID, relPath, []byte(content), convID, "lma_files__write")
}

// WriteBytesForTool allows the chat engine to write bounded binary bytes (such as
// a downloaded image) into an authorized writable sandboxed directory.
func (s Service) WriteBytesForTool(ctx context.Context, actor authz.Principal, connID, relPath string, raw []byte, convID, toolName string) (FileEntry, error) {
	if _, err := SanitizeRelPath(relPath); err != nil {
		return FileEntry{}, err
	}
	if strings.TrimSpace(toolName) == "" {
		toolName = "lma_files__write"
	}
	resp, _, err := s.invokeFileOp(ctx, actor, authz.FilesWrite, connID, FileStreamEnvelope{
		Op:           "upload",
		Path:         relPath,
		DeclaredSize: int64(len(raw)),
		Actor: ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    connID,
			ConversationID: convID,
			ToolName:       toolName,
		},
	}, bytes.NewReader(raw))
	if err != nil {
		return FileEntry{}, err
	}
	if !resp.OK || resp.Entry == nil {
		return FileEntry{}, errors.New(resp.Error)
	}
	return *resp.Entry, nil
}

// ReadFileForTool allows the chat engine to read an authorized file through StreamFile (0x05).
func (s Service) ReadFileForTool(ctx context.Context, actor authz.Principal, connID, relPath, convID string, maxBytes int64) ([]byte, FileEntry, bool, error) {
	if _, err := SanitizeRelPath(relPath); err != nil {
		return nil, FileEntry{}, false, err
	}
	resp, payload, err := s.invokeFileOp(ctx, actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:       "read",
		Path:     relPath,
		MaxBytes: maxBytes,
		Actor: ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    connID,
			ConversationID: convID,
			ToolName:       "lma_files__read",
		},
	}, nil)
	if err != nil {
		return nil, FileEntry{}, false, err
	}
	if !resp.OK || resp.Entry == nil {
		return nil, FileEntry{}, false, errors.New(resp.Error)
	}
	return payload, *resp.Entry, resp.Truncated, nil
}

// SearchFilesForTool searches inside text files in a sandboxed directory through StreamFile (0x05).
func (s Service) SearchFilesForTool(ctx context.Context, actor authz.Principal, connID string, opts SearchOptions, convID string) (SearchResult, error) {
	if opts.Dir != "" {
		if _, err := SanitizeRelPath(opts.Dir); err != nil {
			return SearchResult{}, err
		}
	}
	if opts.MaxMatches <= 0 || opts.MaxMatches > maxSearchLimits {
		opts.MaxMatches = defaultSearchLimits
	}
	resp, _, err := s.invokeFileOp(ctx, actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:            "search",
		Path:          opts.Dir,
		Search:        opts.Query,
		Regex:         opts.Regex,
		CaseSensitive: opts.CaseSensitive,
		Ext:           opts.Ext,
		Recursive:     opts.Recursive,
		Limit:         opts.MaxMatches,
		Actor: ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    connID,
			ConversationID: convID,
			ToolName:       "lma_files__search",
		},
	}, nil)
	if err != nil {
		return SearchResult{}, err
	}
	if !resp.OK || resp.SearchResult == nil {
		return SearchResult{}, errors.New(resp.Error)
	}
	return *resp.SearchResult, nil
}

// StatFileForTool retrieves metadata and sizes for a file or directory through StreamFile (0x05).
func (s Service) StatFileForTool(ctx context.Context, actor authz.Principal, connID, relPath, convID string) (FileStat, error) {
	if relPath != "" {
		if _, err := SanitizeRelPath(relPath); err != nil {
			return FileStat{}, err
		}
	}
	resp, _, err := s.invokeFileOp(ctx, actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:   "stat",
		Path: relPath,
		Actor: ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    connID,
			ConversationID: convID,
			ToolName:       "lma_files__stat",
		},
	}, nil)
	if err != nil {
		return FileStat{}, err
	}
	if !resp.OK || resp.Stat == nil {
		return FileStat{}, errors.New(resp.Error)
	}
	return *resp.Stat, nil
}

func writeHTTPJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStreamErr(w http.ResponseWriter, resp FileStreamResponse, err error) {
	if err != nil {
		if tunnel.IsCode(err, tunnel.ErrCodeConnectorOffline) {
			writeHTTPJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "file connector is offline"})
			return
		}
		if tunnel.IsCode(err, tunnel.ErrCodeForbidden) {
			writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return
		}
		writeHTTPJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	status := http.StatusBadRequest
	switch resp.ErrorCode {
	case tunnel.ErrCodeForbidden:
		status = http.StatusForbidden
	case "quota_exceeded":
		status = http.StatusRequestEntityTooLarge
	case tunnel.ErrCodeNotFound:
		status = http.StatusNotFound
	}
	writeHTTPJSON(w, status, map[string]string{"error": resp.Error, "code": resp.ErrorCode})
}

// HandleList serves GET /v1/connectors/{connectorId}/files.
func (s Service) HandleList(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesRead)
	if !ok {
		return
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	relPath := q.Get("path")
	if relPath != "" {
		if _, err := SanitizeRelPath(relPath); err != nil {
			writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return
		}
	}
	resp, _, err := s.invokeFileOp(r.Context(), actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:     "list",
		Path:   relPath,
		Search: q.Get("search"),
		SortBy: q.Get("sort"),
		Offset: offset,
		Limit:  limit,
		Actor:  ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, nil)
	if err != nil || !resp.OK {
		writeStreamErr(w, resp, err)
		return
	}
	entries := resp.Entries
	if entries == nil {
		entries = []FileEntry{}
	}
	writeHTTPJSON(w, http.StatusOK, map[string]any{"entries": entries, "total": resp.Total})
}

// HandleQuota serves GET /v1/connectors/{connectorId}/files/quota.
func (s Service) HandleQuota(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesRead)
	if !ok {
		return
	}
	resp, _, err := s.invokeFileOp(r.Context(), actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:    "quota",
		Actor: ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, nil)
	if err != nil || !resp.OK {
		writeStreamErr(w, resp, err)
		return
	}
	writeHTTPJSON(w, http.StatusOK, resp.Quota)
}

// HandleAudit serves GET /v1/connectors/{connectorId}/files/audit.
func (s Service) HandleAudit(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesAudit)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	resp, _, err := s.invokeFileOp(r.Context(), actor, authz.FilesAudit, connID, FileStreamEnvelope{
		Op:     "audit",
		Search: r.URL.Query().Get("search"),
		Limit:  limit,
		Actor:  ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, nil)
	if err != nil || !resp.OK {
		writeStreamErr(w, resp, err)
		return
	}
	writeHTTPJSON(w, http.StatusOK, map[string]any{"entries": resp.Audit})
}

// HandleDownload serves GET /v1/connectors/{connectorId}/files/download?path=...&preview=1.
func (s Service) HandleDownload(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesRead)
	if !ok {
		return
	}
	relPath := r.URL.Query().Get("path")
	if _, err := SanitizeRelPath(relPath); err != nil {
		writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	var maxBytes int64
	if r.URL.Query().Get("preview") == "1" {
		maxBytes = DefaultMaxPreview
	}
	resp, payload, err := s.invokeFileOp(r.Context(), actor, authz.FilesRead, connID, FileStreamEnvelope{
		Op:       "read",
		Path:     relPath,
		MaxBytes: maxBytes,
		Actor:    ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, nil)
	if err != nil || !resp.OK || resp.Entry == nil {
		writeStreamErr(w, resp, err)
		return
	}
	ct := resp.Entry.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	// Never serve raw HTML or SVG executable on the LMA origin; clients render them
	// strictly inside a null-origin sandboxed srcdoc iframe.
	if ct == "text/html" || ct == "image/svg+xml" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "sandbox")
		if r.URL.Query().Get("preview") != "1" {
			w.Header().Set("Content-Disposition", "attachment")
		}
	} else {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if resp.Truncated {
		w.Header().Set("X-LMA-Preview-Truncated", "true")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

// HandleUpload serves POST /v1/connectors/{connectorId}/files/upload?path=...
func (s Service) HandleUpload(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesWrite)
	if !ok {
		return
	}
	relPath := r.URL.Query().Get("path")
	if _, err := SanitizeRelPath(relPath); err != nil {
		writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	resp, _, err := s.invokeFileOp(r.Context(), actor, authz.FilesWrite, connID, FileStreamEnvelope{
		Op:           "upload",
		Path:         relPath,
		DeclaredSize: r.ContentLength,
		Actor:        ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, r.Body)
	if err != nil || !resp.OK {
		writeStreamErr(w, resp, err)
		return
	}
	writeHTTPJSON(w, http.StatusCreated, resp.Entry)
}

// HandleRename serves PATCH /v1/connectors/{connectorId}/files/rename.
func (s Service) HandleRename(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesWrite)
	if !ok {
		return
	}
	var body struct {
		Path    string `json:"path"`
		NewPath string `json:"new_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeHTTPJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if _, err := SanitizeRelPath(body.Path); err != nil {
		writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	if _, err := SanitizeRelPath(body.NewPath); err != nil {
		writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	resp, _, err := s.invokeFileOp(r.Context(), actor, authz.FilesWrite, connID, FileStreamEnvelope{
		Op:      "rename",
		Path:    body.Path,
		NewPath: body.NewPath,
		Actor:   ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, nil)
	if err != nil || !resp.OK {
		writeStreamErr(w, resp, err)
		return
	}
	writeHTTPJSON(w, http.StatusOK, resp.Entry)
}

// HandleDelete serves DELETE /v1/connectors/{connectorId}/files?path=...
func (s Service) HandleDelete(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesDelete)
	if !ok {
		return
	}
	relPath := r.URL.Query().Get("path")
	if _, err := SanitizeRelPath(relPath); err != nil {
		writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	resp, _, err := s.invokeFileOp(r.Context(), actor, authz.FilesDelete, connID, FileStreamEnvelope{
		Op:    "delete",
		Path:  relPath,
		Actor: ActorContext{UserID: actor.UserID, ConnectorID: connID},
	}, nil)
	if err != nil || !resp.OK {
		writeStreamErr(w, resp, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ExecuteForTool runs an approved ephemeral sandbox workload over StreamExecute (0x06).
func (s Service) ExecuteForTool(ctx context.Context, actor authz.Principal, connID string, req ExecuteRequest) (ExecuteResult, error) {
	bodyBytes, _ := json.Marshal(req)
	var respBuf bytes.Buffer
	err := s.Hub.RouteStream(
		ctx,
		tunnel.RouteRequest{
			ConnectorID: connID,
			StreamType:  tunnel.StreamExecute,
			Actor:       actor,
			Action:      authz.FilesExecute,
			Body:        bodyBytes,
		},
		func(_ tunnel.StreamEnvelope) error { return nil },
		func(chunk []byte) error {
			respBuf.Write(chunk)
			return nil
		},
	)
	if err != nil {
		return ExecuteResult{}, err
	}
	var resp FileStreamResponse
	if _, decErr := DecodeFramedPayload(respBuf.Bytes(), &resp); decErr != nil {
		return ExecuteResult{}, decErr
	}
	if !resp.OK || resp.Exec == nil {
		return ExecuteResult{}, errors.New(resp.Error)
	}
	return *resp.Exec, nil
}

// HandleExecute serves POST /v1/connectors/{connectorId}/files/execute.
func (s Service) HandleExecute(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireActor(w, r, authz.FilesExecute)
	if !ok {
		return
	}
	var req ExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeHTTPJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	req.Actor = ActorContext{UserID: actor.UserID, ConnectorID: connID}
	bodyBytes, _ := json.Marshal(req)
	var respBuf bytes.Buffer
	err := s.Hub.RouteStream(
		r.Context(),
		tunnel.RouteRequest{
			ConnectorID: connID,
			StreamType:  tunnel.StreamExecute,
			Actor:       actor,
			Action:      authz.FilesExecute,
			Body:        bodyBytes,
		},
		func(_ tunnel.StreamEnvelope) error { return nil },
		func(chunk []byte) error {
			respBuf.Write(chunk)
			return nil
		},
	)
	if err != nil {
		writeStreamErr(w, FileStreamResponse{}, err)
		return
	}
	var resp FileStreamResponse
	if _, decErr := DecodeFramedPayload(respBuf.Bytes(), &resp); decErr != nil || !resp.OK {
		writeStreamErr(w, resp, decErr)
		return
	}
	writeHTTPJSON(w, http.StatusOK, resp.Exec)
}
