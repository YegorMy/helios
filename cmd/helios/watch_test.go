package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func TestWatch(t *testing.T) {
	if root := os.Getenv("HELIOS_WATCH_CLOSED_STDOUT_TEST"); root != "" {
		repo := filepath.Join(root, "repo")
		os.Args = []string{"helios", "watch", "--repo", repo, "--cbm", filepath.Join(root, "missing-cbm"), "--worktree", repo}
		main()
		return
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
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
	commit := func(message string) string {
		t.Helper()
		git("add", "a.md")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", message)
		return git("rev-parse", "HEAD")
	}
	write("first line\nold second\n")
	a := commit("A")
	tree := filepath.Join(root, "tree")
	git("worktree", "add", "-q", "-b", "other", tree)
	ctx := context.Background()
	config, err := index.ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Prepare(ctx, ""); err != nil {
		t.Fatal(err)
	}
	profile, err := store.SemanticProfile()
	if err != nil || profile == nil {
		t.Fatalf("profile=%v err=%v", profile, err)
	}
	path, _, err := store.Storage()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("ClosedStdout", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		cmd := exec.Command(os.Args[0], "-test.run=^TestWatch$")
		cmd.Env = append(os.Environ(), "HELIOS_WATCH_CLOSED_STDOUT_TEST="+root)
		var stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = writer, &stderr
		err = cmd.Run()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), "broken pipe") {
			t.Fatalf("exit=%v stderr=%q", err, stderr.String())
		}
		t.Logf("exit code=%d stderr=%q", exit.ExitCode(), stderr.String())
		db, err := catalog.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		views, err := db.Maintenance(ctx, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		name := (source.Address{Kind: source.WorktreeAddress, Root: repo, Ref: "refs/heads/base"}).String()
		for _, view := range views {
			if view.Name == name {
				if len(view.Owners) != 0 || view.CacheAt == nil {
					t.Fatalf("view not cached without owner: %+v", view)
				}
				t.Logf("view cached, owners=%v", view.Owners)
				return
			}
		}
		t.Fatalf("missing view %s: %+v", name, views)
	})
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		err := run(watchCtx, []string{"watch", "--repo", repo, "--cbm", filepath.Join(root, "missing-cbm"), "--worktree", repo, "--worktree", tree}, strings.NewReader(""), writer)
		writer.CloseWithError(err)
		done <- err
	}()
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-watchCtx.Done():
				return
			}
		}
	}()
	next := func() watchLine {
		t.Helper()
		select {
		case text, ok := <-lines:
			if !ok {
				t.Fatal("watch output closed")
			}
			var line watchLine
			if err := json.Unmarshal([]byte(text), &line); err != nil {
				t.Fatalf("JSON %q: %v", text, err)
			}
			t.Logf("watch: %s", text)
			return line
		case <-time.After(20 * time.Second):
			t.Fatal("watch output timed out")
		}
		return watchLine{}
	}
	first := next()
	if first.Target != a || first.Graph != "unavailable" || first.GraphError == "" || first.Semantic != "current" ||
		first.Remaining != 2 || len(first.Errors) != 0 || len(first.Published) != 2 {
		t.Fatalf("first: %+v", first)
	}
	wantRoots := map[string]string{repo: "refs/heads/base", tree: "refs/heads/other"}
	for _, p := range first.Published {
		if wantRoots[p.Root] != p.Ref || p.Revision != a || p.ContentDigest == "" {
			t.Fatalf("publication: %+v", p)
		}
		delete(wantRoots, p.Root)
	}
	if len(wantRoots) != 0 {
		t.Fatalf("missing publications: %v", wantRoots)
	}
	write("first line\nnew second\n")
	b := commit("B")
	for {
		line := next()
		if line.Target == b && line.Semantic == "current" {
			if line.Graph != "unavailable" || line.GraphError == "" || line.Remaining != 2 {
				t.Fatalf("advanced: %+v", line)
			}
			break
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watch exit: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("watch did not stop")
	}
	db, err := catalog.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base, err := db.View(ctx, profile.Contract, "")
	if err != nil || base.Version != b {
		t.Fatalf("base=%+v err=%v", base, err)
	}
	var texts []string
	err = db.Walk(ctx, base.FamilyID, "", func(o semantic.Occurrence, _ []float32) error {
		texts = append(texts, o.Text)
		return nil
	})
	if err != nil || strings.Join(texts, "|") != "first line|new second" {
		t.Fatalf("base text=%q err=%v", texts, err)
	}
	views, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 3 {
		t.Fatalf("views=%+v err=%v", views, err)
	}
	for _, p := range first.Published {
		name := (source.Address{Kind: source.WorktreeAddress, Root: p.Root, Ref: p.Ref}).String()
		found := false
		for _, view := range views {
			if view.Name == name {
				found = true
				if len(view.Owners) != 0 || view.CacheAt == nil {
					t.Fatalf("view not cached without owner: %+v", view)
				}
			}
		}
		if !found {
			t.Fatalf("missing view %s: %+v", name, views)
		}
	}
}
