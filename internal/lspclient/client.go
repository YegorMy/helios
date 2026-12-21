package lspclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/owenrumney/go-lsp/client"
	"github.com/owenrumney/go-lsp/lsp"
)

type Options struct {
	InitializationOptions json.RawMessage            `json:"initialization_options,omitempty"`
	Configuration         map[string]json.RawMessage `json:"configuration,omitempty"`
}

type Config struct {
	Drey       string
	DreyConfig string
	RuntimeDir string
	Server     string
	Timeout    time.Duration
	Options    Options
}

// Load reads only LSP settings and the machine-local connection file.
func Load(raw json.RawMessage, server string) (Config, error) {
	switch server {
	case "gopls", "rust-analyzer", "pyright", "typescript":
	default:
		return Config{}, fmt.Errorf("unknown LSP server %q", server)
	}
	var project struct {
		TimeoutMS json.RawMessage    `json:"timeout_ms"`
		Servers   map[string]Options `json:"servers"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := decode(raw, &project); err != nil {
			return Config{}, fmt.Errorf("lsp settings: %w", err)
		}
	}
	timeout := 60 * time.Second
	if project.TimeoutMS != nil {
		var ms int64
		if string(project.TimeoutMS) == "null" || json.Unmarshal(project.TimeoutMS, &ms) != nil || ms <= 0 || ms > math.MaxInt64/int64(time.Millisecond) {
			return Config{}, errors.New("lsp.timeout_ms must be a positive integer")
		}
		timeout = time.Duration(ms) * time.Millisecond
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "helios", "lsp.json"))
	if err != nil {
		return Config{}, fmt.Errorf("read lsp machine config: %w", err)
	}
	var machine struct {
		Drey       string `json:"drey"`
		Config     string `json:"config"`
		RuntimeDir string `json:"runtime_dir"`
	}
	if err := decode(data, &machine); err != nil {
		return Config{}, fmt.Errorf("lsp machine config: %w", err)
	}
	if !filepath.IsAbs(machine.Drey) || !filepath.IsAbs(machine.Config) || !filepath.IsAbs(machine.RuntimeDir) {
		return Config{}, errors.New("lsp machine config requires absolute drey, config and runtime_dir")
	}
	options := project.Servers[server]
	if server == "typescript" {
		options.InitializationOptions, err = typeScriptDefaults(options.InitializationOptions)
		if err != nil {
			return Config{}, fmt.Errorf("typescript initialization_options: %w", err)
		}
	}
	return Config{machine.Drey, machine.Config, machine.RuntimeDir, server, timeout, options}, nil
}

// During project loading the syntax server can answer references and definition
// using only open files. Use the semantic server unless the project opts out.
func typeScriptDefaults(raw json.RawMessage) (json.RawMessage, error) {
	options := make(map[string]json.RawMessage)
	if len(raw) != 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &options); err != nil {
			return nil, err
		}
	}
	ts := map[string]json.RawMessage{"useSyntaxServer": json.RawMessage(`"never"`)}
	if settings := options["tsserver"]; len(settings) != 0 && string(settings) != "null" {
		if err := json.Unmarshal(settings, &ts); err != nil {
			return nil, fmt.Errorf("tsserver: %w", err)
		}
	}
	settings, err := json.Marshal(ts)
	if err != nil {
		return nil, err
	}
	options["tsserver"] = settings
	return json.Marshal(options)
}

func decode(data []byte, value any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(value); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

type State struct {
	Health    string `json:"health,omitempty"`
	Quiescent bool   `json:"quiescent"`
	Message   string `json:"message,omitempty"`
}

// Mark identifies a Rust instance only after it has reported quiescence.
type Mark struct {
	PID   int   `json:"pid"`
	State State `json:"state"`
}

type Session struct {
	Client *client.Client
	status *handler
	pid    int
}

func (s *Session) State() State { return s.status.state() }

func (s *Session) Mark() *Mark {
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	if s.pid == 0 || !s.status.quiesced {
		return nil
	}
	return &Mark{PID: s.pid, State: s.status.last}
}

func (s *Session) Close() error { return s.Client.Close() }

type handler struct {
	client.NopHandler
	config   map[string]json.RawMessage
	mu       sync.Mutex
	last     State
	quiesced bool
	changed  chan struct{}
}

func (h *handler) Configuration(_ context.Context, items []lsp.ConfigurationItem) ([]json.RawMessage, error) {
	values := make([]json.RawMessage, len(items))
	for i, item := range items {
		values[i] = h.config[item.Section]
		if len(values[i]) == 0 {
			values[i] = json.RawMessage("null")
		}
	}
	return values, nil
}

func (h *handler) Notification(method string, raw json.RawMessage) {
	if method != "experimental/serverStatus" {
		return
	}
	var state State
	if json.Unmarshal(raw, &state) != nil {
		return
	}
	h.mu.Lock()
	h.last = state
	h.quiesced = h.quiesced || state.Quiescent
	select {
	case h.changed <- struct{}{}:
	default:
	}
	h.mu.Unlock()
}

func (h *handler) state() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

func capabilities(server string) lsp.ClientCapabilities {
	yes := true
	caps := lsp.ClientCapabilities{
		General:   &lsp.GeneralClientCapabilities{PositionEncodings: []lsp.PositionEncodingKind{lsp.PositionEncodingUTF16}},
		Workspace: &lsp.WorkspaceClientCapabilities{Configuration: &yes, WorkspaceFolders: &yes},
		TextDocument: &lsp.TextDocumentClientCapabilities{
			Definition:     &lsp.DefinitionClientCapabilities{},
			References:     &lsp.DynamicRegistrationCapability{},
			DocumentSymbol: &lsp.DocumentSymbolClientCapabilities{HierarchicalDocumentSymbolSupport: &yes},
			CallHierarchy:  &lsp.DynamicRegistrationCapability{},
		},
	}
	if server == "pyright" {
		caps.Workspace.WorkspaceFolders = nil
	}
	if server == "rust-analyzer" {
		caps.Experimental = json.RawMessage(`{"serverStatusNotification":true}`)
	}
	return caps
}

// Dial uses the caller's package context; the caller applies Config.Timeout.
func Dial(ctx context.Context, cfg Config, root string, previous *Mark) (*Session, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("LSP root must be absolute and canonical")
	}
	h := &handler{config: cfg.Options.Configuration, changed: make(chan struct{}, 1)}
	caps := capabilities(cfg.Server)
	env := []string{"DREY_CONFIG=" + cfg.DreyConfig, "DREY_RUNTIME_DIR=" + cfg.RuntimeDir}
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(root)}).String()
	c, err := client.Dial(ctx, client.Config{
		Command: []string{cfg.Drey, "serve", cfg.Server}, Dir: root, Env: env,
		RootURI: lsp.DocumentURI(uri), Capabilities: &caps,
		Settings: cfg.Options.InitializationOptions, Handler: h,
	})
	if err != nil {
		return nil, timeoutError(err)
	}
	s := &Session{Client: c, status: h}
	if cfg.Server == "rust-analyzer" {
		s.pid, err = rustPID(ctx, cfg, root, env)
		if err == nil && previous != nil && previous.PID == s.pid && previous.PID > 0 {
			h.mu.Lock()
			if !h.quiesced {
				if h.last == (State{}) {
					h.last = previous.State
				}
				h.quiesced = true
			}
			h.mu.Unlock()
		}
		if err == nil {
			err = s.wait(ctx)
		}
	}
	if err != nil {
		_ = c.Close()
		return nil, timeoutError(err)
	}
	return s, nil
}

func (s *Session) wait(ctx context.Context) error {
	for {
		s.status.mu.Lock()
		state, ready := s.status.last, s.status.quiesced
		s.status.mu.Unlock()
		if state.Health == "error" {
			return fmt.Errorf("rust-analyzer loading failed: %s", state.Message)
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Client.Done():
			return fmt.Errorf("rust-analyzer disconnected: %v", s.Client.Err())
		case <-s.status.changed:
		}
	}
}

func timeoutError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w; increase lsp.timeout_ms", err)
	}
	return err
}

func rustPID(ctx context.Context, cfg Config, root string, env []string) (int, error) {
	cmd := exec.CommandContext(ctx, cfg.Drey, "status", "--json")
	cmd.Env = append(os.Environ(), env...)
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("drey status: %w", err)
	}
	var backends []struct {
		Server  string   `json:"server"`
		Roots   []string `json:"roots"`
		PID     int      `json:"pid"`
		Clients int      `json:"clients"`
		Dead    bool     `json:"dead"`
	}
	if err := json.Unmarshal(data, &backends); err != nil {
		return 0, fmt.Errorf("drey status: %w", err)
	}
	pid := 0
	for _, b := range backends {
		if b.Server != "rust-analyzer" || b.Dead || b.Clients == 0 {
			continue
		}
		for _, r := range b.Roots {
			canonical, err := filepath.EvalSymlinks(r)
			if err == nil && canonical == root {
				if pid != 0 && pid != b.PID {
					return 0, errors.New("multiple active rust-analyzer instances for root")
				}
				pid = b.PID
			}
		}
	}
	if pid == 0 {
		return 0, errors.New("no active rust-analyzer for root in drey status")
	}
	return pid, nil
}
