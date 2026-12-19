package index

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

func TestCaptureCommitSequence(t *testing.T) {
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
	encoded, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	policy := sha256.Sum256(encoded)
	if base.PolicyDigest != hex.EncodeToString(policy[:]) {
		t.Fatalf("policy digest %q", base.PolicyDigest)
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
	if err != nil || !reflect.DeepEqual(files, full.Files) || view != full.View {
		t.Fatalf("view=%+v full=%+v files=%+v full files=%+v err=%v", view, full.View, files, full.Files, err)
	}
	var expected [sha256.Size]byte
	for _, file := range full.Files {
		content := map[string]string{"a": "base a\n", "b": "base b\n", "c": "untouched\n", "d": ""}[file.Path]
		digest := sha256.Sum256([]byte(content))
		if file.Digest != hex.EncodeToString(digest[:]) {
			t.Fatalf("digest for %s: %s", file.Path, file.Digest)
		}
		part := sha256.Sum256([]byte(file.Path + "\x00" + file.Digest))
		for i := range expected {
			expected[i] ^= part[i]
		}
	}
	if full.ContentDigest != hex.EncodeToString(expected[:]) {
		t.Fatalf("content digest %s", full.ContentDigest)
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
