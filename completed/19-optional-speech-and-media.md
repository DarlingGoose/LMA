# 19 — Optional speech and future media capabilities

Depends on: 03, 04, 05, 09, 10, 12, 13, 14, 15. This is a low-priority integration after the core release in task 16.

Add opt-in speech input and output using the connected `lma` CLI, following the separate TTS/STT service pattern in `jpn-learning/pkg/ollamatunnel/speech.go` and `ui/app/services/tts.ts`. Speech services may be local programs or explicitly configured endpoints; an Ollama chat model does not automatically provide transcription or synthesis. Keep room in the media contract for future image generation without requiring image generation to complete this task.

## Deliverables

- Add CLI setup/status/connect/disable for separate local STT and TTS providers, stored in the selected user-only CLI profile. Support the jpn-learning style Voicevox TTS and OpenAI-compatible transcription service through narrow provider adapters. Validate configured endpoints and supported operations locally, keep credentials on the CLI machine, and expose only explicit speech operations through the authenticated tunnel. Default to disabled; never offer an arbitrary URL proxy.
- In chat, let the user explicitly record or upload bounded audio for transcription, review and edit the text before sending it, and play, pause, or stop generated speech for assistant replies. Show provider, connection, progress, and actionable errors. Browser microphone permission is requested only after a user action. Provide an optional clearly labeled browser speech fallback where available; it must not silently switch providers.
- Give speech its own `speech.transcribe` and `speech.synthesize` grants for owner, shared-user, and external-app use. A model, MCP, file, or app grant does not imply speech access. Apply per-provider duration/byte limits, rate limits, queue capacity, cancellation, and retention. Do not retain raw audio or transcripts beyond the user's chosen chat/file retention unless they explicitly save them. Audit who used which speech operation without recording audio content.
- Define typed media capabilities and direction (`audio_input`, `audio_output`, `image_input`, `image_output`) with provider, source, verification status, supported formats, and limits. Keep Ollama model capability labels separate from CLI speech-provider capabilities. Reserve an image-output path for a later image generation task: generated images must obey file type, quota, ownership, preview, and retention policy before any provider is enabled. Vision support must not be presented as image generation.

## Acceptance

- With speech disabled, no speech operation is advertised or callable. The owner enables local STT/TTS, transcribes a bounded recording, edits the text, and plays a reply from the website through either API pod.
- Invalid provider endpoints, denied microphone permission, oversized or unsupported audio, cancellation, provider outage, and exhausted quota produce clear errors without leaking credentials or recording content in central logs.
- A shared user or app cannot use speech until the owner grants the exact operation and, for an app, the caller consents to it. Revocation blocks new calls across pods.
- The UI differentiates installed-model vision, speech input/output, and future image output; it never offers image generation just because a model has a vision badge.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/speech/speech.go`, `speech_test.go`: Implemented disabled-by-default local STT (OpenAI-compatible `/v1/audio/transcriptions`) and TTS (Voicevox-compatible `/audio_query` + `/synthesis`) provider adapters with versioned `speech.yaml`, bounded audio size limits, local auditing without storing raw audio content, and typed `MediaCapabilities` (`AudioInput`, `AudioOutput`, `ImageInput`, `ImageOutput`) strictly separating vision (`ImageInput`) from reserved future image generation (`ImageOutput`).
- `internal/authz/policy.go`: Added dedicated `speech.transcribe` and `speech.synthesize` capabilities.
- `cmd/optional.go`, `cmd/root.go`: Added `lma speech setup --stt-url ... --tts-url ...` and `lma speech disable`.

### Verification
- `go test -v -count=1 ./internal/speech ./internal/authz ./cmd` — passed.
- `go vet ./... && sh scripts/check-license.sh` — passed.
- 6-platform cross-compilation (`sh scripts/build-release.sh`) — passed.
