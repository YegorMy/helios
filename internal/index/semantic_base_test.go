package index

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func semanticFixture(t *testing.T, repo string) (Store, semantic.Profile, *[]string, func(context.Context, []string) ([][]float32, error)) {
	t.Helper()
	selection, err := source.Select(".", nil, source.DefaultMaxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{
		Repo: repo, Selection: selection,
		semantic: json.RawMessage(`{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1}`),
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
	return store, *profile, &inputs, embed
}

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
	store, p, recorded, embed := semanticFixture(t, repo)
	profile := &p
	if _, err := store.AdvanceSemanticBase(ctx, db, a, "", *profile, embed); err == nil || len(*recorded) != 0 {
		t.Fatalf("advance without base: inputs=%q err=%v", *recorded, err)
	}
	first, err := store.BuildSemanticBase(ctx, db, a, "", *profile, embed)
	wantA := []string{
		"# a.md\n# Lines 1-1\n\nfirst line",
		"# a.md\n# Lines 2-2\n\nold second",
		"# b.yaml\n# Lines 1-1\n\nstable",
	}
	if err != nil || first.Version != a || first.Found != 0 || first.New != 3 || !reflect.DeepEqual(*recorded, wantA) {
		t.Fatalf("A=%+v inputs=%q err=%v", first, *recorded, err)
	}
	*recorded = nil
	different := store
	different.MaxFileBytes--
	if _, err := different.AdvanceSemanticBase(ctx, db, b, "", *profile, embed); err == nil || len(*recorded) != 0 {
		t.Fatalf("advance with changed selection: inputs=%q err=%v", *recorded, err)
	}
	second, err := store.AdvanceSemanticBase(ctx, db, b, "", *profile, embed)
	wantB := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || second.Version != b || second.Found != 1 || second.New != 1 || second.EstimatedTokens != 8 || !reflect.DeepEqual(*recorded, wantB) {
		t.Fatalf("B=%+v inputs=%q err=%v", second, *recorded, err)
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
	*recorded = nil
	unchanged, err := store.AdvanceSemanticBase(ctx, db, b, "", *profile, embed)
	if err != nil || unchanged.Version != b || unchanged.Found != 0 || unchanged.New != 0 || unchanged.EstimatedTokens != 0 || len(*recorded) != 0 {
		t.Fatalf("unchanged=%+v inputs=%q err=%v", unchanged, *recorded, err)
	}
}

func TestSemanticWorktreeCommitSequence(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "first line\nold second")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	base, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	wantA := []string{"# a.md\n# Lines 1-1\n\nfirst line", "# a.md\n# Lines 2-2\n\nold second"}
	if err != nil || base.Version != a || base.Found != 0 || base.New != 2 || !reflect.DeepEqual(*inputs, wantA) {
		t.Fatalf("base A=%+v inputs=%q err=%v", base, *inputs, err)
	}
	*inputs = nil
	write("a.md", "first line\nnew second")
	address, work, err := store.UpdateSemanticWorktree(ctx, db, "owner-1", "", profile, embed)
	wantInput := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || work.Version != a || work.ContentDigest == base.ContentDigest || work.Found != 1 || work.New != 1 || !reflect.DeepEqual(*inputs, wantInput) {
		t.Fatalf("worktree=%+v inputs=%q err=%v", work, *inputs, err)
	}
	walk := func(name string, want []string) {
		t.Helper()
		var got []string
		err := db.Walk(ctx, profile.Contract.ID(), name, func(o semantic.Occurrence, vector []float32) error {
			if o.Path != "a.md" || o.StartLine != len(got)+1 || o.EndLine != o.StartLine || len(vector) != 16 {
				t.Errorf("occurrence=%+v vector dimensions=%d", o, len(vector))
			}
			got = append(got, o.Text)
			return nil
		})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("walk %q=%q want=%q err=%v", name, got, want, err)
		}
	}
	old := []string{"first line", "old second"}
	updated := []string{"first line", "new second"}
	walk("", old)
	walk(address.String(), updated)
	view, err := db.View(ctx, profile.Contract, address.String())
	if err != nil || view.Version != a || view.ContentDigest != work.ContentDigest || !reflect.DeepEqual(view.WorktreePaths, []string{"a.md"}) {
		t.Fatalf("dirty view=%+v err=%v", view, err)
	}

	b := commit("B")
	*inputs = nil
	nextAddress, clean, err := store.UpdateSemanticWorktree(ctx, db, "owner-2", "", profile, embed)
	if err != nil || nextAddress != address || clean.Version != b || clean.ContentDigest != work.ContentDigest || clean.Found != 0 || clean.New != 0 || len(*inputs) != 0 {
		t.Fatalf("clean address=%+v build=%+v inputs=%q err=%v", nextAddress, clean, *inputs, err)
	}
	view, err = db.View(ctx, profile.Contract, address.String())
	if err != nil || view.Version != b || view.ContentDigest != clean.ContentDigest || len(view.WorktreePaths) != 0 {
		t.Fatalf("clean view=%+v err=%v", view, err)
	}
	maintained, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(maintained) != 2 || maintained[1].Name != address.String() || !reflect.DeepEqual(maintained[1].Owners, []string{"owner-1", "owner-2"}) || maintained[1].CacheAt != nil {
		t.Fatalf("maintenance=%+v err=%v", maintained, err)
	}
	walk(address.String(), updated)
	walk("", old)

	*inputs = nil
	advanced, err := store.AdvanceSemanticBase(ctx, db, b, "", profile, embed)
	if err != nil || advanced.Version != b || advanced.ContentDigest != clean.ContentDigest || advanced.Found != 2 || advanced.New != 0 || len(*inputs) != 0 {
		t.Fatalf("base B=%+v inputs=%q err=%v", advanced, *inputs, err)
	}
	view, err = db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != b || view.ContentDigest != clean.ContentDigest {
		t.Fatalf("base view=%+v err=%v", view, err)
	}
	walk("", updated)
	walk(address.String(), updated)
}
