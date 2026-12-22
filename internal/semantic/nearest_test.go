package semantic_test

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
)

func TestNearest(t *testing.T) {
	ctx := context.Background()
	c, err := catalog.Create(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	profile, err := semantic.ParseProfile([]byte(`{"embedder":{"provider":"local","dimensions":256}}`))
	if err != nil {
		t.Fatal(err)
	}
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(fragments []semantic.Fragment) semantic.Result {
		t.Helper()
		plan, err := semantic.Prepare(ctx, profile.Contract.ID(), fragments, func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
			return c.Find(ctx, profile.Contract.ID(), keys)
		}, profile.Contract.CharsPerToken)
		if err != nil {
			t.Fatal(err)
		}
		result, err := plan.Execute(ctx, profile.MaxTokens, profile.BatchTokens, local.Embed, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	base := prepare([]semantic.Fragment{
		{Path: "a-weak", StartLine: 1, EndLine: 1, Text: "weak", Input: "alpha gamma delta"},
		{Path: "b-changed", StartLine: 2, EndLine: 3, Text: "old changed", Input: "alpha beta"},
		{Path: "c-deleted", StartLine: 4, EndLine: 5, Text: "old deleted", Input: "alpha beta"},
		{Path: "d-shared", StartLine: 6, EndLine: 7, Text: "first shared", Input: "alpha", Language: "go", Kind: "function", Scope: "first"},
		{Path: "e-shared", StartLine: 8, EndLine: 9, Text: "second shared", Input: "alpha", Language: "text", Kind: "section", Scope: "second"},
		{Path: "f-zero", StartLine: 10, EndLine: 10, Text: "zero", Input: "..."},
		{Path: "z-best", StartLine: 11, EndLine: 12, Text: "best", Input: "alpha beta"},
	})
	view := catalog.View{Contract: profile.Contract, Version: "base", PolicyDigest: "policy", ContentDigest: "content"}
	err = c.SaveBase(ctx, catalog.Base{View: view, Files: []catalog.File{
		{Path: "a-weak", Digest: "a"}, {Path: "b-changed", Digest: "b"},
		{Path: "c-deleted", Digest: "c"}, {Path: "d-shared", Digest: "d"},
		{Path: "e-shared", Digest: "e"}, {Path: "f-zero", Digest: "f"}, {Path: "z-best", Digest: "z"},
	}}, base)
	if err != nil {
		t.Fatal(err)
	}
	delta := prepare([]semantic.Fragment{
		{Path: "b-changed", StartLine: 20, EndLine: 21, Text: "replacement", Input: "gamma"},
	})
	owner := "test"
	view.Version = "delta"
	err = c.SaveDelta(ctx, "selected", catalog.Retention{Owner: &owner}, catalog.Delta{View: view, Changes: []catalog.Change{
		{Path: "b-changed", Digest: "new"}, {Path: "c-deleted", Deleted: true},
	}}, delta)
	if err != nil {
		t.Fatal(err)
	}
	query, err := local.Query(ctx, "alpha beta")
	if err != nil {
		t.Fatal(err)
	}
	walk := func(visit func(semantic.Occurrence, []float32) error) error {
		return c.Walk(ctx, profile.Contract.ID(), "selected", visit)
	}
	matches, err := semantic.Nearest(query, 3, walk)
	if err != nil {
		t.Fatal(err)
	}
	want := []semantic.Occurrence{base.Occurrences[6], base.Occurrences[3], base.Occurrences[4]}
	if len(matches) != len(want) {
		t.Fatalf("matches: %#v", matches)
	}
	for i, match := range matches {
		if match.Occurrence != want[i] {
			t.Fatalf("match %d: %#v, want %#v", i, match.Occurrence, want[i])
		}
		t.Logf("%s:%d-%d score %.6f", match.Occurrence.Path, match.Occurrence.StartLine, match.Occurrence.EndLine, match.Score)
	}
	if math.Abs(matches[0].Score-1) > 1e-6 || math.Abs(matches[1].Score-1/math.Sqrt2) > 1e-6 || matches[1].Score != matches[2].Score {
		t.Fatalf("scores: %#v", matches)
	}
	if matches[1].Occurrence.Key != matches[2].Occurrence.Key {
		t.Fatal("shared input has different keys")
	}

	t.Run("zero and negative", func(t *testing.T) {
		walk := func(visit func(semantic.Occurrence, []float32) error) error {
			for _, vector := range [][]float32{{0, 0}, {-1, 0}, {0, 1}, {2, 0}} {
				if err := visit(semantic.Occurrence{}, vector); err != nil {
					return err
				}
			}
			return nil
		}
		got, err := semantic.Nearest([]float32{1, 0}, 2, walk)
		if err != nil || len(got) != 1 || got[0].Score != 1 {
			t.Fatalf("matches=%v err=%v", got, err)
		}
		got, err = semantic.Nearest([]float32{0, 0}, 2, walk)
		if err != nil || len(got) != 0 {
			t.Fatalf("zero query: matches=%v err=%v", got, err)
		}
	})
	t.Run("walk error", func(t *testing.T) {
		wantErr := errors.New("walk failed")
		got, err := semantic.Nearest([]float32{1}, 1, func(visit func(semantic.Occurrence, []float32) error) error {
			if err := visit(semantic.Occurrence{}, []float32{1}); err != nil {
				return err
			}
			return wantErr
		})
		if !errors.Is(err, wantErr) || got != nil {
			t.Fatalf("matches=%v err=%v", got, err)
		}
	})
}
