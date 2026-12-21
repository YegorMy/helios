package research

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/lspclient"
	"github.com/YegorMy/helios/internal/lspview"
	"github.com/YegorMy/helios/internal/navigation"
	"github.com/YegorMy/helios/internal/source"
)

var projectFiles = map[string][]string{
	"typescript":    {"tsconfig.json", "jsconfig.json", "package.json"},
	"gopls":         {"go.mod", "go.sum", "go.work", "go.work.sum"},
	"rust-analyzer": {"Cargo.toml", "Cargo.lock"},
	"pyright":       {"pyrightconfig.json", "pyproject.toml"},
}

func LSP(ctx context.Context, q LSPQuery, store index.Store) (result LSPResult, err error) {
	if len(q.Requests) == 0 {
		return result, fmt.Errorf("requests are required")
	}
	paths := make([]string, len(q.Requests))
	server := ""
	for i, request := range q.Requests {
		paths[i] = request.Path
		name := lspview.Server(request.Path)
		if name == "" {
			return result, fmt.Errorf("unsupported file extension: %q", request.Path)
		}
		if server != "" && server != name {
			return result, fmt.Errorf("requests must use one server")
		}
		server = name
	}
	cfg, err := lspclient.Load(store.LSP, server)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	defer func() {
		if ctx.Err() != nil {
			err = errors.Join(err, ctx.Err())
		}
		if errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "increase lsp.timeout_ms") {
			err = fmt.Errorf("%w; increase lsp.timeout_ms", err)
		}
	}()
	// Extend only this local copy, before scanning uncommitted changes.
	store.Selection = store.Selection.WithAncestorFiles(projectFiles[server]...)
	target, err := resolveTarget(ctx, store, q.Revision, q.Ref, q.Worktree)
	if err != nil {
		return result, err
	}
	snap, err := source.ReadSnapshot(ctx, store.Repo, target.sha, store.Selection, target.tree)
	if err != nil {
		return result, err
	}
	view, err := lspview.Open(ctx, store.LSPDir(), cfg, store.Selection, snap, paths)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, view.Close()) }()
	result = LSPResult{
		Revision: target.sha, Worktree: q.Worktree, Server: server,
		Snapshot: view.Summary,
		Results:  navigation.Run(ctx, view.Session.Client, view.Documents, q.Requests),
	}
	result.State = view.Session.State()
	return result, nil
}
