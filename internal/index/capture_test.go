package index

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func captureFixture(t *testing.T) (string, string, func(string, string), func(string) string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) string {
		t.Helper()
		run("add", "-A")
		run("commit", "-qm", message)
		return run("rev-parse", "HEAD")
	}
	run("init", "-q")
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "Test")
	return root, repo, write, commit
}

func TestCaptureCommitSequence(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a", "base a\n")
	write("b", "base b\n")
	write("c", "untouched\n")
	a := commit("A")
	write("a", "changed a\n")
	if err := os.Remove(filepath.Join(repo, "b")); err != nil {
		t.Fatal(err)
	}
	b := commit("B")
	write("a", "base a\n")
	write("b", "base b\n")
	write("d", "")
	c := commit("C")

	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	selection, err := source.Select(".", nil, source.DefaultMaxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{Repo: repo, Selection: selection}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}}
	receive := func(files map[string]string) func(string, []byte) error {
		return func(path string, content []byte) error {
			if _, exists := files[path]; exists {
				t.Errorf("duplicate received path %q", path)
			}
			files[path] = string(content)
			return nil
		}
	}
	baseFiles := map[string]string{}
	base, err := store.CaptureBase(ctx, a, contract, receive(baseFiles))
	if err != nil {
		t.Fatal(err)
	}
	if base.Version != a || base.FamilyID != contract.ID() || base.Contract != contract ||
		!reflect.DeepEqual(baseFiles, map[string]string{"a": "base a\n", "b": "base b\n", "c": "untouched\n"}) {
		t.Fatalf("base=%+v received=%v", base, baseFiles)
	}
	if err := db.SaveBase(ctx, base, semantic.Result{}); err != nil {
		t.Fatal(err)
	}

	bFiles := map[string]string{}
	deltaB, err := store.CaptureDelta(ctx, db, contract, "", b, receive(bFiles))
	if err != nil {
		t.Fatal(err)
	}
	if deltaB.Version != b || !reflect.DeepEqual(bFiles, map[string]string{"a": "changed a\n"}) ||
		len(deltaB.Changes) != 2 {
		t.Fatalf("B=%+v received=%v", deltaB, bFiles)
	}
	owner := "test"
	if err := db.SaveDelta(ctx, "branch", catalog.Retention{Owner: &owner}, deltaB, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	cFiles := map[string]string{}
	deltaC, err := store.CaptureDelta(ctx, db, contract, "branch", c, receive(cFiles))
	if err != nil {
		t.Fatal(err)
	}
	if deltaC.Version != c || !reflect.DeepEqual(cFiles, map[string]string{"a": "base a\n", "b": "base b\n", "d": ""}) ||
		len(deltaC.Changes) != 3 {
		t.Fatalf("C=%+v received=%v", deltaC, cFiles)
	}
	if err := db.AdvanceDelta(ctx, "branch", deltaC.View, deltaC.Changes, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	full, err := store.CaptureBase(ctx, c, contract, receive(map[string]string{}))
	if err != nil {
		t.Fatal(err)
	}
	view, err := db.View(ctx, contract, "branch")
	if err != nil {
		t.Fatal(err)
	}
	files, err := db.Files(ctx, view.FamilyID, "branch")
	if err != nil || !reflect.DeepEqual(files, full.Files) || !reflect.DeepEqual(view, full.View) {
		t.Fatalf("view=%+v full=%+v files=%+v full files=%+v err=%v", view, full.View, files, full.Files, err)
	}
	different := store
	different.MaxFileBytes--
	if _, err := different.CaptureDelta(ctx, db, contract, "branch", "not-a-commit", receive(map[string]string{})); err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("changed policy: %v", err)
	}
	stop := errors.New("receiver stopped")
	if _, err := store.CaptureDelta(ctx, db, contract, "", b, func(string, []byte) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("receiver error: %v", err)
	}
}

