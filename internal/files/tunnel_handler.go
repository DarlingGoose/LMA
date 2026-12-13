package files

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// FileStreamEnvelope is the JSON request metadata framed at the start of StreamFile (0x05) payload.
type FileStreamEnvelope struct {
	Op            string       `json:"op"` // list | read | upload | rename | delete | quota | audit | search | stat
	Actor         ActorContext `json:"actor"`
	Path          string       `json:"path,omitempty"`
	NewPath       string       `json:"new_path,omitempty"`
	Search        string       `json:"search,omitempty"`
	Regex         bool         `json:"regex,omitempty"`
	CaseSensitive bool         `json:"case_sensitive,omitempty"`
	Ext           string       `json:"ext,omitempty"`
	Recursive     *bool        `json:"recursive,omitempty"`
	SortBy        string       `json:"sort_by,omitempty"`
	Offset        int          `json:"offset,omitempty"`
	Limit         int          `json:"limit,omitempty"`
	MaxBytes      int64        `json:"max_bytes,omitempty"`
	DeclaredSize  int64        `json:"declared_size,omitempty"`
}

type FileStreamResponse struct {
	OK           bool           `json:"ok"`
	ErrorCode    string         `json:"error_code,omitempty"`
	Error        string         `json:"error,omitempty"`
	Entries      []FileEntry    `json:"entries,omitempty"`
	Total        int            `json:"total,omitempty"`
	Entry        *FileEntry     `json:"entry,omitempty"`
	Truncated    bool           `json:"truncated,omitempty"`
	Quota        *QuotaStatus   `json:"quota,omitempty"`
	Audit        []AuditEntry   `json:"audit,omitempty"`
	Exec         *ExecuteResult `json:"exec,omitempty"`
	SearchResult *SearchResult  `json:"search_result,omitempty"`
	Stat         *FileStat      `json:"stat,omitempty"`
}

// EncodeFramedPayload encodes [4-byte big-endian metaLen][metaJSON][rawBytes].
func EncodeFramedPayload(meta any, raw []byte) ([]byte, error) {
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4+len(metaBytes)+len(raw))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(metaBytes)))
	copy(out[4:4+len(metaBytes)], metaBytes)
	copy(out[4+len(metaBytes):], raw)
	return out, nil
}

// DecodeFramedPayload decodes [4-byte big-endian metaLen][metaJSON][rawBytes].
func DecodeFramedPayload(data []byte, metaDst any) ([]byte, error) {
	if len(data) < 4 {
		return nil, errors.New("truncated framed payload")
	}
	n := int(binary.BigEndian.Uint32(data[0:4]))
	if n < 0 || 4+n > len(data) {
		return nil, errors.New("invalid framed metadata length")
	}
	if err := json.Unmarshal(data[4:4+n], metaDst); err != nil {
		return nil, err
	}
	return data[4+n:], nil
}

func (s *Sandbox) Capability() *tunnel.FilesCapability {
	q, _ := s.QuotaStatus()
	return &tunnel.FilesCapability{
		Enabled:             true,
		AllowWrite:          s.cfg.AllowWrite,
		AllowDelete:         s.cfg.AllowDelete,
		AllowExecute:        s.cfg.ExecuteMode != "" && s.cfg.ExecuteMode != "none",
		AllowedExtensions:   append([]string(nil), s.cfg.AllowedTypes...),
		MaxFileBytes:        s.cfg.MaxFileBytes,
		RemainingQuotaBytes: q.RemainingBytes,
	}
}

func errCodeFor(err error) string {
	switch {
	case errors.Is(err, ErrPermissionDenied), errors.Is(err, ErrExecutionDisabled), errors.Is(err, ErrApprovalRequired):
		return tunnel.ErrCodeForbidden
	case errors.Is(err, ErrPathEscape), errors.Is(err, ErrDisallowedType), errors.Is(err, ErrHardLinkRejected):
		return tunnel.ErrCodeForbidden
	case errors.Is(err, ErrQuotaExceeded):
		return "quota_exceeded"
	case errors.Is(err, os.ErrNotExist):
		return tunnel.ErrCodeNotFound
	default:
		return tunnel.ErrCodeUpstreamError
	}
}

func writeTunnelFileResponse(w io.Writer, streamType byte, reqID string, gen int64, resp FileStreamResponse, payload []byte) {
	status := 200
	if !resp.OK {
		status = 400
		if resp.ErrorCode == tunnel.ErrCodeForbidden {
			status = 403
		} else if resp.ErrorCode == "quota_exceeded" {
			status = 413
		} else if resp.ErrorCode == tunnel.ErrCodeNotFound {
			status = 404
		}
	}
	_ = tunnel.WriteStreamHeader(w, streamType, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		Service:             "files",
		StatusCode:          status,
		ErrorCode:           resp.ErrorCode,
		ErrorMessage:        resp.Error,
	})
	framed, err := EncodeFramedPayload(resp, payload)
	if err == nil && len(framed) > 0 {
		for off := 0; off < len(framed); off += int(tunnel.MaxChunkBytes) {
			end := off + int(tunnel.MaxChunkBytes)
			if end > len(framed) {
				end = len(framed)
			}
			_ = tunnel.WriteChunk(w, framed[off:end])
		}
	}
	_ = tunnel.WriteEOF(w)
}

