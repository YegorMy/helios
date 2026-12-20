package lspview

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/lspclient"
	"github.com/YegorMy/helios/internal/source"
	"github.com/owenrumney/go-lsp/lsp"
)

func TestDocuments(t *testing.T) {
	d := Documents{Root: "/tmp/root", SourceRoot: "src", Snapshot: source.Snapshot{Files: map[string][]byte{"src/a b.tsx": nil}}}
	uri := d.URI("src/a b.tsx")
	if string(uri) != "file:///tmp/root/a%20b.tsx" {
		t.Fatal(uri)
	}
	if path, ok := d.Path(uri); !ok || path != "src/a b.tsx" {
		t.Fatalf("%q %v", path, ok)
	}
	for _, uri := range []lsp.DocumentURI{"file:///tmp/root/other.ts", "file:///tmp/root2/a%20b.tsx", "https://example/a", "file://remote/tmp/root/a%20b.tsx"} {
		if _, ok := d.Path(uri); ok {
			t.Fatal(uri)
		}
	}
	for ext, language := range map[string]string{".ts": "typescript", ".tsx": "typescriptreact", ".js": "javascript", ".jsx": "javascriptreact"} {
		if Server("a"+ext) != "typescript" || LanguageID("a"+ext) != language {
			t.Fatal(ext)
		}
	}
}

