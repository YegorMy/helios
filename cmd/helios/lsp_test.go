package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/mcpserver"
	"github.com/YegorMy/helios/internal/navigation"
	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLSPHelper(t *testing.T) {
	if os.Getenv("HELIOS_LSP_HELPER") != "1" {
		return
	}
	r := bufio.NewReader(os.Stdin)
	for {
		length := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				os.Exit(0)
			}
			if line == "\r\n" {
				break
			}
			fmt.Sscanf(line, "Content-Length: %d", &length)
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			os.Exit(1)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		var result string
		switch msg.Method {
		case "initialize":
			result = `{"capabilities":{"documentSymbolProvider":true}}`
		case "textDocument/documentSymbol":
			result = `[{"name":"Price","kind":12,"range":{"start":{"line":1,"character":5},"end":{"line":1,"character":10}},"selectionRange":{"start":{"line":1,"character":5},"end":{"line":1,"character":10}}}]`
		case "shutdown":
			result = "null"
		case "exit":
			os.Exit(0)
		default:
			continue
		}
		response := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, msg.ID, result)
		fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(response), response)
	}
}

type rejectTransport struct{ calls int }

func (r *rejectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls++
	return nil, fmt.Errorf("unexpected provider request")
}

func TestLSPCLIAndMCP(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("HELIOS_LSP_HELPER", "1")
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %s %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "price.go"), []byte("package example\nfunc Price() int { return 10 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "price.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	sha := git("rev-parse", "HEAD")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(base, "drey")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec "+strconv.Quote(exe)+" -test.run=^TestLSPHelper$ -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	userConfig, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(userConfig, "helios")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	machine := fmt.Sprintf(`{"drey":%q,"config":%q,"runtime_dir":%q}`, fake, filepath.Join(base, "drey.toml"), filepath.Join(base, "runtime"))
	if err := os.WriteFile(filepath.Join(configDir, "lsp.json"), []byte(machine), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	path, err := index.ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"source_root":"web","semantic":{"invalid":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	transport := &rejectTransport{}
	old := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = old })
	q := research.LSPQuery{Requests: []navigation.Request{{Op: "symbols", Path: "price.go"}}}
	input, _ := json.Marshal(q)
	var out bytes.Buffer
	if err := run(ctx, []string{"lsp", "--repo", repo}, bytes.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	var cli research.LSPResult
	if err := json.Unmarshal(out.Bytes(), &cli); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	server := mcpserver.New(func(ctx context.Context, q research.VectorQuery) (research.VectorResult, error) {
		return research.Vector(ctx, q, store)
	}, func(ctx context.Context, q research.LSPQuery) (research.LSPResult, error) {
		return research.LSP(ctx, q, store)
	})
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	answer, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "lsp_search", Arguments: q})
	if err != nil || answer.IsError {
		t.Fatalf("MCP: %+v %v", answer, err)
	}
	data, _ := json.Marshal(answer.StructuredContent)
	var got research.LSPResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cli, got) || cli.Revision != sha || cli.Server != "gopls" || len(cli.Results) != 1 || cli.Results[0].Status != "ok" || len(cli.Results[0].Hits) != 1 || cli.Results[0].Hits[0].Symbol != "Price" || cli.Snapshot.SourceRoot != "." || transport.calls != 0 {
		t.Fatalf("CLI=%+v MCP=%+v provider calls=%d", cli, got, transport.calls)
	}
	if err := os.WriteFile(filepath.Join(repo, "price.go"), []byte("package example\nfunc Price() int { return 20 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	q.Worktree = true
	work, err := research.LSP(ctx, q, store)
	if err != nil || !work.Worktree || work.Revision != sha || work.Snapshot.Digest == cli.Snapshot.Digest || transport.calls != 0 {
		t.Fatalf("worktree=%+v err=%v provider calls=%d", work, err, transport.calls)
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	_, err = research.LSP(expired, q, store)
	if !errors.Is(err, context.DeadlineExceeded) || strings.Count(err.Error(), "increase lsp.timeout_ms") != 1 || transport.calls != 0 {
		t.Fatalf("deadline=%v provider calls=%d", err, transport.calls)
	}
}
