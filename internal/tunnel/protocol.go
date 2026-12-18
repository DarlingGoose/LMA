package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Connector protocol v1 wire constants.
// All length prefixes use unsigned 32-bit big-endian integers.
const (
	ProtocolVersion = 1

	StreamModel        byte = 0x01
	StreamHeartbeat    byte = 0x02
	StreamMCPCatalog   byte = 0x03
	StreamMCPCall      byte = 0x04
	StreamFile         byte = 0x05
	StreamExecute      byte = 0x06
	StreamData         byte = 0x07
	StreamPluginManage byte = 0x09
	StreamSelfUpdate   byte = 0x0A
	StreamWidgetAsset  byte = 0x0B
	StreamWidgetEvent  byte = 0x0C

	MaxEnvelopeBytes uint32 = 1 << 20 // 1 MiB
	MaxChunkBytes    uint32 = 4 << 20 // 4 MiB

	DefaultHeartbeatInterval = 5 * time.Second
	DefaultUnhealthyAfter    = 20 * time.Second
	DefaultMaxConcurrent     = 2
)

// Stable error codes from docs/CONNECTOR_PROTOCOL.md.
const (
	ErrCodeUnauthenticated     = "unauthenticated"
	ErrCodeForbidden           = "forbidden"
	ErrCodeNotFound            = "not_found"
	ErrCodeConnectorOffline    = "connector_offline"
	ErrCodeConnectorBusy       = "connector_busy"
	ErrCodeModelUnavailable    = "model_unavailable"
	ErrCodeToolUnavailable     = "tool_unavailable"
	ErrCodeSchemaChanged       = "schema_changed"
	ErrCodeApprovalRequired    = "approval_required"
	ErrCodeAuthRequired        = "auth_required"
	ErrCodeTrustRequired       = "trust_required"
	ErrCodeDeadlineExceeded    = "deadline_exceeded"
	ErrCodeConnectionLost      = "connection_lost"
	ErrCodeCancelled           = "cancelled"
	ErrCodeProtocolUnsupported = "protocol_unsupported"
	ErrCodeUpstreamError       = "upstream_error"
)

// TunnelError carries a stable protocol error code and safe message.
type TunnelError struct {
	Code    string `json:"error_code"`
	Message string `json:"error_message"`
}

func (e *TunnelError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

func IsCode(err error, code string) bool {
	var te *TunnelError
	return errors.As(err, &te) && te.Code == code
}

// RegisterRequest is the first JSON WebSocket message sent by the CLI before yamux starts.
type RegisterRequest struct {
	Type              string       `json:"type"`
	ProtocolVersion   int          `json:"protocol_version"`
	SupportedVersions []int        `json:"supported_versions,omitempty"`
	ConnectorID       string       `json:"connector_id"`
	InstanceNonce     string       `json:"instance_nonce"`
	ClientVersion     string       `json:"client_version,omitempty"`
	DeviceName        string       `json:"device_name,omitempty"`
	Capacity          int          `json:"capacity,omitempty"`
	Capabilities      Capabilities `json:"capabilities"`
}

// RegisterResponse is the API's reply before switching the WebSocket to yamux binary frames.
type RegisterResponse struct {
	Type                string `json:"type"`
	ProtocolVersion     int    `json:"protocol_version,omitempty"`
	ConnectorGeneration int64  `json:"connector_generation,omitempty"`
	HeartbeatIntervalMS int64  `json:"heartbeat_interval_ms,omitempty"`
	MaxFrameBytes       uint32 `json:"max_frame_bytes,omitempty"`
	ErrorCode           string `json:"error_code,omitempty"`
	ErrorMessage        string `json:"error_message,omitempty"`
}

// NegotiateVersion selects the highest mutually supported protocol version.
func NegotiateVersion(req RegisterRequest, serverSupported []int) (int, bool) {
	offered := req.SupportedVersions
	if len(offered) == 0 && req.ProtocolVersion > 0 {
		offered = []int{req.ProtocolVersion}
	}
	best := 0
	for _, s := range serverSupported {
		for _, c := range offered {
			if c == s && s > best {
				best = s
			}
		}
	}
	return best, best > 0
}

type Capabilities struct {
	Services     []string                `json:"services,omitempty"`
	Ollama       *OllamaCapability       `json:"ollama,omitempty"`
	MCP          *MCPCapability          `json:"mcp,omitempty"`
	Files        *FilesCapability        `json:"files,omitempty"`
	Data         *DataCapability         `json:"data,omitempty"`
	Plugins      *PluginsCapability      `json:"plugins,omitempty"`
	OpenCode     *OpenCodeCapability     `json:"opencode,omitempty"`
	RemoteUpdate *RemoteUpdateCapability `json:"remote_update,omitempty"`
	Hardware     *HardwareSummary        `json:"hardware,omitempty"`
}

// RemoteUpdateCapability advertises whether the connector supports owner-triggered
// remote CLI self-update and in-place process restart.
type RemoteUpdateCapability struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	OS        string `json:"os,omitempty"`
	Arch      string `json:"arch,omitempty"`
}

