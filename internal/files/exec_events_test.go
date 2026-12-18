package files

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestUploadAfterFileCountLimitRaised(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "files")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "existing.txt"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.RootDir, cfg.AuditLogPath = root, filepath.Join(base, "audit.jsonl")
	cfg.MaxFileCount = 2
	cfg.AllowWrite = true
	sb, err := NewSandbox(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	entry, err := sb.Upload(ActorContext{UserID: "user", ConnectorID: "connector"}, "new.txt", 8, strings.NewReader("uploaded"))
	if err != nil {
		t.Fatal(err)
	}
	if entry.Path != "new.txt" {
		t.Fatalf("uploaded path = %q", entry.Path)
	}
	got, err := os.ReadFile(filepath.Join(root, "new.txt"))
	if err != nil || !bytes.Equal(got, []byte("uploaded")) {
		t.Fatalf("uploaded bytes = %q, %v", got, err)
	}
}

func TestExecuteEventsSaveSourceAndStreamOutput(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "files")
	bin := filepath.Join(base, "bin")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// A fake Docker binary exercises the transport and source-save path without an image pull.
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf 'first\\n'\nprintf 'second\\n' >&2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := DefaultConfig()
	cfg.RootDir, cfg.AuditLogPath = root, filepath.Join(base, "audit.jsonl")
	cfg.AllowWrite, cfg.ExecuteMode = true, "docker"
	sb, err := NewSandbox(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	var events []ExecuteEvent
	var mu sync.Mutex
	res, err := sb.ExecuteWithEvents(context.Background(), ExecuteRequest{ApprovalToken: "approved", Runtime: "go", Code: "package main\nfunc main() {}\n", SaveSource: true, Actor: ActorContext{UserID: "user", ConnectorID: "connector"}}, func(ev ExecuteEvent) { mu.Lock(); events = append(events, ev); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Stdout, "first") || !strings.Contains(res.Stderr, "second") {
		t.Fatalf("output: %+v", res)
	}
	if !strings.HasSuffix(res.SourceFile, "/main.go") {
		t.Fatalf("source file: %q", res.SourceFile)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(res.SourceFile)))
	if err != nil || string(data) != "package main\nfunc main() {}\n" {
		t.Fatalf("saved source: %q, %v", data, err)
	}
	seen := map[string]bool{}
	for _, ev := range events {
		seen[ev.Type] = true
	}
	if !seen["started"] || !seen["stdout"] || !seen["stderr"] {
		t.Fatalf("events: %+v", events)
	}
	if events[0].Type != "started" {
		t.Fatalf("first event = %q", events[0].Type)
	}

	request, err := json.Marshal(ExecuteRequest{ApprovalToken: "approved", Runtime: "go", Code: "package main\nfunc main() {}\n", SaveSource: true, Stream: true, Actor: ActorContext{UserID: "user", ConnectorID: "connector"}})
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	sb.HandleExecuteStream(context.Background(), &wire, tunnel.StreamEnvelope{RequestID: "request-1"}, 1, request)
	_, header, err := tunnel.ReadStreamHeader(&wire)
	if err != nil || header.ContentType != "application/x-lma-execute-events" {
		t.Fatalf("stream header = %+v, %v", header, err)
	}
	var eventTypes []string
	for {
		chunk, err := tunnel.ReadChunk(&wire, tunnel.MaxChunkBytes)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var event ExecuteEvent
		if err := json.Unmarshal(chunk, &event); err != nil {
			t.Fatal(err)
		}
		eventTypes = append(eventTypes, event.Type)
		if event.Type == "result" && (event.Result == nil || event.Result.SourceFile == "") {
			t.Fatalf("missing source in result: %+v", event)
		}
	}
	if !strings.Contains(strings.Join(eventTypes, ","), "started") || eventTypes[len(eventTypes)-1] != "result" {
		t.Fatalf("wire events = %v", eventTypes)
	}
}

func TestExecuteInlineSourceIsTemporaryByDefault(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "files")
	bin := filepath.Join(base, "bin")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := DefaultConfig()
	cfg.RootDir, cfg.AuditLogPath = root, filepath.Join(base, "audit.jsonl")
	cfg.AllowWrite, cfg.ExecuteMode = true, "docker"
	sb, err := NewSandbox(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	res, err := sb.Execute(context.Background(), ExecuteRequest{
		ApprovalToken: "approved", Runtime: "python_uv", Code: "print('ok')",
		Actor: ActorContext{UserID: "user", ConnectorID: "connector"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.SourceFile != "" {
		t.Fatalf("unexpected saved source: %q", res.SourceFile)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected persistent files: %v", entries)
	}
}
