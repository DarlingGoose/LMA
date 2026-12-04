package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"gopkg.in/yaml.v3"
)

const ConfigSchemaVersion = 1

var (
	ErrDisabled       = errors.New("speech provider is disabled by owner configuration")
	ErrAudioTooLarge  = errors.New("audio payload exceeds max_audio_bytes")
	ErrInvalidConfig  = errors.New("invalid speech configuration")
)

// MediaDirectionCapability keeps model vision strictly separate from speech and future image generation.
type MediaDirectionCapability struct {
	Enabled          bool     `json:"enabled"`
	Provider         string   `json:"provider,omitempty"`
	Source           string   `json:"source,omitempty"` // ollama_model | cli_speech | future_image_gen
	Verified         bool     `json:"verified"`
	SupportedFormats []string `json:"supported_formats,omitempty"`
	MaxBytes         int64    `json:"max_bytes,omitempty"`
}

type MediaCapabilities struct {
	AudioInput  MediaDirectionCapability `json:"audio_input"`
	AudioOutput MediaDirectionCapability `json:"audio_output"`
	ImageInput  MediaDirectionCapability `json:"image_input"`
	ImageOutput MediaDirectionCapability `json:"image_output"` // Reserved; never enabled merely by vision!
}

type Config struct {
	Version          int    `yaml:"version" json:"version"`
	Enabled          bool   `yaml:"enabled" json:"enabled"`
	STTEndpoint      string `yaml:"stt_endpoint,omitempty" json:"stt_endpoint,omitempty"` // OpenAI-compatible /v1/audio/transcriptions
	STTModel         string `yaml:"stt_model,omitempty" json:"stt_model,omitempty"`
	TTSEndpoint      string `yaml:"tts_endpoint,omitempty" json:"tts_endpoint,omitempty"` // Voicevox-compatible base URL
	TTSSpeakerID     int    `yaml:"tts_speaker_id,omitempty" json:"tts_speaker_id,omitempty"`
	MaxAudioBytes    int64  `yaml:"max_audio_bytes" json:"max_audio_bytes"`
	TimeoutSeconds   int    `yaml:"timeout_seconds" json:"timeout_seconds"`
	AuditLogPath     string `yaml:"audit_log_path,omitempty" json:"audit_log_path,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		Version:        ConfigSchemaVersion,
		Enabled:        false,
		STTModel:       "whisper-1",
		TTSSpeakerID:   1,
		MaxAudioBytes:  10 << 20, // 10 MiB
		TimeoutSeconds: 30,
	}
}

func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "lma", "speech.yaml"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lma", "speech.yaml"), nil
}

func (c Config) Validate() error {
	if c.Version != ConfigSchemaVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidConfig, c.Version)
	}
	for _, raw := range []string{c.STTEndpoint, c.TTSEndpoint} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%w: invalid endpoint %q", ErrInvalidConfig, raw)
		}
	}
	return nil
}

func SaveConfig(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, err
	}
	if cfg.Version == 0 {
		cfg.Version = ConfigSchemaVersion
	}
	return cfg, cfg.Validate()
}

type Provider struct {
	cfg    Config
	client *http.Client
	audit  *files.AuditLogger
}

func NewProvider(cfg Config, client *http.Client) (*Provider, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if client == nil {
		t := time.Duration(cfg.TimeoutSeconds) * time.Second
		if t <= 0 {
			t = 30 * time.Second
		}
		client = &http.Client{Timeout: t}
	}
	var audit *files.AuditLogger
	if strings.TrimSpace(cfg.AuditLogPath) != "" {
		var err error
		audit, err = files.NewAuditLogger(cfg.AuditLogPath)
		if err != nil {
			return nil, err
		}
	}
	return &Provider{cfg: cfg, client: client, audit: audit}, nil
}

func (p *Provider) Capabilities(modelHasVision bool) MediaCapabilities {
	return MediaCapabilities{
		AudioInput: MediaDirectionCapability{
			Enabled:          p.cfg.Enabled && strings.TrimSpace(p.cfg.STTEndpoint) != "",
			Provider:         "openai_compatible_stt",
			Source:           "cli_speech",
			Verified:         p.cfg.Enabled && strings.TrimSpace(p.cfg.STTEndpoint) != "",
			SupportedFormats: []string{"audio/wav", "audio/mpeg", "audio/webm"},
			MaxBytes:         p.cfg.MaxAudioBytes,
		},
		AudioOutput: MediaDirectionCapability{
			Enabled:          p.cfg.Enabled && strings.TrimSpace(p.cfg.TTSEndpoint) != "",
			Provider:         "voicevox_tts",
			Source:           "cli_speech",
			Verified:         p.cfg.Enabled && strings.TrimSpace(p.cfg.TTSEndpoint) != "",
			SupportedFormats: []string{"audio/wav"},
		},
		ImageInput: MediaDirectionCapability{
			Enabled:  modelHasVision,
			Source:   "ollama_model",
			Verified: modelHasVision,
		},
		ImageOutput: MediaDirectionCapability{
			Enabled:  false, // Explicitly reserved for future image generation; never implied by vision.
			Source:   "future_image_gen",
			Verified: false,
		},
	}
}

// Transcribe sends bounded audio to the configured local OpenAI-compatible STT endpoint.
func (p *Provider) Transcribe(ctx context.Context, actorID string, audio []byte, filename string) (string, error) {
	if !p.cfg.Enabled || strings.TrimSpace(p.cfg.STTEndpoint) == "" {
		return "", ErrDisabled
	}
	if int64(len(audio)) > p.cfg.MaxAudioBytes {
		return "", ErrAudioTooLarge
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", p.cfg.STTModel)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	_, _ = part.Write(audio)
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.STTEndpoint, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("stt provider returned %d", resp.StatusCode)
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if p.audit != nil {
		_ = p.audit.Record(files.AuditEntry{
			ActorUserID: actorID,
			Operation:   "speech.transcribe",
			Bytes:       int64(len(audio)),
			Outcome:     "allow",
		})
	}
	return out.Text, nil
}

// Synthesize generates WAV audio via the configured local Voicevox-compatible TTS endpoint.
func (p *Provider) Synthesize(ctx context.Context, actorID, text string, speakerID int) ([]byte, error) {
	if !p.cfg.Enabled || strings.TrimSpace(p.cfg.TTSEndpoint) == "" {
		return nil, ErrDisabled
	}
	if speakerID <= 0 {
		speakerID = p.cfg.TTSSpeakerID
	}
	base := strings.TrimRight(p.cfg.TTSEndpoint, "/")
	qURL := fmt.Sprintf("%s/audio_query?text=%s&speaker=%d", base, url.QueryEscape(text), speakerID)
	qReq, err := http.NewRequestWithContext(ctx, http.MethodPost, qURL, nil)
	if err != nil {
		return nil, err
	}
	qResp, err := p.client.Do(qReq)
	if err != nil {
		return nil, err
	}
	queryJSON, _ := io.ReadAll(io.LimitReader(qResp.Body, 256<<10))
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("voicevox audio_query returned %d", qResp.StatusCode)
	}

	sURL := fmt.Sprintf("%s/synthesis?speaker=%d", base, speakerID)
	sReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sURL, bytes.NewReader(queryJSON))
	if err != nil {
		return nil, err
	}
	sReq.Header.Set("Content-Type", "application/json")
	sResp, err := p.client.Do(sReq)
	if err != nil {
		return nil, err
	}
	defer sResp.Body.Close()
	if sResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("voicevox synthesis returned %d", sResp.StatusCode)
	}
	wav, err := io.ReadAll(io.LimitReader(sResp.Body, p.cfg.MaxAudioBytes))
	if err != nil {
		return nil, err
	}
	if p.audit != nil {
		_ = p.audit.Record(files.AuditEntry{
			ActorUserID: actorID,
			Operation:   "speech.synthesize",
			Bytes:       int64(len(wav)),
			Outcome:     "allow",
		})
	}
	return wav, nil
}