// HandleFileStream serves StreamFile (0x05) on the CLI connector agent.
func (s *Sandbox) HandleFileStream(_ context.Context, stream io.Writer, reqEnv tunnel.StreamEnvelope, gen int64, rawReq []byte) {
	var env FileStreamEnvelope
	rawPayload, err := DecodeFramedPayload(rawReq, &env)
	if err != nil {
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: tunnel.ErrCodeUpstreamError, Error: "invalid file request payload"}, nil)
		return
	}

	switch env.Op {
	case "quota":
		q, err := s.QuotaStatus()
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Quota: &q}, nil)

	case "list":
		entries, total, err := s.List(env.Actor, ListOptions{
			Dir:    env.Path,
			Search: env.Search,
			SortBy: env.SortBy,
			Offset: env.Offset,
			Limit:  env.Limit,
		})
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Entries: entries, Total: total}, nil)

	case "read":
		data, entry, truncated, err := s.ReadBounded(env.Actor, env.Path, env.MaxBytes)
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Entry: &entry, Truncated: truncated}, data)

	case "upload":
		entry, err := s.Upload(env.Actor, env.Path, int64(len(rawPayload)), bytes.NewReader(rawPayload))
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Entry: &entry}, nil)

	case "rename":
		entry, err := s.Rename(env.Actor, env.Path, env.NewPath)
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Entry: &entry}, nil)

	case "delete":
		if err := s.Delete(env.Actor, env.Path); err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true}, nil)

	case "audit":
		entries, err := s.audit.Query(env.Search, env.Limit)
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Audit: entries}, nil)

	case "search":
		res, err := s.SearchContent(env.Actor, SearchOptions{
			Dir:           env.Path,
			Query:         env.Search,
			Regex:         env.Regex,
			CaseSensitive: env.CaseSensitive,
			Ext:           env.Ext,
			Recursive:     env.Recursive,
			MaxMatches:    env.Limit,
		})
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, SearchResult: &res}, nil)

	case "stat":
		st, err := s.Stat(env.Actor, env.Path)
		if err != nil {
			writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
			return
		}
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Stat: &st}, nil)

	default:
		writeTunnelFileResponse(stream, tunnel.StreamFile, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: tunnel.ErrCodeUpstreamError, Error: fmt.Sprintf("unknown file op %q", env.Op)}, nil)
	}
}

// HandleExecuteStream serves StreamExecute (0x06) on the CLI connector agent.
func (s *Sandbox) HandleExecuteStream(ctx context.Context, stream io.Writer, reqEnv tunnel.StreamEnvelope, gen int64, rawReq []byte) {
	var req ExecuteRequest
	if err := json.Unmarshal(rawReq, &req); err != nil {
		writeTunnelFileResponse(stream, tunnel.StreamExecute, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: tunnel.ErrCodeUpstreamError, Error: "invalid execute request"}, nil)
		return
	}
	if req.Stream {
		_ = tunnel.WriteStreamHeader(stream, tunnel.StreamExecute, tunnel.StreamEnvelope{RequestID: reqEnv.RequestID, ConnectorGeneration: gen, Service: "files", StatusCode: 200, ContentType: "application/x-lma-execute-events"})
		var writeMu sync.Mutex
		emit := func(event ExecuteEvent) {
			payload, err := json.Marshal(event)
			if err != nil {
				return
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = tunnel.WriteChunk(stream, payload)
		}
		res, err := s.ExecuteWithEvents(ctx, req, emit)
		if err != nil {
			emit(ExecuteEvent{Type: "error", Data: err.Error()})
		} else {
			res.Stdout, res.Stderr = "", "" // already sent as bounded output events
			emit(ExecuteEvent{Type: "result", JobID: res.JobID, Result: &res})
		}
		writeMu.Lock()
		_ = tunnel.WriteEOF(stream)
		writeMu.Unlock()
		return
	}
	res, err := s.Execute(ctx, req)
	if err != nil {
		writeTunnelFileResponse(stream, tunnel.StreamExecute, reqEnv.RequestID, gen, FileStreamResponse{OK: false, ErrorCode: errCodeFor(err), Error: err.Error()}, nil)
		return
	}
	writeTunnelFileResponse(stream, tunnel.StreamExecute, reqEnv.RequestID, gen, FileStreamResponse{OK: true, Exec: &res}, nil)
}
