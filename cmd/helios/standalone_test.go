package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/navigation"
	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStandaloneCLIAndMCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	base := t.TempDir()
	binary := filepath.Join(base, "helios")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	t.Setenv("HOME", base)
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "HOME="+base, "XDG_CONFIG_HOME="+filepath.Join(base, "config"), "XDG_CACHE_HOME="+filepath.Join(base, "cache"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "HELIOS_LSP_HELPER=1")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "price.go"), []byte("package example\nfunc Price() int { return 10 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "price.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(base, "drey")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec "+strconv.Quote(exe)+" -test.run=^TestLSPHelper$ -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	config = filepath.Join(config, "helios")
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	machine := fmt.Sprintf(`{"drey":%q,"config":%q,"runtime_dir":%q}`, fake, filepath.Join(base, "drey.toml"), filepath.Join(base, "runtime"))
	if err := os.WriteFile(filepath.Join(config, "lsp.json"), []byte(machine), 0600); err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = env
		cmd.Dir = base
		return cmd
	}
	q := research.VectorQuery{Question: "price"}
	input, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	cli := command("vector", "--repo", repo)
	cli.Stdin = bytes.NewReader(input)
	out, err := cli.Output()
	if err != nil {
		t.Fatal(err)
	}
	var cliResult research.VectorResult
	if err := json.Unmarshal(out, &cliResult); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: command("mcp", "--repo", repo)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "vector_search", Arguments: q})
	if err != nil || result.IsError {
		t.Fatalf("MCP: %+v %v", result, err)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var mcpResult research.VectorResult
	if err := json.Unmarshal(data, &mcpResult); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliResult, mcpResult) || cliResult.Semantic.Reason != "not_configured" {
		t.Fatalf("CLI=%+v MCP=%+v", cliResult, mcpResult)
	}
	lq := research.LSPQuery{Requests: []navigation.Request{{Op: "symbols", Path: "price.go"}}}
	input, err = json.Marshal(lq)
	if err != nil {
		t.Fatal(err)
	}
	cli = command("lsp", "--repo", repo)
	cli.Stdin = bytes.NewReader(input)
	out, err = cli.Output()
	if err != nil {
		t.Fatal(err)
	}
	var cliLSP research.LSPResult
	if err := json.Unmarshal(out, &cliLSP); err != nil {
		t.Fatal(err)
	}
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "lsp_search", Arguments: lq})
	if err != nil || result.IsError {
		t.Fatalf("MCP: %+v %v", result, err)
	}
	data, err = json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var mcpLSP research.LSPResult
	if err := json.Unmarshal(data, &mcpLSP); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cliLSP, mcpLSP) || len(cliLSP.Results) != 1 || len(cliLSP.Results[0].Hits) != 1 {
		t.Fatalf("CLI=%+v MCP=%+v", cliLSP, mcpLSP)
	}
}
