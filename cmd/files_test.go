package cmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPromptLineCancelAndQuit(t *testing.T) {
	// 1. Typing 'q' or 'quit' cancels setup.
	for _, input := range []string{"q\n", "Q\n", "quit\n"} {
		var out bytes.Buffer
		_, err := promptLine(context.Background(), bufio.NewReader(strings.NewReader(input)), &out, "Prompt: ")
		if !errors.Is(err, errSetupCanceled) {
			t.Fatalf("input %q: got err=%v, want errSetupCanceled", input, err)
		}
	}

	// 2. EOF (Ctrl+D) cancels setup.
	var eofOut bytes.Buffer
	_, err := promptLine(context.Background(), bufio.NewReader(strings.NewReader("")), &eofOut, "Prompt: ")
	if !errors.Is(err, errSetupCanceled) {
		t.Fatalf("EOF: got err=%v, want errSetupCanceled", err)
	}

	// 3. Context cancellation (Ctrl+C) interrupts a blocking read immediately.
	pr, pw := io.Pipe()
	defer pw.Close()
	defer pr.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var cancelOut bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := promptLine(ctx, bufio.NewReader(pr), &cancelOut, "Prompt: ")
		done <- err
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, errSetupCanceled) {
			t.Fatalf("context cancel: got err=%v, want errSetupCanceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("promptLine did not unblock on context cancellation")
	}
}

func TestParseAndFormatHumanBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"512MB", 512 * 1024 * 1024},
		{"2GB", 2 * 1024 * 1024 * 1024},
		{"1.5 GiB", int64(1.5 * 1024 * 1024 * 1024)},
		{"25M", 25 * 1024 * 1024},
		{"100KB", 100 * 1024},
		{"1048576", 1048576},
	}
	for _, tc := range cases {
		got, err := ParseHumanBytes(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseHumanBytes(%q) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseHumanBytes("0GB"); err == nil {
		t.Fatal("expected error for 0GB")
	}
	if _, err := ParseHumanBytes("10XB"); err == nil {
		t.Fatal("expected error for unknown unit")
	}
	if got := FormatHumanBytes(512 * 1024 * 1024); got != "512 MB" {
		t.Fatalf("FormatHumanBytes(512MB) = %q, want 512 MB", got)
	}
	if got := FormatHumanBytes(2 * 1024 * 1024 * 1024); got != "2 GB" {
		t.Fatalf("FormatHumanBytes(2GB) = %q, want 2 GB", got)
	}
}
