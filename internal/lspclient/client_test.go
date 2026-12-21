package lspclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/owenrumney/go-lsp/lsp"
)

func TestLoadAndConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "helios"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "helios", "lsp.json"), []byte(`{"drey":"/drey","config":"/conf","runtime_dir":"/run"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(json.RawMessage(`{"servers":{"pyright":{"configuration":{"python":{"x":1}}}}}`), "pyright")
	if err != nil || cfg.Timeout != 60*time.Second {
		t.Fatalf("Load: %+v %v", cfg, err)
	}
	h := &handler{config: cfg.Options.Configuration}
	values, _ := h.Configuration(context.Background(), []lsp.ConfigurationItem{{Section: "python"}, {Section: "python.analysis"}})
	if string(values[0]) != `{"x":1}` || string(values[1]) != "null" {
		t.Fatalf("configuration: %s", values)
	}
}

func TestTypeScriptDefaults(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"", `{"tsserver":{"useSyntaxServer":"never"}}`},
		{`{"disableAutomaticTypingAcquisition":true,"tsserver":{"logVerbosity":"off"}}`,
			`{"disableAutomaticTypingAcquisition":true,"tsserver":{"logVerbosity":"off","useSyntaxServer":"never"}}`},
		{`{"tsserver":{"useSyntaxServer":"auto"}}`, `{"tsserver":{"useSyntaxServer":"auto"}}`},
	} {
		got, err := typeScriptDefaults(json.RawMessage(tc.input))
		if err != nil || string(got) != tc.want {
			t.Errorf("options %q: got %s, %v; want %s", tc.input, got, err, tc.want)
		}
	}
}

func TestCapabilities(t *testing.T) {
	for _, name := range []string{"pyright", "rust-analyzer", "gopls", "typescript"} {
		caps := capabilities(name)
		data, err := json.Marshal(caps)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]any
		_ = json.Unmarshal(data, &wire)
		ws := wire["workspace"].(map[string]any)
		td := wire["textDocument"].(map[string]any)
		if ws["configuration"] != true || (name == "pyright" && ws["workspaceFolders"] != nil) ||
			td["definition"].(map[string]any)["linkSupport"] != nil ||
			td["documentSymbol"].(map[string]any)["hierarchicalDocumentSymbolSupport"] != true ||
			td["callHierarchy"].(map[string]any)["dynamicRegistration"] == true {
			t.Fatalf("%s: %s", name, data)
		}
	}
}

func TestRustDialColdWarmAndCancel(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	drey := filepath.Join(t.TempDir(), "drey")
	script := fmt.Sprintf("#!/bin/sh\nexec %s -test.run=TestHelperProcess -- \"$@\"\n", strconv.Quote(exe))
	if err := os.WriteFile(drey, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DREY", "1")
	t.Setenv("FAKE_ROOT", root)
	cfg := Config{Drey: drey, DreyConfig: "/config", RuntimeDir: "/run", Server: "rust-analyzer"}

	t.Setenv("FAKE_NOTIFY", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	s, err := Dial(ctx, cfg, root, nil)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	mark := s.Mark()
	if mark == nil || mark.PID != 42 || !mark.State.Quiescent {
		t.Fatalf("mark: %+v", mark)
	}
	_ = s.Close()

	t.Setenv("FAKE_NOTIFY", "0")
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	s, err = Dial(ctx, cfg, root, mark)
	cancel()
	if err != nil || s.Mark().PID != 42 {
		t.Fatalf("warm: %v", err)
	}
	_ = s.Close()

	ctx, cancel = context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err = Dial(ctx, cfg, root, nil)
	if err == nil || !strings.Contains(err.Error(), "lsp.timeout_ms") {
		t.Fatalf("cold timeout: %v", err)
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("FAKE_DREY") != "1" {
		return
	}
	args := os.Args
	if args[len(args)-2] == "status" {
		root, _ := json.Marshal(os.Getenv("FAKE_ROOT"))
		fmt.Printf(`[{"server":"rust-analyzer","roots":[%s],"pid":99,"clients":0},{"server":"rust-analyzer","roots":[%s],"pid":42,"clients":1}]`, root, root)
		os.Exit(0)
	}
	r := bufio.NewReader(os.Stdin)
	send := func(v string) {
		fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(v), v)
	}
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
			os.Exit(0)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		switch msg.Method {
		case "initialize":
			if os.Getenv("FAKE_NOTIFY") == "1" {
				send(`{"jsonrpc":"2.0","method":"experimental/serverStatus","params":{"health":"ok","quiescent":true}}`)
			}
			send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"capabilities":{}}}`, msg.ID))
		case "shutdown":
			send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":null}`, msg.ID))
		case "exit":
			os.Exit(0)
		}
	}
}