// RemoteUpdateRequest is sent over StreamSelfUpdate (0x0A) by the connector owner.
type RemoteUpdateRequest struct {
	TargetVersion string `json:"target_version,omitempty"` // semver tag or "latest"
	Restart       bool   `json:"restart"`                  // restart running connector command after update
}

// RemoteUpdateResponse is returned over StreamSelfUpdate (0x0A).
type RemoteUpdateResponse struct {
	OK              bool   `json:"ok"`
	PreviousVersion string `json:"previous_version,omitempty"`
	TargetVersion   string `json:"target_version,omitempty"`
	Method          string `json:"method,omitempty"`
	Restarting      bool   `json:"restarting,omitempty"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
}

type InstalledPluginSummary struct {
	ID          string                       `json:"id"`
	Name        string                       `json:"name,omitempty"`
	Description string                       `json:"description,omitempty"`
	Kind        string                       `json:"kind"`
	Enabled     bool                         `json:"enabled"`
	Tools       []InstalledPluginToolSummary `json:"tools,omitempty"`
	WidgetCount int                          `json:"widget_count,omitempty"`
}

// InstalledPluginToolSummary describes manifest-declared calls. Runtime policy
// and grants still determine whether a call can actually execute.
type InstalledPluginToolSummary struct {
	Name                string `json:"name"`
	Description         string `json:"description,omitempty"`
	ReadOnly            bool   `json:"read_only,omitempty"`
	RequireConfirmation bool   `json:"require_confirmation,omitempty"`
}

type LocalSkillSummary struct {
	Slug         string `json:"slug"`
	Name         string `json:"name,omitempty"`
	Description  string `json:"description,omitempty"`
	Instructions string `json:"instructions"`
}

type PluginsCapability struct {
	Enabled               bool                     `json:"enabled"`
	AllowRemoteInstall    bool                     `json:"allow_remote_install"`
	AllowRemoteEdit       bool                     `json:"allow_remote_edit"`
	AllowRemoteConfigEdit bool                     `json:"allow_remote_config_edit"`
	Installed             []InstalledPluginSummary `json:"installed,omitempty"`
	Widgets               []WidgetManifestSummary  `json:"widgets,omitempty"`
	Skills                []LocalSkillSummary      `json:"skills,omitempty"`
}

// WidgetManifestSummary carries validated declarative UI only; tool calls still
// pass through the MCP policy, grant, approval and audit path.
type WidgetManifestSummary struct {
	PluginID   string          `json:"plugin_id"`
	Definition json.RawMessage `json:"definition"`
}

// DataCapability advertises a user-owned local private data connector without
// exposing any host filesystem path.
type DataCapability struct {
	Healthy               bool  `json:"healthy"`
	SchemaVersion         int   `json:"schema_version"`
	WorkflowSchemaVersion int   `json:"workflow_schema_version,omitempty"`
	EncryptedAtRest       bool  `json:"encrypted_at_rest"`
	WriterGeneration      int64 `json:"writer_generation"`
}

// HardwareSummary reports owner-visible compute and storage preflight metrics
// without exposing host filesystem paths. Unavailable fields are marked unknown.
type HardwareSummary struct {
	OS                    string `json:"os,omitempty"`
	Arch                  string `json:"arch,omitempty"`
	CPUCores              int    `json:"cpu_cores,omitempty"`
	StorageFreeBytes      *int64 `json:"storage_free_bytes,omitempty"`
	StorageFreeUnknown    bool   `json:"storage_free_unknown,omitempty"`
	RAMTotalBytes         *int64 `json:"ram_total_bytes,omitempty"`
	RAMAvailableBytes     *int64 `json:"ram_available_bytes,omitempty"`
	RAMUnknown            bool   `json:"ram_unknown,omitempty"`
	VRAMTotalBytes        *int64 `json:"vram_total_bytes,omitempty"`
	VRAMAvailableBytes    *int64 `json:"vram_available_bytes,omitempty"`
	VRAMUnknown           bool   `json:"vram_unknown,omitempty"`
	GPUUtilizationPct     *int   `json:"gpu_utilization_pct,omitempty"`
	ExternalVRAMUsedBytes *int64 `json:"external_vram_used_bytes,omitempty"`
	ExternalGPUBusy       bool   `json:"external_gpu_busy,omitempty"`
	ExternalGPUBusyReason string `json:"external_gpu_busy_reason,omitempty"`
}

type ModelInfo struct {
	Name                     string    `json:"name"`
	Digest                   string    `json:"digest,omitempty"`
	Size                     int64     `json:"size,omitempty"`
	ModifiedAt               time.Time `json:"modified_at,omitempty"`
	Family                   string    `json:"family,omitempty"`
	ParameterSize            string    `json:"parameter_size,omitempty"`
	Quantization             string    `json:"quantization,omitempty"`
	ContextLength            int       `json:"context_length,omitempty"`
	MaxContextLength         int       `json:"max_context_length,omitempty"`
	RecommendedContextLength int       `json:"recommended_context_length,omitempty"`
}

type RunningModel struct {
	Name          string    `json:"name"`
	Size          int64     `json:"size,omitempty"`
	SizeVRAM      int64     `json:"size_vram,omitempty"`
	ContextLength int       `json:"context_length,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
}

