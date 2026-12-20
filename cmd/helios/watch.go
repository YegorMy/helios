package main

import (
	"encoding/json"
	"io"
	"reflect"

	"github.com/YegorMy/helios/internal/index"
)

type worktreeFlags []string

func (w *worktreeFlags) String() string { return "" }
func (w *worktreeFlags) Set(s string) error {
	*w = append(*w, s)
	return nil
}

type watchPublication struct {
	Root          string `json:"root"`
	Ref           string `json:"ref"`
	Revision      string `json:"revision"`
	ContentDigest string `json:"content_digest"`
}

type watchError struct {
	Root      string `json:"root"`
	Operation string `json:"operation"`
	Error     string `json:"error"`
}

type watchStatus struct {
	Target        string       `json:"target"`
	Graph         string       `json:"graph"`
	Semantic      string       `json:"semantic"`
	BaseError     string       `json:"base_error,omitempty"`
	GraphError    string       `json:"graph_error,omitempty"`
	SemanticError string       `json:"semantic_error,omitempty"`
	Remaining     int          `json:"remaining"`
	Errors        []watchError `json:"errors,omitempty"`
}

type watchLine struct {
	watchStatus
	EmbeddingTokens int                `json:"embedding_tokens,omitempty"`
	Published       []watchPublication `json:"published,omitempty"`
	Removed         []string           `json:"removed,omitempty"`
}

func watchOutput(out io.Writer) func(index.ObservationResult) error {
	encoder := json.NewEncoder(out)
	var previous *watchStatus
	return func(result index.ObservationResult) error {
		status := watchStatus{Target: result.Base.Target, Graph: "unavailable", Semantic: "unavailable", Remaining: result.Group.Remaining}
		if result.BaseErr != nil {
			status.Target = ""
			status.BaseError = result.BaseErr.Error()
		} else if status.Target != "" {
			if result.Base.Graph.Err == nil {
				status.Graph = "current"
			}
			if result.Base.Semantic.Err == nil {
				status.Semantic = "current"
			}
		}
		if result.Base.Graph.Err != nil {
			status.GraphError = result.Base.Graph.Err.Error()
		}
		if result.Base.Semantic.Err != nil {
			status.SemanticError = result.Base.Semantic.Err.Error()
		}
		for _, e := range result.Group.Errors {
			status.Errors = append(status.Errors, watchError{e.Root, e.Operation, e.Err.Error()})
		}
		line := watchLine{watchStatus: status, Removed: result.Group.Removed, EmbeddingTokens: result.EmbeddingTokens}
		for _, p := range result.Group.Publications {
			line.Published = append(line.Published, watchPublication{p.Address.Root, p.Address.Ref, p.Build.Version, p.Build.ContentDigest})
		}
		if previous != nil && reflect.DeepEqual(*previous, status) && len(line.Published) == 0 && len(line.Removed) == 0 && line.EmbeddingTokens == 0 {
			return nil
		}
		if err := encoder.Encode(line); err != nil {
			return err
		}
		previous = &status
		return nil
	}
}
