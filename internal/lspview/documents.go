package lspview

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/YegorMy/helios/internal/source"
	"github.com/owenrumney/go-lsp/client"
	"github.com/owenrumney/go-lsp/lsp"
)

type Documents struct {
	Root     string
	Snapshot source.Snapshot
	opened   map[string]bool
}

// Open sends a snapshot file to the server once per session.
func (d *Documents) Open(ctx context.Context, c *client.Client, path string) error {
	if d.opened[path] {
		return nil
	}
	if err := c.DidOpen(ctx, d.URI(path), LanguageID(path), 1, string(d.Snapshot.Files[path])); err != nil {
		return err
	}
	if d.opened == nil {
		d.opened = make(map[string]bool)
	}
	d.opened[path] = true
	return nil
}

func (d Documents) URI(path string) lsp.DocumentURI {
	return lsp.DocumentURI((&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(d.Root, filepath.FromSlash(path)))}).String())
}

func (d Documents) Path(uri lsp.DocumentURI) (string, bool) {
	u, err := url.Parse(string(uri))
	if err != nil || u.Scheme != "file" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	rel, err := filepath.Rel(d.Root, filepath.FromSlash(u.Path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	path := filepath.ToSlash(rel)
	_, ok := d.Snapshot.Files[path]
	return path, ok
}

func Server(path string) string {
	switch filepath.Ext(path) {
	case ".go":
		return "gopls"
	case ".rs":
		return "rust-analyzer"
	case ".py":
		return "pyright"
	case ".ts", ".tsx", ".cts", ".mts", ".js", ".jsx", ".cjs", ".mjs":
		return "typescript"
	default:
		return ""
	}
}

func LanguageID(path string) string {
	switch filepath.Ext(path) {
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	case ".py":
		return "python"
	case ".ts", ".cts", ".mts":
		return "typescript"
	case ".tsx":
		return "typescriptreact"
	case ".js", ".cjs", ".mjs":
		return "javascript"
	case ".jsx":
		return "javascriptreact"
	default:
		return ""
	}
}
