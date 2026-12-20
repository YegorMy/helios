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
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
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
	commit := func(message string) string {
		t.Helper()
		git("add", "a.md")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", message)
		return git("rev-parse", "HEAD")
	}
	write("first line\nold second\n")
	a := commit("A")
	ctx := context.Background()
	invoke := func(args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(ctx, args, strings.NewReader(""), &out)
		return out.String(), err
	}
	path, err := invoke("config-path", "--repo", repo)
	if err != nil {
		t.Fatal(err)
	}
	config := strings.TrimSpace(path)
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Revision        string `json:"revision"`
		Found           int    `json:"found"`
		New             int    `json:"new"`
		EstimatedTokens int    `json:"estimated_tokens"`
		EmbeddingTokens int    `json:"embedding_tokens"`
	}
	prepare := func() response {
		t.Helper()
		out, err := invoke("prepare", "--repo", repo)
		if err != nil {
			t.Fatalf("prepare: output=%q err=%v", out, err)
		}
		var result response
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("prepare JSON %q: %v", out, err)
		}
		t.Logf("prepare: %s", strings.TrimSpace(out))
		return result
	}
	first := prepare()
	if first.Revision != a || first.Found != 0 || first.New != 2 || first.EstimatedTokens <= 0 {
		t.Fatalf("first: %+v", first)
	}
	write("first line\nnew second\n")
	b := commit("B")
	write("first line\nworking edit\n")
	second := prepare()
	if second.Revision != b || second.Found != 1 || second.New != 1 || second.EstimatedTokens <= 0 {
		t.Fatalf("second: %+v", second)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := store.SemanticProfile()
	if err != nil || profile == nil {
		t.Fatalf("profile=%+v err=%v", profile, err)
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
	view, err := db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != b {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	var texts []string
	err = db.Walk(ctx, view.FamilyID, "", func(o semantic.Occurrence, vector []float32) error {
		texts = append(texts, o.Text)
		return nil
	})
	if err != nil || !reflect.DeepEqual(texts, []string{"first line", "new second"}) {
		t.Fatalf("walk=%q err=%v", texts, err)
	}
	t.Logf("walk: %q", texts)
	unchanged := prepare()
	if unchanged != (response{Revision: b}) {
		t.Fatalf("unchanged: %+v", unchanged)
	}

	query := func(input string) research.Result {
		t.Helper()
		var out bytes.Buffer
		err := run(ctx, []string{"research", "--repo", repo}, strings.NewReader(input), &out)
		if err != nil {
			t.Fatalf("research: output=%q err=%v", out.String(), err)
		}
		var result research.Result
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("research JSON %q: %v", out.String(), err)
		}
		t.Logf("research %s: %s", input, strings.TrimSpace(out.String()))
		return result
	}
	result := query(`{"question":"new second first","revision":"` + b + `"}`)
	if result.Graph != (research.Coverage{Status: "unavailable", Revision: b, Reason: "not_indexed"}) ||
		result.Semantic != (research.Coverage{Status: "exact", Revision: b}) {
		t.Fatalf("coverage: %+v", result)
	}
	want := []research.Hit{
		{Path: "a.md", Line: 2, EndLine: 2, Revision: b, Reasons: []research.Reason{{Source: "semantic", Kind: "similarity"}}},
		{Path: "a.md", Line: 1, EndLine: 1, Revision: b, Reasons: []research.Reason{{Source: "semantic", Kind: "similarity"}}},
	}
	if !reflect.DeepEqual(result.Hits, want) {
		t.Fatalf("hits: %+v, want %+v", result.Hits, want)
	}
	for _, tc := range []struct {
		question string
		want     research.Hit
	}{
		{"FIRST", want[1]},
		{"new", want[0]},
	} {
		got := query(`{"question":"` + tc.question + `","revision":"` + b + `"}`)
		if !reflect.DeepEqual(got.Hits, []research.Hit{tc.want}) {
			t.Fatalf("%s hits: %+v, want %+v", tc.question, got.Hits, tc.want)
		}
	}
	checkComparison := func(got research.Result, before string, hits []research.Hit) {
		t.Helper()
		beforeGraph := research.Coverage{Status: "unavailable", Revision: before, Reason: "not_indexed"}
		if got.BeforeGraph == nil || *got.BeforeGraph != beforeGraph ||
			got.Graph != (research.Coverage{Status: "unavailable", Revision: b, Reason: "not_indexed"}) ||
			got.Semantic != (research.Coverage{Status: "exact", Revision: b}) {
			t.Fatalf("comparison coverage: %+v", got)
		}
		byAddress := func(hits []research.Hit) map[string]research.Hit {
			out := make(map[string]research.Hit)
			for _, hit := range hits {
				out[fmt.Sprintf("%s:%s:%d", hit.Revision, hit.Path, hit.Line)] = hit
			}
			return out
		}
		if len(got.Hits) != len(hits) || !reflect.DeepEqual(byAddress(got.Hits), byAddress(hits)) {
			t.Fatalf("comparison hits: %+v, want %+v", got.Hits, hits)
		}
	}
	gitModified := research.Reason{Source: "git", Kind: "modified"}
	similarity := research.Reason{Source: "semantic", Kind: "similarity"}
	comparison := query(`{"question":"new second first","before":"` + a + `","revision":"` + b + `"}`)
	checkComparison(comparison, a, []research.Hit{
		{Path: "a.md", Line: 2, EndLine: 2, Revision: a, Reasons: []research.Reason{gitModified}},
		{Path: "a.md", Line: 2, EndLine: 2, Revision: b, Reasons: []research.Reason{gitModified, similarity}},
		{Path: "a.md", Line: 1, EndLine: 1, Revision: b, Reasons: []research.Reason{similarity}},
	})
	shown := query(`{"question":"new second first","revision":"` + b + `","shown":{"a.md":[{"start":2,"end":2}]}}`)
	if shown.Graph != result.Graph || shown.Semantic != result.Semantic || !reflect.DeepEqual(shown.Hits, want[1:]) {
		t.Fatalf("shown: %+v, want hits %+v", shown, want[1:])
	}
	local := query(`{"question":"new second first","revision":"` + b + `","local":true}`)
	if local.Graph != result.Graph || local.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) || len(local.Hits) != 0 {
		t.Fatalf("local: %+v", local)
	}
	explicit := query(`{"question":"new second first","revision":"` + b + `","paths":["a.md"]}`)
	if explicit.Semantic != (research.Coverage{Status: "unavailable", Reason: "explicit_navigation"}) || len(explicit.Hits) != 0 {
		t.Fatalf("explicit: %+v", explicit)
	}
	empty := query(`{"question":"!!!","revision":"` + b + `"}`)
	if empty.Semantic != (research.Coverage{Status: "exact", Revision: b}) || len(empty.Hits) != 0 {
		t.Fatalf("empty: %+v", empty)
	}
	stale := query(`{"question":"new second first","revision":"` + a + `"}`)
	if stale.Semantic != (research.Coverage{Status: "base_only", Revision: b}) || len(stale.Hits) != 0 {
		t.Fatalf("stale: %+v", stale)
	}
	git("checkout", "-qb", "topic", b)
	write("branch unique fragment\n")
	c := commit("C")
	reverse := query(`{"question":"new second first","before":"` + c + `","revision":"` + b + `"}`)
	checkComparison(reverse, c, []research.Hit{
		{Path: "a.md", Line: 1, EndLine: 1, Revision: c, Reasons: []research.Reason{gitModified}},
		{Path: "a.md", Line: 1, EndLine: 2, Revision: b, Reasons: []research.Reason{gitModified, similarity}},
		{Path: "a.md", Line: 2, EndLine: 2, Revision: b, Reasons: []research.Reason{similarity}},
	})
	reverseShown := query(`{"question":"new second first","before":"` + c + `","revision":"` + b + `","shown":{"a.md":[{"start":2,"end":2}]}}`)
	checkComparison(reverseShown, c, []research.Hit{
		{Path: "a.md", Line: 1, EndLine: 1, Revision: c, Reasons: []research.Reason{gitModified}},
		{Path: "a.md", Line: 1, EndLine: 1, Revision: b, Reasons: []research.Reason{similarity}},
	})
	embedder, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UpdateSemanticRef(ctx, db, "refs/heads/topic", t.Name(), "", *profile, embedder.Embed); err != nil {
		t.Fatal(err)
	}
	write("uncommitted edit\n")
	branch := query(`{"question":"branch unique fragment","ref":"refs/heads/topic"}`)
	wantBranch := []research.Hit{
		{Path: "a.md", Line: 1, EndLine: 1, Revision: c, Reasons: []research.Reason{{Source: "semantic", Kind: "similarity"}}},
	}
	if branch.Graph != (research.Coverage{Status: "unavailable", Revision: c, Reason: "not_indexed"}) ||
		branch.Semantic != (research.Coverage{Status: "exact", Revision: c}) || !reflect.DeepEqual(branch.Hits, wantBranch) {
		t.Fatalf("branch: %+v", branch)
	}
	commitResult := query(`{"question":"branch unique fragment","revision":"` + c + `"}`)
	if commitResult.Graph != branch.Graph || commitResult.Semantic != (research.Coverage{Status: "base_only", Revision: b}) || len(commitResult.Hits) != 0 {
		t.Fatalf("commit: %+v", commitResult)
	}
	expression := query(`{"question":"branch unique fragment","revision":"refs/heads/topic~0"}`)
	if !reflect.DeepEqual(expression, commitResult) {
		t.Fatalf("expression: %+v, want %+v", expression, commitResult)
	}
	_, published, err := store.UpdateSemanticWorktree(ctx, db, t.Name(), "", *profile, embedder.Embed)
	if err != nil {
		t.Fatal(err)
	}
	work := query(`{"question":"uncommitted edit","worktree":true}`)
	wantWork := []research.Hit{{
		Path: "a.md", Line: 1, EndLine: 1, Revision: c, Worktree: true,
		Reasons: []research.Reason{{Source: "semantic", Kind: "similarity"}},
	}}
	if published.ContentDigest == "" || work.Graph != (research.Coverage{Status: "unavailable", Revision: c, Reason: "not_indexed"}) ||
		work.Semantic != (research.Coverage{Status: "exact", Revision: c, IndexedDigest: published.ContentDigest, CurrentDigest: published.ContentDigest}) ||
		!reflect.DeepEqual(work.Hits, wantWork) {
		t.Fatalf("worktree: %+v, published: %+v", work, published)
	}
	if err := os.Remove(filepath.Join(repo, "a.md")); err != nil {
		t.Fatal(err)
	}
	deleted := query(`{"question":"uncommitted edit","worktree":true}`)
	if deleted.Graph != work.Graph || deleted.Semantic.Status != "stale" || deleted.Semantic.Revision != c ||
		deleted.Semantic.IndexedDigest != published.ContentDigest || deleted.Semantic.CurrentDigest == "" ||
		deleted.Semantic.CurrentDigest == published.ContentDigest || len(deleted.Hits) != 0 {
		t.Fatalf("deleted worktree: %+v", deleted)
	}
	if err := os.WriteFile(config, []byte(strings.Replace(settings, `"dimensions":16`, `"dimensions":32`, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	missing := query(`{"question":"new second first","revision":"` + b + `"}`)
	if missing.Semantic != (research.Coverage{Status: "unavailable", Reason: "semantic_index_not_found"}) || len(missing.Hits) != 0 {
		t.Fatalf("missing family: %+v", missing)
	}
	for _, tc := range []struct {
		name     string
		settings string
		reason   string
	}{
		{"invalid profile", strings.Replace(settings, `"dimensions":16`, `"dimensions":0`, 1), "dimensions must be positive"},
		{"missing storage", `{"semantic":{"embedder":{"provider":"local","dimensions":16}}}`, "storage_not_configured"},
		{"missing catalog", strings.Replace(settings, filepath.Join(root, "data"), filepath.Join(root, "missing"), 1), "open semantic catalog"},
		{"invalid voyage profile", `{"semantic":{"embedder":{"provider":"voyageai","dimensions":16,"model":"example","deployment_revision":"1","endpoint":"https://api.voyageai.com/v1/embeddings"}}}`, "requires reranker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(config, []byte(tc.settings), 0600); err != nil {
				t.Fatal(err)
			}
			result := query(`{"question":"new second first","revision":"` + b + `"}`)
			if result.Semantic.Status != "unavailable" || !strings.Contains(result.Semantic.Reason, tc.reason) || len(result.Hits) != 0 {
				t.Fatalf("unavailable: %+v", result)
			}
			local := query(`{"question":"new second first","revision":"` + b + `","local":true}`)
			if local.Semantic != (research.Coverage{Status: "unavailable", Reason: "local"}) {
				t.Fatalf("local: %+v", local)
			}
		})
	}
}
