package speech

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSpeechDisabledAdaptersAndMediaCapabilitySeparation(t *testing.T) {
	// 1. Disabled by default.
	off, _ := NewProvider(DefaultConfig(), nil)
	if _, err := off.Transcribe(context.Background(), "u1", []byte("wav"), "a.wav"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}
	if _, err := off.Synthesize(context.Background(), "u1", "hello", 1); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}

	// 2. Vision model must NEVER falsely advertise image_output (image generation).
	caps := off.Capabilities(true)
	if !caps.ImageInput.Enabled || caps.ImageOutput.Enabled {
		t.Fatalf("vision must enable image_input only, never image_output: %+v", caps)
	}

	// 3. OpenAI-compatible STT + Voicevox TTS adapters.
	fakeSTT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "Konnichiwa from Whisper"})
	}))
	defer fakeSTT.Close()

	fakeTTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/audio_query":
			_, _ = w.Write([]byte(`{"accent_phrases":[]}`))
		case "/synthesis":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("RIFF-FAKE-WAV"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeTTS.Close()

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.STTEndpoint = fakeSTT.URL
	cfg.TTSEndpoint = fakeTTS.URL
	cfg.MaxAudioBytes = 1024

	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	txt, err := p.Transcribe(context.Background(), "u1", []byte("RIFF"), "clip.wav")
	if err != nil || txt != "Konnichiwa from Whisper" {
		t.Fatalf("STT failed: txt=%q err=%v", txt, err)
	}
	if _, err := p.Transcribe(context.Background(), "u1", make([]byte, 2048), "big.wav"); !errors.Is(err, ErrAudioTooLarge) {
		t.Fatalf("expected ErrAudioTooLarge, got %v", err)
	}
	wav, err := p.Synthesize(context.Background(), "u1", "Hello", 1)
	if err != nil || string(wav) != "RIFF-FAKE-WAV" {
		t.Fatalf("TTS failed: wav=%q err=%v", string(wav), err)
	}
}
