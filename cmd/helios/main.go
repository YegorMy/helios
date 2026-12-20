package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/mcpserver"
	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const usage = `Usage:
  helios config-path --repo DIR
  helios cleanup --repo DIR [--execute]
  helios index --repo DIR --cbm PATH [--revision REV]
  helios prepare --repo DIR [--code-chunk PATH]
  helios watch --repo DIR --cbm PATH --worktree DIR [--worktree DIR ...] [--code-chunk PATH]
  helios vector --repo DIR
  helios graph --repo DIR
  helios mcp --repo DIR

config-path prints the location of this project's optional JSON settings.
Cleanup prints a plan. Only --execute applies it.

Index a Git commit (default: HEAD). Vector and graph read one JSON object from stdin. Neither builds an index.
  vector: find behavior with {"question":"Where is the total price calculated?"}. VoyageAI reranks matches and may incur charges.
  graph: find definitions by symbol or path. For shop.Price use {"symbol":"Price","path":"shop/price.go"}.
         Add "relation":"calls","direction":"incoming" for callers or "outgoing" for callees. No models.
Prepare the semantic base at base_ref using the configured embedder. For code, pass the supplied code-chunk index.mjs.
Watch the configured base and selected worktrees until interrupted. Prints JSON lines.
MCP serves vector_search and graph_search over stdio.
`

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		_, err := io.WriteString(out, usage)
		return err
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	command := args[0]
	if command != "config-path" && command != "cleanup" && command != "index" && command != "prepare" && command != "watch" && command != "vector" && command != "graph" && command != "mcp" {
		return fmt.Errorf("unknown command %q\n%s", command, usage)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repo := flags.String("repo", "", "")
	var cbm, revision, codeChunk *string
	var execute *bool
	var roots worktreeFlags
	if command == "cleanup" {
		execute = flags.Bool("execute", false, "")
	}
	if command == "index" || command == "watch" {
		cbm = flags.String("cbm", "", "")
	}
	if command == "index" {
		revision = flags.String("revision", "", "")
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
	if (command == "index" || command == "watch") && *cbm == "" {
		return errors.New("--cbm is required")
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
		path, err := filepath.Abs(*cbm)
		if err != nil {
			return fmt.Errorf("CBM path: %w", err)
		}
		store, err := index.Open(ctx, *repo)
		if err != nil {
			return err
		}
		observation, err := index.OpenObservation(ctx, store, path, *codeChunk, roots)
		if err != nil {
			return err
		}
		return observation.Run(ctx, watchOutput(out))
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
	if command == "index" {
		path, err := filepath.Abs(*cbm)
		if err != nil {
			return fmt.Errorf("CBM path: %w", err)
		}
		sha, err := store.Build(ctx, *revision, path)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			Revision string `json:"revision"`
		}{Revision: sha})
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
	graph := func(ctx context.Context, query research.GraphQuery) (research.GraphResult, error) {
		return research.Graph(ctx, query, store)
	}
	if command == "mcp" {
		return mcpserver.New(vector, graph).Run(ctx, &mcp.StdioTransport{})
	}
	if command == "vector" {
		return runQuery(ctx, in, out, vector)
	}
	return runQuery(ctx, in, out, graph)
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
