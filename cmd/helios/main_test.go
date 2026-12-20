package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/research"
)

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"vector", "--help"}, {"graph", "--help"}} {
		var out bytes.Buffer
		if err := run(context.Background(), args, strings.NewReader(""), &out); err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"helios vector --repo DIR", "helios graph --repo DIR", "vector_search and graph_search", "Neither builds an index"} {
			if !strings.Contains(out.String(), part) {
				t.Errorf("%v: missing %q", args, part)
			}
		}
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Usage:"}, {[]string{"unknown"}, "unknown command"},
		{[]string{"vector"}, "--repo is required"}, {[]string{"graph"}, "--repo is required"},
		{[]string{"mcp"}, "--repo is required"}, {[]string{"prepare"}, "--repo is required"},
		{[]string{"index", "--repo", "repo"}, "--cbm is required"},
		{[]string{"watch", "--repo", "repo", "--cbm", "cbm"}, "--worktree is required"},
		{[]string{"graph", "--repo", "repo", "--cbm", "cbm"}, "flag provided but not defined"},
		{[]string{"vector", "--repo", "repo", "extra"}, "unexpected arguments"},
	} {
		var out bytes.Buffer
		err := run(context.Background(), tc.args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
			t.Errorf("%v: output=%q error=%v", tc.args, out.String(), err)
		}
	}
}

