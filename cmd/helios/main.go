package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/mcpserver"
	"github.com/YegorMy/helios/internal/research"
	"github.com/YegorMy/helios/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const usage = `Usage:
  helios --version
  helios doctor | update | uninstall   (install.sh installations)
  helios config-path --repo DIR
  helios cleanup --repo DIR [--execute]
  helios prepare --repo DIR [--code-chunk PATH]
  helios watch --repo DIR --worktree DIR [--worktree DIR ...] [--code-chunk PATH]
  helios vector --repo DIR
  helios lsp --repo DIR
  helios mcp --repo DIR

Vector and lsp read one JSON object from stdin. Use the Git root as DIR.
Default: HEAD. Select one revision, full ref or worktree=true for uncommitted changes.
  vector: find behavior with {"question":"Where is the total price calculated?"}.
          Requires a prepared index. VoyageAI embeds and reranks; charges may apply.
  lsp: navigate a trusted project with Drey and a local language server, without models.
       Example: {"requests":[{"op":"incoming","path":"price.go","symbol":"Price"}]}
       Use one server per batch. Paths are relative to the Git root.
       symbols lists declarations in a file. definition takes a use site.
       references, incoming and outgoing take an exact symbol in that file or a position.
       Positions use 1-based line and column (UTF-16). Use limit and offset per request.
       Check skipped files and server state. No matches does not prove no uses.

config-path prints the project settings path. Machine settings: helios/lsp.json next to projects/.
prepare builds the semantic base at base_ref. For code, pass the supplied code-chunk index.mjs.
watch updates that base and selected worktrees until interrupted. Prints JSON lines.
cleanup previews semantic cache removal. Only --execute applies it.
MCP serves vector_search and lsp_search over stdio.
`

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "doctor", "update", "uninstall":
			if err := manage(os.Args[1]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func manage(action string) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	helper := filepath.Join(filepath.Dir(bin), "helios-install.py")
	if _, err := os.Stat(helper); err != nil {
		return errors.New("management commands require an install.sh installation")
	}
	cmd := exec.Command("python3", helper, action)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "version") {
		_, err := fmt.Fprintln(out, "helios", version.Version)
		return err
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		_, err := io.WriteString(out, usage)
		return err
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	command := args[0]
	if command != "config-path" && command != "cleanup" && command != "prepare" && command != "watch" && command != "vector" && command != "lsp" && command != "mcp" {
		return fmt.Errorf("unknown command %q\n%s", command, usage)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repo := flags.String("repo", "", "")
	var codeChunk *string
	var execute *bool
	var roots worktreeFlags
	if command == "cleanup" {
		execute = flags.Bool("execute", false, "")
	}
	if command == "prepare" || command == "watch" {
		codeChunk = flags.String("code-chunk", "", "")
	}
	if command == "watch" {
		flags.Var(&roots, "worktree", "")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, usage)
			return err
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	if *repo == "" {
		return errors.New("--repo is required")
	}
	if command == "watch" {
		if len(roots) == 0 {
			return errors.New("--worktree is required")
		}
		for _, root := range roots {
			if strings.TrimSpace(root) == "" {
				return errors.New("--worktree must not be empty")
			}
		}
	}
	if command == "config-path" {
		path, err := index.ConfigPath(ctx, *repo)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, path)
		return err
	}
	if command == "watch" {
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		// Let the failing writer handle EPIPE without cancelling unrelated work.
		sigpipe := make(chan os.Signal, 1)
		signal.Notify(sigpipe, syscall.SIGPIPE)
		defer signal.Stop(sigpipe)
		store, err := index.Open(ctx, *repo)
		if err != nil {
			return err
		}
		observation, err := index.OpenObservation(ctx, store, *codeChunk, roots)
		if err != nil {
			return err
		}
		return observation.Run(ctx, func() time.Duration { return watchInterval }, watchOutput(out))
	}
	store, err := index.Open(ctx, *repo)
	if err != nil {
		return err
	}
	if command == "cleanup" {
		plan, err := store.Cleanup(ctx, *execute)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			Executed bool                  `json:"executed"`
			Plan     index.MaintenancePlan `json:"plan"`
		}{Executed: *execute, Plan: plan})
	}
	if command == "prepare" {
		build, err := store.Prepare(ctx, *codeChunk)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			Revision        string `json:"revision"`
			Found           int    `json:"found"`
			New             int    `json:"new"`
			EstimatedTokens int    `json:"estimated_tokens"`
			EmbeddingTokens int    `json:"embedding_tokens"`
		}{build.Version, build.Found, build.New, build.EstimatedTokens, build.EmbeddingTokens})
	}
	vector := func(ctx context.Context, query research.VectorQuery) (research.VectorResult, error) {
		return research.Vector(ctx, query, store)
	}
	lsp := func(ctx context.Context, query research.LSPQuery) (research.LSPResult, error) {
		return research.LSP(ctx, query, store)
	}
	if command == "mcp" {
		return mcpserver.New(vector, lsp).Run(ctx, &mcp.StdioTransport{})
	}
	if command == "vector" {
		return runQuery(ctx, in, out, vector)
	}
	return runQuery(ctx, in, out, lsp)
}

func runQuery[Q, R any](ctx context.Context, in io.Reader, out io.Writer, search func(context.Context, Q) (R, error)) error {
	var query Q
	decoder := json.NewDecoder(in)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&query); err != nil {
		return fmt.Errorf("read query: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("read query: expected one JSON value")
		}
		return fmt.Errorf("read query: %w", err)
	}
	result, err := search(ctx, query)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
