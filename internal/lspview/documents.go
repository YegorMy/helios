package lspview

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/YegorMy/helios/internal/source"
	"github.com/owenrumney/go-lsp/lsp"
)

type Documents struct {
	Root       string
	SourceRoot string
	Snapshot   source.Snapshot
}

func (d Documents) URI(path string) lsp.DocumentURI {
	rel := path
	if d.SourceRoot != "." {
		rel = strings.TrimPrefix(path, filepath.ToSlash(d.SourceRoot)+"/")
	}
	return lsp.DocumentURI((&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(d.Root, filepath.FromSlash(rel)))}).String())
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
	if d.SourceRoot != "." {
		path = filepath.ToSlash(d.SourceRoot) + "/" + path
	}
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
	case ".ts", ".tsx", ".js", ".jsx":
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
	case ".ts":
		return "typescript"
	case ".tsx":
		return "typescriptreact"
	case ".js":
		return "javascript"
	case ".jsx":
		return "javascriptreact"
	default:
		return ""
	}
}
