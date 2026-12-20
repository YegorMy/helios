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
	"reflect"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/research"
)

func TestHelp(t *testing.T) {
	const want = "Usage:\n  helios config-path --repo DIR\n  helios cleanup --repo DIR [--execute]\n  helios index --repo DIR --cbm PATH [--revision REV]\n  helios prepare --repo DIR [--code-chunk PATH]\n  helios watch --repo DIR --cbm PATH --worktree DIR [--worktree DIR ...] [--code-chunk PATH]\n  helios research --repo DIR\n  helios mcp --repo DIR\n\nconfig-path prints the location of this project's optional JSON settings.\nCleanup prints a plan. Only --execute applies it.\n\nIndex a Git commit (default: HEAD). Research reads a JSON query from stdin.\nPrepare the semantic base at base_ref using the configured embedder. For code, pass the supplied code-chunk index.mjs.\nWatch the configured base and selected worktrees until interrupted. Prints JSON lines.\nMCP serves research_code over stdio. Neither search command builds an index.\n"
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
		{[]string{"prepare"}, "--repo is required"},
		{[]string{"watch"}, "--repo is required"},
		{[]string{"research"}, "--repo is required"},
		{[]string{"mcp"}, "--repo is required"},
		{[]string{"config-path"}, "--repo is required"},
		{[]string{"index", "--repo", "repo"}, "--cbm is required"},
		{[]string{"watch", "--repo", "repo"}, "--cbm is required"},
		{[]string{"watch", "--repo", "repo", "--cbm", "cbm"}, "--worktree is required"},
		{[]string{"watch", "--repo", "repo", "--cbm", "cbm", "--worktree", ""}, "--worktree must not be empty"},
		{[]string{"research", "--repo", "repo", "--cbm", "cbm"}, "flag provided but not defined"},
		{[]string{"prepare", "--repo", "repo", "--cbm", "cbm"}, "flag provided but not defined"},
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
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, output, err)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\nfunc Run() {}\n\nfunc Start() { Run() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "app.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "first")
	first := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\nfunc Run() { println(1) }\n\nfunc Start() { Run() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "app.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "second")
	head := git("rev-parse", "HEAD")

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
	if unavailable.Graph.Status != "unavailable" || unavailable.Graph.Reason != "not_indexed" || unavailable.Graph.Revision != head ||
		unavailable.Semantic.Reason != "local" || unavailable.Hits == nil || len(unavailable.Hits) != 0 {
		t.Fatalf("unindexed: %+v", unavailable)
	}
	unindexedFile := filepath.Join(repo, "worker.go")
	if err := os.WriteFile(unindexedFile, []byte("package app\n\nfunc Worker() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	unindexedName := query(`{"question":"Worker","worktree":true,"local":true}`)
	if unindexedName.Graph.Reason != "not_indexed" || !reflect.DeepEqual(unindexedName.Hits, []research.Hit{{
		Path: "worker.go", Line: 3, Revision: head, Worktree: true, Reasons: []research.Reason{{Source: "patch", Kind: "mention"}},
	}}) {
		t.Fatalf("unindexed name: %+v", unindexedName)
	}
	if err := os.Remove(unindexedFile); err != nil {
		t.Fatal(err)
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
	shown := query(`{"question":"Run","revision":"` + first + `","local":true,"shown":{"app.go":[{"start":3,"end":3}]}}`)
	want := []research.Hit{{
		Path: "app.go", Line: 5, Symbol: "Start", Revision: first,
		Reasons: []research.Reason{{
			Source: "graph", Kind: "calls", CallLine: 5,
			From: &research.End{Path: "app.go", Symbol: "Start", Line: 5},
			To:   &research.End{Path: "app.go", Symbol: "Run", Line: 3},
		}},
	}}
	if shown.Graph.Status != "exact" || shown.Graph.Revision != first || shown.Semantic.Reason != "local" || !reflect.DeepEqual(shown.Hits, want) {
		t.Fatalf("shown: %+v, want hits %+v", shown, want)
	}
	missing := query(`{"symbols":["Missing"],"revision":"` + first + `"}`)
	if missing.Graph.Status != "exact" || missing.Graph.Revision != first || missing.Hits == nil || len(missing.Hits) != 0 {
		t.Fatalf("no matches: %+v", missing)
	}
	files, err := os.ReadDir(filepath.Join(cache, "helios"))
	if err != nil || len(files) != 1 {
		t.Fatalf("graph cache files=%v err=%v", files, err)
	}
	firstGraph := filepath.Join(cache, "helios", files[0].Name())
	out, err = invoke([]string{"index", "--repo", repo, "--cbm", "fake-cbm"}, "")
	if err != nil {
		t.Fatalf("index HEAD: %v", err)
	}
	if err := json.Unmarshal([]byte(out), &indexed); err != nil || indexed.Revision != head {
		t.Fatalf("index HEAD JSON %q: %v", out, err)
	}
	worker := filepath.Join(repo, "worker.go")
	if err := os.WriteFile(worker, []byte("package app\n\nfunc Worker() { Run(); Run() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	workQuestion := query(`{"question":"Run","worktree":true,"local":true}`)
	wantWorkQuestion := []research.Hit{
		{Path: "app.go", Line: 3, Symbol: "Run", Revision: head, Worktree: true, Reasons: []research.Reason{{Source: "graph", Kind: "definition"}}},
		{Path: "worker.go", Line: 3, Revision: head, Worktree: true, Reasons: []research.Reason{{Source: "patch", Kind: "mention"}}},
		{Path: "app.go", Line: 5, Symbol: "Start", Revision: head, Worktree: true, Reasons: []research.Reason{{
			Source: "graph", Kind: "calls", CallLine: 5,
			From: &research.End{Path: "app.go", Symbol: "Start", Line: 5},
			To:   &research.End{Path: "app.go", Symbol: "Run", Line: 3},
		}}},
	}
	if workQuestion.BeforeGraph != nil ||
		workQuestion.Graph != (research.Coverage{Status: "stale", Revision: head, Reason: "worktree_changes"}) ||
		workQuestion.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) ||
		!reflect.DeepEqual(workQuestion.Hits, wantWorkQuestion) {
		t.Fatalf("worktree question: %+v, want %+v", workQuestion, wantWorkQuestion)
	}
	for _, input := range []string{
		`{"question":"Worker","worktree":true,"local":true}`,
		`{"question":"Where is Run used?","worktree":true,"local":true}`,
	} {
		result := query(input)
		found := 0
		for _, hit := range result.Hits {
			if hit.Path == "worker.go" && hit.Line == 3 && hit.Symbol == "" &&
				reflect.DeepEqual(hit.Reasons, []research.Reason{{Source: "patch", Kind: "mention"}}) {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("%s: %+v", input, result)
		}
	}
	for _, input := range []string{
		`{"question":"Where is Worker used?","worktree":true,"local":true}`,
		`{"question":"un","worktree":true,"local":true}`,
		`{"question":"worker.go","worktree":true,"local":true}`,
		`{"question":"Run","paths":["app.go"],"worktree":true,"local":true}`,
		`{"question":"Run","worktree":true,"local":true,"shown":{"worker.go":[{"start":3,"end":3}]}}`,
	} {
		for _, hit := range query(input).Hits {
			for _, reason := range hit.Reasons {
				if reason.Source == "patch" && reason.Kind == "mention" {
					t.Fatalf("unexpected mention for %s: %+v", input, hit)
				}
			}
		}
	}
	nameComparison := query(`{"before":"` + head + `","worktree":true,"local":true,"shown":{"worker.go":[{"start":3,"end":3}]}}`)
	wantNameComparison := []research.Hit{{
		Path: "app.go", Line: 3, Symbol: "Run", Revision: head, Worktree: true,
		Reasons: []research.Reason{{Source: "patch", Kind: "name", From: &research.End{Path: "worker.go", Line: 3}}},
	}}
	if nameComparison.BeforeGraph == nil || *nameComparison.BeforeGraph != (research.Coverage{Status: "exact", Revision: head}) ||
		nameComparison.Graph != (research.Coverage{Status: "stale", Revision: head, Reason: "worktree_changes"}) ||
		nameComparison.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) ||
		!reflect.DeepEqual(nameComparison.Hits, wantNameComparison) {
		t.Fatalf("name comparison: %+v, want %+v", nameComparison, wantNameComparison)
	}
	if err := os.Remove(worker); err != nil {
		t.Fatal(err)
	}
	call := research.Reason{
		Source: "graph", Kind: "calls", CallLine: 5,
		From: &research.End{Path: "app.go", Symbol: "Start", Line: 5},
		To:   &research.End{Path: "app.go", Symbol: "Run", Line: 3},
	}
	comparison := query(`{"before":"` + first + `","local":true,"before_shown":{"app.go":[{"start":3,"end":3}]}}`)
	wantComparison := []research.Hit{
		{Path: "app.go", Line: 5, Symbol: "Start", Revision: first, Reasons: []research.Reason{call}},
		{Path: "app.go", Line: 5, Symbol: "Start", Revision: head, Reasons: []research.Reason{call}},
		{Path: "app.go", Line: 3, EndLine: 3, Revision: head, Reasons: []research.Reason{{Source: "git", Kind: "modified"}}},
	}
	if comparison.BeforeGraph == nil || *comparison.BeforeGraph != (research.Coverage{Status: "exact", Revision: first}) ||
		comparison.Graph != (research.Coverage{Status: "exact", Revision: head}) ||
		comparison.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) ||
		!reflect.DeepEqual(comparison.Hits, wantComparison) {
		t.Fatalf("commit comparison: %+v, want %+v", comparison, wantComparison)
	}
	t.Logf("commit comparison: %+v", comparison)
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\nfunc Run() { println(2) }\n\nfunc Start() { Run() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	workComparison := query(`{"before":"` + head + `","worktree":true,"local":true,"shown":{"app.go":[{"start":3,"end":3}]}}`)
	wantWorkComparison := []research.Hit{
		{Path: "app.go", Line: 5, Symbol: "Start", Revision: head, Reasons: []research.Reason{call}},
		{Path: "app.go", Line: 3, EndLine: 3, Revision: head, Reasons: []research.Reason{{Source: "git", Kind: "modified"}}},
	}
	if workComparison.BeforeGraph == nil || *workComparison.BeforeGraph != (research.Coverage{Status: "exact", Revision: head}) ||
		workComparison.Graph != (research.Coverage{Status: "stale", Revision: head, Reason: "worktree_changes"}) ||
		workComparison.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) ||
		!reflect.DeepEqual(workComparison.Hits, wantWorkComparison) {
		t.Fatalf("worktree comparison: %+v, want %+v", workComparison, wantWorkComparison)
	}
	t.Logf("worktree comparison: %+v", workComparison)
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\nfunc Start() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	work := query(`{"question":"Run","worktree":true,"local":true}`)
	if work.Graph != (research.Coverage{Status: "stale", Revision: head, Reason: "worktree_changes"}) ||
		work.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) || len(work.Hits) != 0 {
		t.Fatalf("worktree: %+v", work)
	}
	headResult := query(`{"question":"Run","local":true}`)
	wantHead := []research.Hit{
		{Path: "app.go", Line: 3, Symbol: "Run", Revision: head, Reasons: []research.Reason{{Source: "graph", Kind: "definition"}}},
		{Path: "app.go", Line: 5, Symbol: "Start", Revision: head, Reasons: []research.Reason{{
			Source: "graph", Kind: "calls", CallLine: 5,
			From: &research.End{Path: "app.go", Symbol: "Start", Line: 5},
			To:   &research.End{Path: "app.go", Symbol: "Run", Line: 3},
		}}},
	}
	if headResult.Graph != (research.Coverage{Status: "exact", Revision: head}) ||
		headResult.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) || !reflect.DeepEqual(headResult.Hits, wantHead) {
		t.Fatalf("HEAD: %+v, want %+v", headResult, wantHead)
	}
	if err := os.WriteFile(firstGraph, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = invoke([]string{"research", "--repo", repo}, `{"symbols":["Run"],"revision":"`+first+`"}`)
	if err != nil {
		t.Fatalf("research damaged graph: %v", err)
	}
	var damaged research.Result
	if err := json.Unmarshal([]byte(out), &damaged); err != nil {
		t.Fatalf("damaged graph JSON %q: %v", out, err)
	}
	if damaged.Graph.Status != "unavailable" || damaged.Graph.Revision != first ||
		!strings.Contains(damaged.Graph.Reason, "parse graph snapshot") ||
		damaged.Semantic.Status != "unavailable" || damaged.Semantic.Reason != "not_configured" ||
		damaged.Hits == nil || len(damaged.Hits) != 0 {
		t.Fatalf("damaged graph: %s", out)
	}
	out, err = invoke([]string{"research", "--repo", repo}, `{"symbols":["Run"],"revision":"no-such-revision"}`)
	if err == nil || out != "" {
		t.Fatalf("unknown revision: output=%q error=%v", out, err)
	}
	for _, input := range []string{"", "{", "{} {}", `{"symbols":["Run"]} trailing`, `{}`, `{"symbols":["Run"],"revison":"HEAD"}`} {
		out, err := invoke([]string{"research", "--repo", repo}, input)
		if err == nil || out != "" {
			t.Errorf("input %q: output=%q error=%v", input, out, err)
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
	if !strings.HasPrefix(path, filepath.Join(configDir, "helios", "projects")+string(filepath.Separator)) || out.String() != path+"\n" {
		t.Fatalf("config-path output: %q", out.String())
	}
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256([]byte(common))
	if want := filepath.Join(configDir, "helios", "projects", fmt.Sprintf("%x.json", id)); path != want {
		t.Fatalf("config path=%q want=%q", path, want)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("config-path created settings directory: %v", err)
	}
	for _, command := range []string{"config-path", "research"} {
		out.Reset()
		err = run(context.Background(), []string{command, "--repo", subdir}, strings.NewReader("{}"), &out)
		if err == nil || !strings.Contains(err.Error(), "checkout root") || out.Len() != 0 {
			t.Fatalf("%s subdirectory: output=%q error=%v", command, out.String(), err)
		}
	}
}
