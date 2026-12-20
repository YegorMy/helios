package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/research"
	"github.com/YegorMy/helios/internal/semantic"
)

func TestPrepareSemanticBase(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(root, "repo")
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
	git("symbolic-ref", "HEAD", "refs/heads/base")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		t.Helper()
		git("add", "a.md")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
		return git("rev-parse", "HEAD")
	}
	write("first line\nold second\n")
	a := commit()
	ctx := context.Background()
	invoke := func(command, input string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(ctx, []string{command, "--repo", repo}, strings.NewReader(input), &out); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		return out.String()
	}
	config := strings.TrimSpace(invoke("config-path", ""))
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Revision string `json:"revision"`
		Found    int    `json:"found"`
		New      int    `json:"new"`
	}
	prepare := func() response {
		t.Helper()
		var result response
		if err := json.Unmarshal([]byte(invoke("prepare", "")), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := prepare(); got.Revision != a || got.Found != 0 || got.New != 2 {
		t.Fatalf("first: %+v", got)
	}
	write("first line\nnew second\n")
	b := commit()
	write("first line\nworking edit\n")
	if got := prepare(); got.Revision != b || got.Found != 1 || got.New != 1 {
		t.Fatalf("second: %+v", got)
	}
	if got := prepare(); got.Revision != b || got.Found != 0 || got.New != 0 {
		t.Fatalf("unchanged: %+v", got)
	}
	vector := func(input string) research.VectorResult {
		t.Helper()
		var result research.VectorResult
		if err := json.Unmarshal([]byte(invoke("vector", input)), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := vector(`{"question":"new second first","revision":"` + b + `"}`)
	if result.Semantic.Status != "exact" || result.Semantic.Revision != b || len(result.Hits) != 2 || result.Hits[0].Line != 2 || result.Hits[1].Line != 1 {
		t.Fatalf("vector: %+v", result)
	}
	for _, hit := range result.Hits {
		if hit.Revision != b || len(hit.Reasons) != 1 || hit.Reasons[0].Source != "semantic" || hit.Reasons[0].Kind != "similarity" {
			t.Fatalf("hit: %+v", hit)
		}
	}
	shown := vector(`{"question":"new second first","revision":"` + b + `","shown":{"a.md":[{"start":2,"end":2}]}}`)
	if len(shown.Hits) != 1 || shown.Hits[0].Line != 1 {
		t.Fatalf("shown: %+v", shown)
	}
	stale := vector(`{"question":"new second first","revision":"` + a + `"}`)
	if stale.Semantic.Status != "base_only" || len(stale.Hits) != 0 {
		t.Fatalf("old revision: %+v", stale)
	}
	var comparison research.GraphResult
	if err := json.Unmarshal([]byte(invoke("graph", `{"before":"`+a+`","revision":"`+b+`"}`)), &comparison); err != nil {
		t.Fatal(err)
	}
	if comparison.BeforeGraph == nil || comparison.BeforeGraph.Revision != a || comparison.Graph.Revision != b || len(comparison.Hits) == 0 {
		t.Fatalf("comparison: %+v", comparison)
	}
	for _, hit := range comparison.Hits {
		for _, reason := range hit.Reasons {
			if reason.Source == "semantic" {
				t.Fatalf("comparison: %+v", comparison)
			}
		}
	}
	git("checkout", "-qb", "topic", b)
	write("branch unique fragment\n")
	c := commit()
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		t.Fatal(err)
	}
	dbPath, _, err := store.Storage()
	if err != nil {
		t.Fatal(err)
	}
	db, err := catalog.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	embedder, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UpdateSemanticRef(ctx, db, "refs/heads/topic", t.Name(), "", *profile, embedder.Embed); err != nil {
		t.Fatal(err)
	}
	branch := vector(`{"question":"branch unique fragment","ref":"refs/heads/topic"}`)
	if branch.Semantic.Status != "exact" || branch.Semantic.Revision != c || len(branch.Hits) != 1 || branch.Hits[0].Revision != c {
		t.Fatalf("ref: %+v", branch)
	}
	write("uncommitted edit\n")
	_, published, err := store.UpdateSemanticWorktree(ctx, db, t.Name(), "", *profile, embedder.Embed)
	if err != nil {
		t.Fatal(err)
	}
	work := vector(`{"question":"uncommitted edit","worktree":true}`)
	if published.ContentDigest == "" || work.Semantic.Status != "exact" || work.Semantic.Revision != c || work.Semantic.IndexedDigest != published.ContentDigest || len(work.Hits) != 1 || !work.Hits[0].Worktree {
		t.Fatalf("worktree: %+v", work)
	}
}
