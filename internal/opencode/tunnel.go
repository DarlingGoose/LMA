package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

type RPCRequest struct {
	Op          string   `json:"op"` // list_sessions | create_session | get_session | list_files | read_file | search_files | propose_edit | apply_edit | request_cmd | respond_cmd | close_session
	ActorUserID string   `json:"actor_user_id"`
	ConnectorID string   `json:"connector_id"`
	RepoLabel   string   `json:"repo_label,omitempty"`
	SessionID   string   `json:"session_id,omitempty"`
	EditID      string   `json:"edit_id,omitempty"`
	CmdID       string   `json:"cmd_id,omitempty"`
	RelPath     string   `json:"rel_path,omitempty"`
	NewContent  string   `json:"new_content,omitempty"`
	Query       string   `json:"query,omitempty"`
	FileGlob    string   `json:"file_glob,omitempty"`
	Regex       bool     `json:"regex,omitempty"`
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	AllowOnce   bool     `json:"allow_once,omitempty"`
}

type RPCResponse struct {
	OK       bool             `json:"ok"`
	Error    string           `json:"error,omitempty"`
	Repos    []string         `json:"repos,omitempty"`
	Sessions []*Session       `json:"sessions,omitempty"`
	Session  *Session         `json:"session,omitempty"`
	Edit     *ProposedEdit    `json:"edit,omitempty"`
	Command  *CommandApproval `json:"command,omitempty"`
	Files    []string         `json:"files,omitempty"`
	Content  string           `json:"content,omitempty"`
	Matches  []string         `json:"matches,omitempty"`
}

func (m *WorkspaceManager) GetSession(ownerUserID, sessionID string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID {
		return nil, errors.New("session not found or forbidden")
	}
	return sess, nil
}

// HandleTunnelStream serves OpenCode RPC requests multiplexed over StreamExecute (Service="opencode").
func (m *WorkspaceManager) HandleTunnelStream(ctx context.Context, w io.Writer, reqEnv tunnel.StreamEnvelope, gen int64, rawBody []byte) {
	writeResp := func(resp RPCResponse) {
		status := 200
		if !resp.OK {
			status = 400
		}
		_ = tunnel.WriteStreamHeader(w, tunnel.StreamExecute, tunnel.StreamEnvelope{
			RequestID:           reqEnv.RequestID,
			ConnectorGeneration: gen,
			Service:             "opencode",
			ContentType:         "application/json",
			StatusCode:          status,
		})
		b, _ := json.Marshal(resp)
		_ = tunnel.WriteChunk(w, b)
		_ = tunnel.WriteEOF(w)
	}

	var req RPCRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeResp(RPCResponse{OK: false, Error: "invalid opencode request"})
		return
	}

	switch req.Op {
	case "list_sessions":
		writeResp(RPCResponse{
			OK:       true,
			Repos:    m.RepoLabels(),
			Sessions: m.ListSessions(req.ActorUserID),
		})

	case "create_session":
		sess, err := m.CreateSession(req.ActorUserID, req.ConnectorID, req.RepoLabel)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Repos: m.RepoLabels(), Session: sess})

	case "get_session":
		sess, err := m.GetSession(req.ActorUserID, req.SessionID)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Session: sess})

	case "list_files":
		list, err := m.ListFiles(req.ActorUserID, req.SessionID, req.RelPath)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Files: list})

	case "read_file":
		content, err := m.ReadFile(req.ActorUserID, req.SessionID, req.RelPath)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Content: content})

	case "search_files":
		matches, err := m.SearchFilesWithOptions(req.ActorUserID, req.SessionID, req.Query, req.RelPath, req.FileGlob, req.Regex)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Matches: matches})

	case "propose_edit":
		ed, err := m.ProposeEdit(req.ActorUserID, req.SessionID, req.RelPath, req.NewContent)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Edit: ed})

	case "apply_edit":
		if err := m.ApplyEdit(req.ActorUserID, req.SessionID, req.EditID); err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		sess, _ := m.GetSession(req.ActorUserID, req.SessionID)
		writeResp(RPCResponse{OK: true, Session: sess})

	case "request_cmd":
		cmd, err := m.RequestCommand(req.ActorUserID, req.SessionID, req.Command, req.Args)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		writeResp(RPCResponse{OK: true, Command: cmd})

	case "respond_cmd":
		cmd, dockerArgs, err := m.ResolveCommandApproval(req.ActorUserID, req.SessionID, req.CmdID, req.AllowOnce)
		if err != nil {
			writeResp(RPCResponse{OK: false, Error: err.Error()})
			return
		}
		if req.AllowOnce && len(dockerArgs) > 0 && strings.EqualFold(m.cfg.ExecuteMode, "docker") {
			if _, lookErr := exec.LookPath("docker"); lookErr != nil {
				cmd.Output = "docker binary not available on connector host (fail-closed)"
			} else {
				timeout := time.Duration(m.cfg.ExecLimits.TimeoutSeconds) * time.Second
				if timeout <= 0 {
					timeout = 60 * time.Second
				}
				runCtx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				c := exec.CommandContext(runCtx, "docker", dockerArgs...)
				out, runErr := c.CombinedOutput()
				if len(out) > int(m.cfg.ExecLimits.MaxOutputBytes) && m.cfg.ExecLimits.MaxOutputBytes > 0 {
					out = out[:m.cfg.ExecLimits.MaxOutputBytes]
				}
				cmd.Output = string(out)
				if runErr != nil && cmd.Output == "" {
					cmd.Output = runErr.Error()
				}
			}
		}
		writeResp(RPCResponse{OK: true, Command: cmd})

	case "close_session":
		m.CloseSession(req.ActorUserID, req.SessionID)
		writeResp(RPCResponse{OK: true})

	default:
		writeResp(RPCResponse{OK: false, Error: fmt.Sprintf("unknown opencode op %q", req.Op)})
	}
}