func TestReuseTransitionsAndSlot(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(t.TempDir(), "opened")
	t.Setenv("LSPVIEW_HELPER", "1")
	t.Setenv("LSPVIEW_LOG", log)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fake-drey")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+strconv.Quote(exe)+" -test.run=TestViewHelper -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := lspclient.Config{Drey: script, Server: "typescript"}
	sel := source.Selection{SourceRoot: "src", MaxFileBytes: 100}
	snap := func(a, b, manifest string) source.Snapshot {
		return source.Snapshot{Files: map[string][]byte{
			"src/a.ts": []byte(a), "src/b.js": []byte(b), "src/package.json": []byte(manifest),
		}, Skipped: map[string]string{"src/x.ts": "size"}}
	}
	open := func(s source.Snapshot) *View {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		v, err := Open(ctx, dir, cfg, sel, s, []string{"src/a.ts", "src/a.ts"})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a := open(snap("A", "base", "{}"))
	root, digest := a.Documents.Root, a.Summary.Digest
	if a.Summary.Included != 2 || a.Summary.Skipped.Size != 1 {
		t.Fatal(a.Summary)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := Open(ctx, dir, cfg, sel, snap("A", "base", "{}"), nil); err == nil {
		t.Fatal("slot was not held")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b := open(snap("B", "changed", "{}"))
	if b.Documents.Root != root || b.Summary.Digest == digest {
		t.Fatal("text change should reuse root and change digest")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	a = open(snap("A", "base", "{}"))
	if a.Documents.Root != root || a.Summary.Digest != digest {
		t.Fatal("return to base")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	c := open(snap("A", "base", `{"x":1}`))
	if c.Documents.Root == root {
		t.Fatal("manifest change must replace root")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("old root: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	changed := snap("A", "base", `{"x":1}`)
	changed.Files["src/new.ts"] = []byte("new")
	d := open(changed)
	if d.Documents.Root == c.Documents.Root {
		t.Fatal("path change must replace root")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if strings.Join(lines, "|") != "a.ts:A|a.ts:B|b.js:changed|a.ts:A|a.ts:A|a.ts:A" {
		t.Fatalf("opens: %q", lines)
	}
}

func TestViewHelper(t *testing.T) {
	if os.Getenv("LSPVIEW_HELPER") != "1" {
		return
	}
	if len(os.Args) >= 2 && os.Args[len(os.Args)-2] == "status" {
		root, err := os.ReadFile(os.Getenv("LSPVIEW_ROOT"))
		if err != nil {
			os.Exit(4)
		}
		data, _ := json.Marshal(string(root))
		fmt.Printf(`[{"server":"rust-analyzer","roots":[%s],"pid":%s,"clients":1}]`, data, os.Getenv("LSPVIEW_PID"))
		os.Exit(0)
	}
	r := bufio.NewReader(os.Stdin)
	for {
		length := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				os.Exit(0)
			}
			if line == "\r\n" {
				break
			}
			fmt.Sscanf(line, "Content-Length: %d", &length)
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			os.Exit(1)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				TextDocument struct {
					URI     string `json:"uri"`
					Text    string `json:"text"`
					Version int    `json:"version"`
				} `json:"textDocument"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &msg)
		switch msg.Method {
		case "initialize":
			if file := os.Getenv("LSPVIEW_ROOT"); file != "" {
				root, _ := os.Getwd()
				_ = os.WriteFile(file, []byte(root), 0600)
			}
			if os.Getenv("LSPVIEW_NOTIFY") == "1" {
				notification := `{"jsonrpc":"2.0","method":"experimental/serverStatus","params":{"health":"ok","quiescent":true}}`
				fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(notification), notification)
			}
			response := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"capabilities":{}}}`, msg.ID)
			fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(response), response)
		case "textDocument/didOpen":
			if msg.Params.TextDocument.Version != 1 {
				os.Exit(2)
			}
			f, err := os.OpenFile(os.Getenv("LSPVIEW_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				os.Exit(3)
			}
			fmt.Fprintf(f, "%s:%s\n", filepath.Base(msg.Params.TextDocument.URI), msg.Params.TextDocument.Text)
			_ = f.Close()
		case "shutdown":
			response := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":null}`, msg.ID)
			fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(response), response)
		case "exit":
			os.Exit(0)
		}
	}
}

func TestRustInterruptedCold(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LSPVIEW_HELPER", "1")
	t.Setenv("LSPVIEW_LOG", filepath.Join(t.TempDir(), "log"))
	t.Setenv("LSPVIEW_ROOT", filepath.Join(t.TempDir(), "root"))
	t.Setenv("LSPVIEW_PID", "42")
	t.Setenv("LSPVIEW_NOTIFY", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fake-drey")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+strconv.Quote(exe)+" -test.run=TestViewHelper -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := lspclient.Config{Drey: script, Server: "rust-analyzer"}
	sel := source.Selection{SourceRoot: ".", MaxFileBytes: 100}
	snap := source.Snapshot{Files: map[string][]byte{"main.rs": []byte("fn main() {}")}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	v, err := Open(ctx, dir, cfg, sel, snap, nil)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	root := v.Documents.Root
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LSPVIEW_PID", "43")
	t.Setenv("LSPVIEW_NOTIFY", "0")
	ctx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, err = Open(ctx, dir, cfg, sel, snap, nil)
	cancel()
	if err == nil {
		t.Fatal("cold connection must time out")
	}
	data, err := os.ReadFile(filepath.Join(dir, "rust-analyzer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m metadata
	if err := json.Unmarshal(data, &m); err != nil || m.Mark != nil {
		t.Fatalf("stale mark: %s %v", data, err)
	}
	t.Setenv("LSPVIEW_NOTIFY", "1")
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	v, err = Open(ctx, dir, cfg, sel, snap, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Documents.Root == root {
		t.Fatal("interrupted cold start reused root")
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCrossProcessLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slot.lock")
	lock, err := lockSlot(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	other, err := lockSlot(context.Background(), filepath.Join(filepath.Dir(path), "other.lock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=TestLockHelper$")
	cmd.Env = append(os.Environ(), "LSPVIEW_LOCK="+path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("other process: %s: %v", output, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(exe, "-test.run=TestLockHelper$")
	cmd.Env = append(os.Environ(), "LSPVIEW_LOCK="+path, "LSPVIEW_UNLOCKED=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("released: %s: %v", output, err)
	}
}

func TestLockHelper(t *testing.T) {
	path := os.Getenv("LSPVIEW_LOCK")
	if path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	f, err := lockSlot(ctx, path)
	if os.Getenv("LSPVIEW_UNLOCKED") == "1" {
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	} else if err == nil {
		_ = f.Close()
		t.Fatal("lock acquired while held in another process")
	}
}
