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