type OllamaCapability struct {
	Provider      string         `json:"provider,omitempty"` // ollama or strata; model routing uses this shared capability
	Version       string         `json:"version,omitempty"`
	Healthy       bool           `json:"healthy"`
	Capacity      int            `json:"capacity,omitempty"`
	Models        []ModelInfo    `json:"models,omitempty"`
	RunningModels []RunningModel `json:"running_models,omitempty"`
}

type MCPToolSummary struct {
	Name                string          `json:"name"`
	Description         string          `json:"description,omitempty"`
	InputSchema         json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema        json.RawMessage `json:"output_schema,omitempty"`
	SchemaHash          string          `json:"schema_hash,omitempty"`
	RequireConfirmation bool            `json:"require_confirmation,omitempty"`
	ReadOnlyHint        bool            `json:"read_only_hint,omitempty"`
	DestructiveHint     bool            `json:"destructive_hint,omitempty"`
	InternalOnly        bool            `yaml:"internal_only,omitempty" json:"internal_only,omitempty"`
	AppOnly             bool            `json:"app_only,omitempty"`
	UI                  *MCPUIReference `json:"ui,omitempty"`
}

// MCPUIReference contains only validated, server-scoped UI resource pointers.
// Never forward arbitrary tool _meta fields through connector catalogs.
type MCPUIReference struct {
	AppResourceURI  string `json:"app_resource_uri,omitempty"`
	A2UIResourceURI string `json:"a2ui_resource_uri,omitempty"`
}

