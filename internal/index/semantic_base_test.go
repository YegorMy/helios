package index

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func TestSemanticBaseCommitSequence(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "first line\nold second")
	write("b.yaml", "stable")
	a := commit("A")
	write("a.md", "first line\nnew second")
	b := commit("B")

	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	selection, err := source.Select(".", nil, source.DefaultMaxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{
		Repo: repo, Selection: selection,
		semantic: json.RawMessage(`{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1,"allow_embedding":true}`),
	}
	profile, err := store.SemanticProfile()
	if err != nil || profile == nil {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	var inputs []string
	embed := func(ctx context.Context, batch []string) ([][]float32, error) {
		inputs = append(inputs, batch...)
		return local.Embed(ctx, batch)
	}
	if _, err := store.AdvanceSemanticBase(ctx, db, a, "", *profile, embed); err == nil || len(inputs) != 0 {
		t.Fatalf("advance without base: inputs=%q err=%v", inputs, err)
	}
	first, err := store.BuildSemanticBase(ctx, db, a, "", *profile, embed)
	wantA := []string{
		"# a.md\n# Lines 1-1\n\nfirst line",
		"# a.md\n# Lines 2-2\n\nold second",
		"# b.yaml\n# Lines 1-1\n\nstable",
	}
	if err != nil || first.Version != a || first.Found != 0 || first.New != 3 || !reflect.DeepEqual(inputs, wantA) {
		t.Fatalf("A=%+v inputs=%q err=%v", first, inputs, err)
	}
	inputs = nil
	different := store
	different.MaxFileBytes--
	if _, err := different.AdvanceSemanticBase(ctx, db, b, "", *profile, embed); err == nil || len(inputs) != 0 {
		t.Fatalf("advance with changed selection: inputs=%q err=%v", inputs, err)
	}
	second, err := store.AdvanceSemanticBase(ctx, db, b, "", *profile, embed)
	wantB := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || second.Version != b || second.Found != 1 || second.New != 1 || second.EstimatedTokens != 8 || !reflect.DeepEqual(inputs, wantB) {
		t.Fatalf("B=%+v inputs=%q err=%v", second, inputs, err)
	}
	view, err := db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != b {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	type occurrence struct {
		path       string
		start, end int
		text       string
	}
	var got []occurrence
	err = db.Walk(ctx, view.FamilyID, "", func(o semantic.Occurrence, vector []float32) error {
		if len(vector) != 16 {
			t.Errorf("vector for %s:%d has %d dimensions", o.Path, o.StartLine, len(vector))
		}
		got = append(got, occurrence{o.Path, o.StartLine, o.EndLine, o.Text})
		return nil
	})
	want := []occurrence{{"a.md", 1, 1, "first line"}, {"a.md", 2, 2, "new second"}, {"b.yaml", 1, 1, "stable"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("walk=%+v err=%v", got, err)
	}
	inputs = nil
	unchanged, err := store.AdvanceSemanticBase(ctx, db, b, "", *profile, embed)
	if err != nil || unchanged.Version != b || unchanged.Found != 0 || unchanged.New != 0 || unchanged.EstimatedTokens != 0 || len(inputs) != 0 {
		t.Fatalf("unchanged=%+v inputs=%q err=%v", unchanged, inputs, err)
	}
}
