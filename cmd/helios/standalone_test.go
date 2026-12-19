package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStandaloneCLIAndMCP(t *testing.T) {
	cbm := os.Getenv("HELIOS_TEST_CBM")
	if cbm == "" {
		t.Skip("HELIOS_TEST_CBM not set")
	}
	cbm, err := filepath.Abs(cbm)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	base := t.TempDir()
	binary := filepath.Join(base, "helios")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, ".")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	repo := filepath.Join(base, "repo")
	home := filepath.Join(base, "home")
	cache := filepath.Join(base, "cache")
	cwd := filepath.Join(base, "cwd")
	for _, dir := range []string{repo, home, cache, cwd} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{
		"HOME=" + home,
		"XDG_CACHE_HOME=" + cache,
		"TMPDIR=" + base,
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "--local", "user.name", "Helios Test")
	git("config", "--local", "user.email", "helios@example.invalid")
	source := "package example\n\nfunc Price() int { return 10 }\n\nfunc Total() int {\n    return Price()\n}\n"
	file := filepath.Join(repo, "price.go")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "price.go")
	git("commit", "-qm", "fixture")
	sha := git("rev-parse", "HEAD")
	if err := os.WriteFile(file, []byte(strings.Replace(source, "return Price()", "return 0", 1)), 0600); err != nil {
		t.Fatal(err)
	}

	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = cwd
		cmd.Env = env
		return cmd
	}
	index := command("index", "--repo", repo, "--revision", "HEAD", "--cbm", cbm)
	var indexStderr bytes.Buffer
	index.Stderr = &indexStderr
	out, err := index.Output()
	if err != nil {
		t.Fatalf("index: %v\n%s", err, &indexStderr)
	}
	var indexed struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(out, &indexed); err != nil || indexed.Revision != sha {
		t.Fatalf("index output %q, want revision %s: %v", out, sha, err)
	}

	mcpCmd := command("mcp", "--repo", repo)
	var stderr bytes.Buffer
	mcpCmd.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "standalone-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: mcpCmd}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v\n%s", err, &stderr)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Errorf("MCP close: %v\n%s", err, &stderr)
		}
	}()
	call := func(query research.Query) research.Result {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "research_code", Arguments: query})
		if err != nil {
			t.Fatalf("MCP call: %v\n%s", err, &stderr)
		}
		if result.IsError {
			t.Fatalf("MCP tool error: %+v", result.Content)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var decoded research.Result
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("MCP structured content %s: %v", data, err)
		}
		return decoded
	}
	definition := call(research.Query{Question: "Где определена Price?", Local: true})
	if definition.Graph.Status != "exact" || definition.Graph.Revision != sha ||
		definition.Semantic.Status != "unavailable" || definition.Semantic.Reason != "local" {
		t.Fatalf("definition coverage: %+v", definition)
	}
	var price research.Hit
	for _, hit := range definition.Hits {
		if hit.Path == "price.go" && hit.Symbol == "Price" && hit.Line == 3 && hit.Revision == sha {
			price = hit
		}
	}
	if price.Symbol == "" {
		t.Fatalf("Price definition missing: %+v", definition)
	}
	query := research.Query{Paths: []string{price.Path}, Symbols: []string{price.Symbol}, Relation: "calls", Direction: "incoming", Local: true}
	neighbors := call(query)
	want := research.Result{
		Graph:    research.Coverage{Status: "exact", Revision: sha},
		Semantic: research.Coverage{Status: "unavailable", Reason: "local"},
		Hits: []research.Hit{{
			Path: "price.go", Symbol: "Total", Line: 5, Revision: sha,
			Reasons: []research.Reason{{
				Source: "graph", Kind: "calls", CallLine: 6,
				From: &research.End{Path: "price.go", Symbol: "Total", Line: 5},
				To:   &research.End{Path: "price.go", Symbol: "Price", Line: 3},
			}},
		}},
	}
	if !reflect.DeepEqual(neighbors, want) {
		t.Errorf("MCP incoming calls: got %+v, want %+v", neighbors, want)
	}
	input, err := json.Marshal(query)
	if err != nil {
		t.Fatal(err)
	}
	cli := command("research", "--repo", repo)
	cli.Stdin = bytes.NewReader(input)
	var cliStderr bytes.Buffer
	cli.Stderr = &cliStderr
	out, err = cli.Output()
	if err != nil {
		t.Fatalf("research: %v\n%s", err, &cliStderr)
	}
	var cliResult research.Result
	if err := json.Unmarshal(out, &cliResult); err != nil {
		t.Fatalf("research output %q: %v", out, err)
	}
	if !reflect.DeepEqual(cliResult, neighbors) {
		t.Fatalf("CLI result %+v differs from MCP %+v", cliResult, neighbors)
	}
}