// MCPAuthMetadata advertises non-secret OAuth2 requirements for an MCP server or
// plugin so LMA API pods can broker per-user or owner OAuth2 flows.
// Secrets such as client_secret or tokens must NEVER appear here.
type MCPAuthMetadata struct {
	Version         int      `json:"version,omitempty"`
	Type            string   `json:"type"`                       // "none" | "oauth2"
	CredentialScope string   `json:"credential_scope,omitempty"` // "owner" | "caller"
	CredentialKey   string   `json:"credential_key,omitempty"`
	Provider        string   `json:"provider,omitempty"`
	Inject          string   `json:"inject,omitempty"` // "bearer_header" | "env"
	Header          string   `json:"header,omitempty"`
	AuthURL         string   `json:"auth_url,omitempty"`
	TokenURL        string   `json:"token_url,omitempty"`
	ResourceURL     string   `json:"resource_url,omitempty"`
	ClientID        string   `json:"client_id,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
}

type MCPPromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

type MCPPromptSummary struct {
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	Arguments   []MCPPromptArgument `json:"arguments,omitempty"`
}

type MCPServerSummary struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	Transport       string             `json:"transport"`
	OwnerScope      string             `json:"owner_scope,omitempty"`
	ProtocolVersion string             `json:"protocol_version,omitempty"`
	CatalogRevision int64              `json:"catalog_revision"`
	Healthy         bool               `json:"healthy"`
	Auth            *MCPAuthMetadata   `json:"auth,omitempty"`
	Tools           []MCPToolSummary   `json:"tools,omitempty"`
	Prompts         []MCPPromptSummary `json:"prompts,omitempty"`
}

const SensitiveExecutionVersion = 1

type MCPCapability struct {
	Servers []MCPServerSummary `json:"servers,omitempty"`

	SensitiveExecutionVersion int `json:"sensitive_execution_version,omitempty"`
}

func (c *MCPCapability) SupportsSensitiveExecution() bool {
	return c != nil &&
		c.SensitiveExecutionVersion == SensitiveExecutionVersion
}

type FilesCapability struct {
	Enabled             bool     `json:"enabled"`
	AllowWrite          bool     `json:"allow_write"`
	AllowDelete         bool     `json:"allow_delete"`
	AllowExecute        bool     `json:"allow_execute"`
	AllowedExtensions   []string `json:"allowed_extensions,omitempty"`
	MaxFileBytes        int64    `json:"max_file_bytes,omitempty"`
	RemainingQuotaBytes int64    `json:"remaining_quota_bytes,omitempty"`
}

type OpenCodeCapability struct {
	Enabled     bool     `json:"enabled"`
	Repos       []string `json:"repos,omitempty"`
	ExecuteMode string   `json:"execute_mode,omitempty"`
}

// TaskSummary reports sanitized active work without prompts, tool args, or local paths.
type TaskSummary struct {
	ID        string    `json:"id"`
	Service   string    `json:"service"`
	Kind      string    `json:"kind"`
	TargetID  string    `json:"target_id,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// HeartbeatPayload is sent by the CLI on StreamHeartbeat (0x02) streams.
type HeartbeatPayload struct {
	ConnectorGeneration int64         `json:"connector_generation"`
	Sequence            uint64        `json:"sequence"`
	Timestamp           time.Time     `json:"timestamp"`
	Healthy             bool          `json:"healthy"`
	ActiveCount         int           `json:"active_count"`
	Tasks               []TaskSummary `json:"tasks,omitempty"`
	Capabilities        *Capabilities `json:"capabilities,omitempty"`
}

// StreamEnvelope is the length-delimited JSON header on each yamux stream.
type StreamEnvelope struct {
	RequestID                         string    `json:"request_id"`
	ConnectorGeneration               int64     `json:"connector_generation"`
	Deadline                          time.Time `json:"deadline,omitempty"`
	Service                           string    `json:"service,omitempty"`
	TargetID                          string    `json:"target_id,omitempty"`
	Method                            string    `json:"method,omitempty"`
	ContentType                       string    `json:"content_type,omitempty"`
	MaxPayloadBytes                   int64     `json:"max_payload_bytes,omitempty"`
	SingleModelPerDevice              bool      `json:"single_model_per_device,omitempty"`
	StatusCode                        int       `json:"status_code,omitempty"`
	ErrorCode                         string    `json:"error_code,omitempty"`
	ErrorMessage                      string    `json:"error_message,omitempty"`
	RequiredSensitiveExecutionVersion int       `json:"required_sensitive_execution_version,omitempty"`
}

// WriteStreamHeader writes the 1-byte stream type followed by a big-endian uint32
// length-prefixed JSON envelope.
func WriteStreamHeader(w io.Writer, streamType byte, env StreamEnvelope) error {
	payload, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("marshal stream envelope: %w", err)
	}
	if uint32(len(payload)) > MaxEnvelopeBytes {
		return fmt.Errorf("stream envelope exceeds max size (%d > %d)", len(payload), MaxEnvelopeBytes)
	}
	var hdr [5]byte
	hdr[0] = streamType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

// ReadStreamHeader reads the 1-byte stream type and big-endian uint32 length-prefixed
// JSON envelope.
func ReadStreamHeader(r io.Reader) (byte, StreamEnvelope, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, StreamEnvelope{}, err
	}
	streamType := hdr[0]
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n == 0 || n > MaxEnvelopeBytes {
		return 0, StreamEnvelope{}, fmt.Errorf("invalid envelope length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, StreamEnvelope{}, err
	}
	var env StreamEnvelope
	if err := json.Unmarshal(buf, &env); err != nil {
		return 0, StreamEnvelope{}, fmt.Errorf("unmarshal stream envelope: %w", err)
	}
	return streamType, env, nil
}

// WriteChunk writes a single big-endian uint32 length-prefixed payload chunk.
// Passing an empty slice writes the 0-length EOF marker.
func WriteChunk(w io.Writer, data []byte) error {
	if uint32(len(data)) > MaxChunkBytes {
		return fmt.Errorf("chunk exceeds max size (%d > %d)", len(data), MaxChunkBytes)
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := w.Write(data)
	return err
}

// WriteEOF writes the 0-length end-of-stream chunk marker.
func WriteEOF(w io.Writer) error {
	return WriteChunk(w, nil)
}

// ReadChunk reads one length-prefixed chunk. A 0-length chunk returns (nil, io.EOF).
func ReadChunk(r io.Reader, maxChunk uint32) ([]byte, error) {
	if maxChunk == 0 || maxChunk > MaxChunkBytes {
		maxChunk = MaxChunkBytes
	}
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 {
		return nil, io.EOF
	}
	if n > maxChunk {
		return nil, fmt.Errorf("chunk length %d exceeds limit %d", n, maxChunk)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// ContextForStream returns a context that is canceled as soon as the remote
// peer half-closes or closes the yamux stream (signaled by EOF or read error
// after the request body has been consumed).
func ContextForStream(parent context.Context, r io.Reader) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		var buf [1]byte
		_, _ = r.Read(buf[:])
		cancel()
	}()
	return ctx, cancel
}

// StreamBodyToChunks copies an io.Reader into length-delimited chunks terminated by EOF.
func StreamBodyToChunks(w io.Writer, r io.Reader, maxChunk int) error {
	if maxChunk <= 0 || uint32(maxChunk) > MaxChunkBytes {
		maxChunk = 32 * 1024
	}
	if r != nil {
		buf := make([]byte, maxChunk)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if wErr := WriteChunk(w, buf[:n]); wErr != nil {
					return wErr
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
		}
	}
	return WriteEOF(w)
}
