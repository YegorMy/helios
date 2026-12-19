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
}