// WorkspaceHTTPService proxies owner-only /v1/connectors/{connectorId}/opencode/* calls across pods.
type WorkspaceHTTPService struct {
	Connectors  tunnel.Store
	Hub         *tunnel.Hub
	Policy      authz.Policy
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
}

func (s WorkspaceHTTPService) requireOwner(w http.ResponseWriter, r *http.Request) (authz.Principal, string, bool) {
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
	}, authz.CodingWorkspace); err != nil {
		http.Error(w, "forbidden: coding.workspace is owner-only", http.StatusForbidden)
		return authz.Principal{}, "", false
	}
	return actor, connID, true
}

// InvokeRPC enforces owner-only coding.workspace authorization and executes an
// OpenCode RPC over the connector tunnel, returning the decoded response.
func (s WorkspaceHTTPService) InvokeRPC(ctx context.Context, actor authz.Principal, connID string, req RPCRequest) (RPCResponse, error) {
	rec, err := s.Connectors.GetConnector(ctx, connID)
	if err != nil {
		return RPCResponse{}, errors.New("connector not found")
	}
	if err := s.Policy.Check(ctx, actor, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     rec.OwnerUserID,
		ConnectorID: rec.ID,
	}, authz.CodingWorkspace); err != nil {
		return RPCResponse{}, errors.New("forbidden: coding.workspace is owner-only")
	}
	req.ActorUserID = actor.UserID
	req.ConnectorID = connID
	body, _ := json.Marshal(req)
	var respBuf bytes.Buffer
	if err := s.Hub.RouteStream(ctx, tunnel.RouteRequest{
		ConnectorID: connID,
		StreamType:  tunnel.StreamExecute,
		Actor:       actor,
		Action:      authz.CodingWorkspace,
		Envelope: tunnel.StreamEnvelope{
			Service: "opencode",
		},
		Body: body,
	}, nil, func(chunk []byte) error {
		respBuf.Write(chunk)
		return nil
	}); err != nil {
		return RPCResponse{}, err
	}
	var rpcResp RPCResponse
	if err := json.Unmarshal(respBuf.Bytes(), &rpcResp); err != nil {
		return RPCResponse{}, err
	}
	if !rpcResp.OK {
		if rpcResp.Error == "" {
			return rpcResp, errors.New("opencode request failed")
		}
		return rpcResp, errors.New(rpcResp.Error)
	}
	return rpcResp, nil
}

