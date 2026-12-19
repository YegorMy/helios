package semantic

import (
	"fmt"
	"path"
	"strings"
)

func TextChunks(name, text string, groupSize int) []Fragment {
	var language, kind string
	switch path.Ext(name) {
	case ".md":
		language, kind = "markdown", "document"
	case ".yml", ".yaml":
		language, kind = "yaml", "config"
	default:
		return nil
	}

	lines := strings.Split(text, "\n")
	var fragments []Fragment
	for start := 0; start < len(lines); start += groupSize {
		end := min(start+groupSize, len(lines))
		body := strings.Join(lines[start:end], "\n")
		if strings.TrimSpace(body) == "" {
			continue
		}
		addressEnd := end
		if end == len(lines) && strings.HasSuffix(text, "\n") {
			addressEnd--
		}
		fragments = append(fragments, Fragment{
			Path: name, StartLine: start + 1, EndLine: addressEnd,
			Text: body, Input: fmt.Sprintf("# %s\n# Lines %d-%d\n\n%s", name, start+1, end, body),
			Language: language, Kind: kind,
		})
	}
	return fragments
}