func TestCaptureWorktreeReopen(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a", "base a\n")
	write("b", "base b\n")
	write("c", "base c\n")
	head := commit("base")

	ctx := context.Background()
	path := filepath.Join(root, "catalog.sqlite")
	db, err := catalog.Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := source.Select(".", nil, source.DefaultMaxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{Repo: repo, Selection: selection}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}}
	received := map[string]string{}
	receive := func(path string, content []byte) error {
		if _, ok := received[path]; ok {
			t.Errorf("duplicate received path %q", path)
		}
		received[path] = string(content)
		return nil
	}
	if _, err := store.CaptureWorktree(ctx, db, contract, receive); err == nil {
		t.Fatal("capture without base succeeded")
	}
	base, err := store.CaptureBase(ctx, head, contract, receive)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveBase(ctx, base, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	write("a", "changed a\n")
	write("x", "new x\n")
	received = map[string]string{}
	captured, err := store.CaptureWorktree(ctx, db, contract, receive)
	address, first, create := captured.Address, captured.Delta, captured.Create
	if err != nil || !create || first.Version != head ||
		!reflect.DeepEqual(captured.Previous, base.View) ||
		!reflect.DeepEqual(first.WorktreePaths, []string{"a", "x"}) ||
		!reflect.DeepEqual(received, map[string]string{"a": "changed a\n", "x": "new x\n"}) {
		t.Fatalf("first=%+v create=%v received=%v err=%v", first, create, received, err)
	}
	owner := "test"
	if err := db.SaveDelta(ctx, address.String(), catalog.Retention{Owner: &owner}, first, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	write("a", "base a\n")
	if err := os.Remove(filepath.Join(repo, "x")); err != nil {
		t.Fatal(err)
	}
	write("b", "changed b\n")
	db, err = catalog.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	persisted, err := db.View(ctx, contract, address.String())
	if err != nil || !reflect.DeepEqual(persisted.WorktreePaths, []string{"a", "x"}) {
		t.Fatalf("reopened view=%+v err=%v", persisted, err)
	}
	different := store
	different.MaxFileBytes--
	if _, err := different.CaptureWorktree(ctx, db, contract, receive); err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("changed policy: %v", err)
	}
	received = map[string]string{}
	captured, err = store.CaptureWorktree(ctx, db, contract, receive)
	next, create := captured.Delta, captured.Create
	if err != nil || create || captured.Address != address || !reflect.DeepEqual(captured.Previous, persisted) || next.Version != head ||
		!reflect.DeepEqual(next.WorktreePaths, []string{"b"}) ||
		!reflect.DeepEqual(received, map[string]string{"a": "base a\n", "b": "changed b\n"}) {
		t.Fatalf("next=%+v create=%v received=%v err=%v", next, create, received, err)
	}
	if err := db.AdvanceDelta(ctx, address.String(), next.View, next.Changes, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	view, err := db.View(ctx, contract, address.String())
	if err != nil || !reflect.DeepEqual(view.WorktreePaths, []string{"b"}) {
		t.Fatalf("updated view=%+v err=%v", view, err)
	}
	files, err := db.Files(ctx, base.FamilyID, address.String())
	expected := append([]catalog.File(nil), base.Files...)
	for i := range expected {
		if expected[i].Path == "b" {
			expected[i].Digest = fileDigest([]byte("changed b\n"))
		}
	}
	if err != nil || !reflect.DeepEqual(files, expected) {
		t.Fatalf("updated files=%+v expected=%+v err=%v", files, expected, err)
	}
	received = map[string]string{}
	captured, err = store.CaptureWorktree(ctx, db, contract, receive)
	unchanged, create := captured.Delta, captured.Create
	if err != nil || create || len(unchanged.Changes) != 0 || len(received) != 0 ||
		!reflect.DeepEqual(unchanged.WorktreePaths, []string{"b"}) {
		t.Fatalf("unchanged=%+v create=%v received=%v err=%v", unchanged, create, received, err)
	}
	write("b", "base b\n")
	received = map[string]string{}
	captured, err = store.CaptureWorktree(ctx, db, contract, receive)
	clean, create := captured.Delta, captured.Create
	if err != nil || create || len(clean.WorktreePaths) != 0 ||
		!reflect.DeepEqual(received, map[string]string{"b": "base b\n"}) {
		t.Fatalf("clean=%+v create=%v received=%v err=%v", clean, create, received, err)
	}
	if err := db.AdvanceDelta(ctx, address.String(), clean.View, clean.Changes, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	view, err = db.View(ctx, contract, address.String())
	if err != nil || len(view.WorktreePaths) != 0 || view.ContentDigest != base.ContentDigest {
		t.Fatalf("clean view=%+v base=%+v err=%v", view, base.View, err)
	}
	files, err = db.Files(ctx, base.FamilyID, address.String())
	if err != nil || !reflect.DeepEqual(files, base.Files) {
		t.Fatalf("clean files=%+v base=%+v err=%v", files, base.Files, err)
	}
	baseView, err := db.View(ctx, contract, "")
	if err != nil || !reflect.DeepEqual(baseView, base.View) {
		t.Fatalf("base view=%+v original=%+v err=%v", baseView, base.View, err)
	}
	baseFiles, err := db.Files(ctx, base.FamilyID, "")
	if err != nil || !reflect.DeepEqual(baseFiles, base.Files) {
		t.Fatalf("base files=%+v original=%+v err=%v", baseFiles, base.Files, err)
	}
}
