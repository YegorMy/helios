package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/index"
)

func TestWatchVoyage(t *testing.T) {
	var out bytes.Buffer
	deliver := watchOutput(&out)
	result := index.ObservationResult{Group: index.GroupResult{Remaining: 1}}
	if err := deliver(result); err != nil {
		t.Fatal(err)
	}
	result.EmbeddingTokens = 17
	if err := deliver(result); err != nil {
		t.Fatal(err)
	}
	result.EmbeddingTokens = 0
	if err := deliver(result); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines: %q", out.String())
	}
	var value struct {
		EmbeddingTokens int `json:"embedding_tokens"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &value); err != nil || value.EmbeddingTokens != 17 {
		t.Fatalf("usage: %q %v", lines[1], err)
	}
	failure := errors.New("writer failed")
	if err := watchOutput(failingWatchWriter{failure})(result); !errors.Is(err, failure) {
		t.Fatalf("writer: %v", err)
	}
}

type failingWatchWriter struct{ err error }

func (w failingWatchWriter) Write([]byte) (int, error) { return 0, w.err }
