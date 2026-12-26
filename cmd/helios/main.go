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
	"path/filepath"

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
  helios watch --folder DIR [--base-ref refs/...]
  helios watch --list
  helios watch --remove DIR
  helios watch --serve [--code-chunk PATH]
  helios key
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
watch --folder connects a Git worktree to the watch service; --remove disconnects it.
watch --list shows connected folders, worktrees the service picked up itself, freshness,
  last errors and embedding usage: tokens by project and by day, in dollars for models
  priced in watch.json.
watch --serve updates the base and connected worktrees of all projects until interrupted.
  It also picks up other worktrees of a connected project once they are created or their
  HEAD moves, and lets them go after 24 hours without changes.
  Prints JSON lines. Settings: helios/watch.json next to projects/.
key reads the VoyageAI key from stdin into the system keyring. VOYAGEAI_API_KEY overrides it.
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
	switch command {
	case "watch":
		return runWatch(ctx, args[1:], out)
	case "key":
		return runKey(args[1:], in, out)
	}
	if command != "config-path" && command != "cleanup" && command != "prepare" && command != "vector" && command != "lsp" && command != "mcp" {
		return fmt.Errorf("unknown command %q\n%s", command, usage)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repo := flags.String("repo", "", "")
	var codeChunk *string
	var execute *bool
	if command == "cleanup" {
		execute = flags.Bool("execute", false, "")
	}
	if command == "prepare" {
		codeChunk = flags.String("code-chunk", "", "")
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
	if command == "config-path" {
		path, err := index.ConfigPath(ctx, *repo)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, path)
		return err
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
