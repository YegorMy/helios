package main

import (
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

	"github.com/YegorMy/helios/internal/watch"
	"github.com/zalando/go-keyring"
)

// watchFixture makes a repository and a watch.json with a new project template.
func watchFixture(t *testing.T, semantic string) string {
	t.Helper()
	keyring.MockInit()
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
	if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte("first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"symbolic-ref", "HEAD", "refs/heads/base"}, {"add", "a.md"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "A"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(config, "helios"), 0700); err != nil {
		t.Fatal(err)
	}
	registry := fmt.Sprintf(`{"interval":"50ms","project":{"semantic":%s,"storage":{"directory":%q}}}`, semantic, filepath.Join(root, "data"))
	if err := os.WriteFile(filepath.Join(config, "helios", "watch.json"), []byte(registry), 0600); err != nil {
		t.Fatal(err)
	}
	return repo
}

func invoke(t *testing.T, in string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(context.Background(), args, strings.NewReader(in), &out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func serveWatch(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"watch", "--serve"}, strings.NewReader(""), io.Discard) }()
	stop = func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Error("service did not stop")
		}
	}
	return stop
}

func listed(t *testing.T, ok func(watch.List) bool) string {
	t.Helper()
	var text string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		text = invoke(t, "", "watch", "--list")
		var list watch.List
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			t.Fatalf("JSON %q: %v", text, err)
		}
		if ok(list) {
			return text
		}
	}
	t.Fatalf("timed out: %s", text)
	return ""
}

func TestWatch(t *testing.T) {
	repo := watchFixture(t, `{"embedder":{"provider":"local","dimensions":16}}`)
	added := invoke(t, "", "watch", "--folder", repo, "--base-ref", "refs/heads/base")
	var folder watch.Added
	if err := json.Unmarshal([]byte(added), &folder); err != nil || folder.Folder != repo || folder.Settings == "" {
		t.Fatalf("folder: %q %v", added, err)
	}
	listed(t, func(l watch.List) bool { return len(l.Folders) == 1 && l.Folders[0].State == "waiting" })
	stop := serveWatch(t)
	defer stop()
	text := listed(t, func(l watch.List) bool { return len(l.Folders) == 1 && l.Folders[0].State == "current" })
	t.Logf("--list:\n%s", text)
	invoke(t, "", "watch", "--remove", repo)
	listed(t, func(l watch.List) bool { return len(l.Folders) == 0 && len(l.Projects) == 0 })
}
