package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/research"
)

func TestHelp(t *testing.T) {
	const want = "Usage:\n  helios index --repo DIR --cbm PATH [--revision REV]\n  helios research --repo DIR\n  helios mcp --repo DIR\n\nIndex a Git commit (default: HEAD). Research reads a JSON query from stdin.\nMCP serves research_code over stdio. Neither search command builds an index.\n"
	for _, args := range [][]string{{"--help"}, {"research", "--help"}} {
		var out bytes.Buffer
		if err := run(context.Background(), args, strings.NewReader(""), &out); err != nil || out.String() != want {
			t.Errorf("%v: output=%q error=%v", args, out.String(), err)
		}
	}
}

func TestInvalidArguments(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{nil, "Usage:"},
		{[]string{"unknown"}, "unknown command"},
		{[]string{"index"}, "--repo is required"},
		{[]string{"research"}, "--repo is required"},
		{[]string{"mcp"}, "--repo is required"},
		{[]string{"index", "--repo", "repo"}, "--cbm is required"},
		{[]string{"research", "--repo", "repo", "--cbm", "cbm"}, "flag provided but not defined"},
		{[]string{"mcp", "--repo", "repo", "--revision", "HEAD"}, "flag provided but not defined"},
		{[]string{"research", "--repo", "repo", "extra"}, "unexpected arguments"},
	}
	for _, tt := range tests {
		var out bytes.Buffer
		err := run(context.Background(), tt.args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), tt.want) || out.Len() != 0 {
			t.Errorf("%v: output=%q error=%v; want %q", tt.args, out.String(), err, tt.want)
		}
	}
}

func TestCLIExit(t *testing.T) {
	if os.Getenv("HELIOS_CLI_TEST") == "1" {
		os.Args = []string{"helios", "research"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLIExit$")
	cmd.Env = append(os.Environ(), "HELIOS_CLI_TEST=1", "HOME="+t.TempDir())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "--repo is required") {
		t.Fatalf("exit=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}

func TestIndexAndResearch(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, output, err)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "app.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "first")
	first := git("rev-parse", "HEAD")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-qm", "second")
	head := git("rev-parse", "HEAD")

	cbm := filepath.Join(base, "fake-cbm")
	script := `#!/bin/sh
case "$3" in
  index_repository) printf '%s\n' '{"project":"fixture"}' ;;
  query_graph)
    case "$*" in
      *DEFINES*) printf '%s\n' '{"rows":[["app.go","Run","3","Function"]]}' ;;
      *"MATCH (f:File)"*) printf '%s\n' '{"rows":[["app.go"]]}' ;;
      *) printf '%s\n' '{"rows":[]}' ;;
    esac ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cbm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	invoke := func(args []string, input string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(context.Background(), args, strings.NewReader(input), &out)
		return out.String(), err
	}
	query := func(input string) research.Result {
		t.Helper()
		out, err := invoke([]string{"research", "--repo", repo}, input)
		if err != nil {
			t.Fatalf("research: %v", err)
		}
		var result research.Result
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("research JSON %q: %v", out, err)
		}
		return result
	}
	unavailable := query(`{"symbols":["Run"],"local":true}`)
	if unavailable.Graph.Status != "unavailable" || unavailable.Graph.Reason != "not_indexed" || unavailable.Graph.Revision != head {
		t.Fatalf("unindexed: %+v", unavailable)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cache, "helios")); !os.IsNotExist(err) {
		t.Fatalf("research created cache or stat failed: %v", err)
	}
	out, err := invoke([]string{"index", "--repo", repo, "--cbm", "fake-cbm", "--revision", first}, "")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	var indexed struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal([]byte(out), &indexed); err != nil || indexed.Revision != first {
		t.Fatalf("index JSON %q: %v", out, err)
	}
	result := query(`{"symbols":["Run"],"revision":"` + first + `","local":true}`)
	if result.Graph.Status != "exact" || result.Graph.Revision != first || len(result.Hits) != 1 || result.Hits[0].Symbol != "Run" || result.Semantic.Reason != "local" {
		t.Fatalf("indexed search: %+v", result)
	}
	missing := query(`{"symbols":["Missing"],"revision":"` + first + `"}`)
	if missing.Graph.Status != "exact" || len(missing.Hits) != 0 {
		t.Fatalf("no matches: %+v", missing)
	}
	out, err = invoke([]string{"index", "--repo", repo, "--cbm", "fake-cbm"}, "")
	if err != nil {
		t.Fatalf("index HEAD: %v", err)
	}
	if err := json.Unmarshal([]byte(out), &indexed); err != nil || indexed.Revision != head {
		t.Fatalf("index HEAD JSON %q: %v", out, err)
	}
	for _, input := range []string{"", "{", "{} {}", `{"symbols":["Run"]} trailing`, `{}`} {
		out, err := invoke([]string{"research", "--repo", repo}, input)
		if err == nil || out != "" {
			t.Errorf("input %q: output=%q error=%v", input, out, err)
		}
	}
}
