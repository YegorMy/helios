package watch

import (
	"encoding/json"
	"io"
	"reflect"

	"github.com/YegorMy/helios/internal/index"
)

type publication struct {
	Root          string `json:"root"`
	Ref           string `json:"ref"`
	Revision      string `json:"revision"`
	ContentDigest string `json:"content_digest"`
}

type lineError struct {
	Root      string `json:"root"`
	Operation string `json:"operation"`
	Error     string `json:"error"`
}

type lineStatus struct {
	Target        string      `json:"target"`
	Semantic      string      `json:"semantic"`
	BaseError     string      `json:"base_error,omitempty"`
	SemanticError string      `json:"semantic_error,omitempty"`
	Remaining     int         `json:"remaining"`
	Errors        []lineError `json:"errors,omitempty"`
	Discovered    []string    `json:"discovered,omitempty"`
}

type line struct {
	Project string `json:"project"`
	lineStatus
	EmbeddingTokens int           `json:"embedding_tokens,omitempty"`
	Published       []publication `json:"published,omitempty"`
	Removed         []string      `json:"removed,omitempty"`
}

// logger returns a writer of one project's results that skips unchanged lines.
func logger(out io.Writer, project string) func(index.ObservationResult) error {
	encoder := json.NewEncoder(out)
	var previous *lineStatus
	return func(result index.ObservationResult) error {
		status := lineStatus{Target: result.Base.Target, Semantic: "unavailable", Remaining: result.Group.Remaining, Discovered: result.Group.Discovered}
		if result.BaseErr != nil {
			status.Target = ""
			status.BaseError = result.BaseErr.Error()
		} else if status.Target != "" {
			if result.Base.Semantic.Err == nil {
				status.Semantic = "current"
			}
		}
		if result.Base.Semantic.Err != nil {
			status.SemanticError = result.Base.Semantic.Err.Error()
		}
		for _, e := range result.Group.Errors {
			status.Errors = append(status.Errors, lineError{e.Root, e.Operation, e.Err.Error()})
		}
		entry := line{Project: project, lineStatus: status, Removed: result.Group.Removed, EmbeddingTokens: result.EmbeddingTokens}
		for _, p := range result.Group.Publications {
			entry.Published = append(entry.Published, publication{p.Address.Root, p.Address.Ref, p.Build.Version, p.Build.ContentDigest})
		}
		if previous != nil && reflect.DeepEqual(*previous, status) && len(entry.Published) == 0 && len(entry.Removed) == 0 && entry.EmbeddingTokens == 0 {
			return nil
		}
		if err := encoder.Encode(entry); err != nil {
			return err
		}
		previous = &status
		return nil
	}
}