func (s WorkspaceHTTPService) invoke(w http.ResponseWriter, r *http.Request, actor authz.Principal, connID string, req RPCRequest) {
	req.ActorUserID = actor.UserID
	req.ConnectorID = connID
	body, _ := json.Marshal(req)
	var respBuf bytes.Buffer
	err := s.Hub.RouteStream(r.Context(), tunnel.RouteRequest{
		ConnectorID: connID,
		StreamType:  tunnel.StreamExecute,
		Actor:       actor,
		Action:      authz.CodingWorkspace,
		Envelope: tunnel.StreamEnvelope{
			Service: "opencode",
		},
		Body: body,
	}, nil, func(chunk []byte) error {
		respBuf.Write(chunk)
		return nil
	})
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	var rpcResp RPCResponse
	if err := json.Unmarshal(respBuf.Bytes(), &rpcResp); err != nil || !rpcResp.OK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		msg := rpcResp.Error
		if msg == "" && err != nil {
			msg = err.Error()
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rpcResp)
}

func (s WorkspaceHTTPService) HandleListSessions(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{Op: "list_sessions"})
}

func (s WorkspaceHTTPService) HandleCreateSession(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		RepoLabel string `json:"repo_label"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	s.invoke(w, r, actor, connID, RPCRequest{Op: "create_session", RepoLabel: strings.TrimSpace(body.RepoLabel)})
}

func (s WorkspaceHTTPService) HandleGetSession(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{Op: "get_session", SessionID: mux.Vars(r)["sessionId"]})
}

func (s WorkspaceHTTPService) HandleCloseSession(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{Op: "close_session", SessionID: mux.Vars(r)["sessionId"]})
}

func (s WorkspaceHTTPService) HandleListFiles(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{
		Op:        "list_files",
		SessionID: mux.Vars(r)["sessionId"],
		RelPath:   strings.TrimSpace(r.URL.Query().Get("path")),
	})
}

func (s WorkspaceHTTPService) HandleReadFile(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if relPath == "" {
		http.Error(w, "path query parameter is required", http.StatusBadRequest)
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{
		Op:        "read_file",
		SessionID: mux.Vars(r)["sessionId"],
		RelPath:   relPath,
	})
}

func (s WorkspaceHTTPService) HandleProposeEdit(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		RelPath    string `json:"rel_path"`
		NewContent string `json:"new_content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{
		Op: "propose_edit", SessionID: mux.Vars(r)["sessionId"], RelPath: body.RelPath, NewContent: body.NewContent,
	})
}

func (s WorkspaceHTTPService) HandleApplyEdit(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	vars := mux.Vars(r)
	s.invoke(w, r, actor, connID, RPCRequest{Op: "apply_edit", SessionID: vars["sessionId"], EditID: vars["editId"]})
}

func (s WorkspaceHTTPService) HandleRequestCommand(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	s.invoke(w, r, actor, connID, RPCRequest{
		Op: "request_cmd", SessionID: mux.Vars(r)["sessionId"], Command: body.Command, Args: body.Args,
	})
}

func (s WorkspaceHTTPService) HandleRespondCommand(w http.ResponseWriter, r *http.Request) {
	actor, connID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		AllowOnce bool `json:"allow_once"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	vars := mux.Vars(r)
	s.invoke(w, r, actor, connID, RPCRequest{
		Op: "respond_cmd", SessionID: vars["sessionId"], CmdID: vars["cmdId"], AllowOnce: body.AllowOnce,
	})
}

var _ = files.ErrAuditFailed