func TestCLIExit(t *testing.T) {
	if os.Getenv("HELIOS_CLI_TEST") == "1" {
		os.Args = []string{"helios", "graph"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLIExit$")
	cmd.Env = append(os.Environ(), "HELIOS_CLI_TEST=1", "HOME="+t.TempDir())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "--repo is required") {
		t.Fatalf("exit=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}

func TestIndexAndGraph(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	file := filepath.Join(repo, "app.go")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		t.Helper()
		git("add", "app.go")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
		return git("rev-parse", "HEAD")
	}
	write("package app\n\nfunc Run() {}\n\nfunc Start() { Run() }\n")
	first := commit()
	write("package app\n\nfunc Run() { println(1) }\n\nfunc Start() { Run() }\n")
	head := commit()
	cbm := filepath.Join(base, "fake-cbm")
	script := `#!/bin/sh
case "$3" in
  index_repository) printf '%s\n' '{"project":"fixture"}' ;;
  query_graph)
    case "$*" in
      *DEFINES*) printf '%s\n' '{"rows":[["app.go","Run","3","Function","3"],["app.go","Start","5","Function","5"]]}' ;;
      *CALLS*) printf '%s\n' '{"rows":[["app.go","Start","5","Function","app.go","Run","3","Function","{\"line\":5}"]]}' ;;
      *"MATCH (f:File)"*) printf '%s\n' '{"rows":[["app.go"]]}' ;;
      *) printf '%s\n' '{"rows":[]}' ;;
    esac ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cbm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	invoke := func(command, input string, extra ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		args := append([]string{command, "--repo", repo}, extra...)
		err := run(context.Background(), args, strings.NewReader(input), &out)
		return out.String(), err
	}
	query := func(input string) research.GraphResult {
		t.Helper()
		out, err := invoke("graph", input)
		if err != nil {
			t.Fatalf("graph: %v", err)
		}
		var result research.GraphResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	unavailable := query(`{"symbol":"Run"}`)
	if unavailable.Graph.Reason != "not_indexed" || unavailable.Hits == nil || len(unavailable.Hits) != 0 {
		t.Fatalf("unindexed: %+v", unavailable)
	}
	for _, rev := range []string{first, head} {
		out, err := invoke("index", "", "--cbm", cbm, "--revision", rev)
		var indexed struct {
			Revision string `json:"revision"`
		}
		if err != nil || json.Unmarshal([]byte(out), &indexed) != nil || indexed.Revision != rev {
			t.Fatalf("index %s: %s %v", rev, out, err)
		}
	}
	definition := query(`{"symbol":"Run","revision":"` + first + `"}`)
	if definition.Graph.Revision != first || len(definition.Hits) != 1 || definition.Hits[0].Symbol != "Run" {
		t.Fatalf("definition: %+v", definition)
	}
	for _, tc := range []struct{ symbol, direction, want string }{{"Run", "incoming", "Start"}, {"Start", "outgoing", "Run"}} {
		got := query(`{"symbol":"` + tc.symbol + `","path":"app.go","relation":"calls","direction":"` + tc.direction + `","revision":"` + first + `"}`)
		if len(got.Hits) != 1 || got.Hits[0].Symbol != tc.want || len(got.Hits[0].Reasons) != 1 || got.Hits[0].Reasons[0].CallLine != 5 {
			t.Fatalf("%s: %+v", tc.direction, got)
		}
	}
	comparison := query(`{"before":"` + first + `","revision":"` + head + `"}`)
	if comparison.BeforeGraph == nil || comparison.BeforeGraph.Revision != first || comparison.Graph.Revision != head || len(comparison.Hits) == 0 {
		t.Fatalf("comparison: %+v", comparison)
	}
	var gitChange, graphLink bool
	for _, hit := range comparison.Hits {
		for _, reason := range hit.Reasons {
			gitChange = gitChange || reason.Source == "git"
			graphLink = graphLink || reason.Source == "graph" && reason.Kind == "calls" && reason.CallLine == 5
		}
	}
	if !gitChange || !graphLink {
		t.Fatalf("comparison reasons: %+v", comparison)
	}
	write("package app\n\nfunc Start() {}\n")
	work := query(`{"symbol":"Run","worktree":true}`)
	if work.Graph.Status != "stale" || len(work.Hits) != 0 {
		t.Fatalf("worktree: %+v", work)
	}
	if got := query(`{"symbol":"Run"}`); got.Graph.Revision != head || len(got.Hits) != 1 {
		t.Fatalf("HEAD: %+v", got)
	}
	workComparison := query(`{"before":"` + head + `","worktree":true,"before_shown":{"app.go":[{"start":3,"end":3}]}}`)
	if workComparison.BeforeGraph == nil || workComparison.BeforeGraph.Revision != head || workComparison.Graph.Status != "stale" || len(workComparison.Hits) == 0 {
		t.Fatalf("worktree comparison: %+v", workComparison)
	}
	for _, tc := range []struct{ command, input string }{
		{"graph", ""}, {"graph", "{} {}"}, {"graph", `{"symbol":"Run","question":"Run"}`},
		{"graph", `{"symbol":"Run","local":true}`}, {"graph", `{"symbol":"Run","revison":"HEAD"}`},
		{"graph", `{"symbols":"Run","paths":["app.go"]}`},
		{"vector", `{"question":"Run","symbol":"Run"}`}, {"vector", `{"question":"Run"} {}`},
	} {
		if out, err := invoke(tc.command, tc.input); err == nil || out != "" {
			t.Errorf("%s %s: %q %v", tc.command, tc.input, out, err)
		}
	}
}

func TestConfigPath(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(base, "repo")
	subdir := filepath.Join(repo, "web")
	if err := os.MkdirAll(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"config-path", "--repo", repo}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	path := strings.TrimSuffix(out.String(), "\n")
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256([]byte(common))
	if want := filepath.Join(configDir, "helios", "projects", fmt.Sprintf("%x.json", id)); path != want || out.String() != path+"\n" {
		t.Fatalf("config path=%q want=%q", out.String(), want)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("config-path created settings directory: %v", err)
	}
	for _, command := range []string{"config-path", "graph", "vector"} {
		out.Reset()
		err = run(context.Background(), []string{command, "--repo", subdir}, strings.NewReader("{}"), &out)
		if err == nil || !strings.Contains(err.Error(), "checkout root") || out.Len() != 0 {
			t.Fatalf("%s subdirectory: output=%q error=%v", command, out.String(), err)
		}
	}
}
