package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/semantic"
)

func TestBaseRoundTrip(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	if _, err := Open(ctx, path); err == nil {
		t.Fatal("opened missing catalog")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open created a file: %v", err)
	}
	c, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{
		Embedder:       semantic.EmbedderOptions{Protocol: "test", Dimensions: 2},
		TokenAlgorithm: "utf16-v1", CharsPerToken: 4, TextAlgorithm: "test", TextChunkLines: 10,
	}
	fragments := []semantic.Fragment{
		{Path: "a", StartLine: 1, EndLine: 2, Text: "first", Input: "shared", Language: "go", Kind: "function", Scope: "A"},
		{Path: "a", StartLine: 1, EndLine: 2, Text: "second", Input: "different", Language: "go", Kind: "method", Scope: "B"},
		{Path: "b", StartLine: 4, EndLine: 5, Text: "shared text", Input: "shared", Language: "text"},
	}
	plan, err := semantic.Prepare(ctx, contract.ID(), fragments, func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, contract.ID(), keys)
	}, contract.CharsPerToken)
	if err != nil || plan.Missing() != 2 {
		t.Fatalf("prepare: missing=%d err=%v", plan.Missing(), err)
	}
	calls := 0
	embed := func(_ context.Context, inputs []string) ([][]float32, error) {
		calls++
		vectors := make([][]float32, len(inputs))
		for i, input := range inputs {
			vectors[i] = []float32{float32(len(input)), -0.25}
		}
		return vectors, nil
	}
	result, err := plan.Execute(ctx, 100, 100, embed, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := Base{
		View:  View{Contract: contract, Version: "version", PolicyDigest: "policy", ContentDigest: "content"},
		Files: []File{{"a", "digest-a"}, {"b", "digest-b"}, {"empty", "digest-empty"}},
	}
	if err := c.SaveBase(ctx, base, result); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveBase(ctx, base, result); err == nil {
		t.Fatal("replaced existing base")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := c.View(ctx, contract, "")
	if err != nil {
		t.Fatal(err)
	}
	base.FamilyID = contract.ID()
	if !reflect.DeepEqual(got, base.View) {
		t.Fatalf("base: %#v, want %#v", got, base.View)
	}
	files, err := c.Files(ctx, got.FamilyID, "")
	if err != nil || !reflect.DeepEqual(files, base.Files) {
		t.Fatalf("files: %#v, err: %v", files, err)
	}
	other := contract
	other.Embedder.Dimensions++
	if _, err := c.View(ctx, other, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("other contract: %v", err)
	}
	var occurrences []semantic.Occurrence
	var vectors [][]float32
	if err := c.Walk(ctx, got.FamilyID, "", func(o semantic.Occurrence, v []float32) error {
		occurrences = append(occurrences, o)
		vectors = append(vectors, v)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantVectors := [][]float32{{6, -0.25}, {9, -0.25}, {6, -0.25}}
	if !reflect.DeepEqual(occurrences, result.Occurrences) || !reflect.DeepEqual(vectors, wantVectors) {
		t.Fatalf("occurrences: %#v, vectors: %#v", occurrences, vectors)
	}
	keys := make([]semantic.Key, 805)
	keys[0], keys[804] = result.NewVectors[0].Key, result.NewVectors[1].Key
	found, err := c.Find(ctx, got.FamilyID, keys)
	if err != nil || len(found) != 2 {
		t.Fatalf("find across batches: %v, %v", found, err)
	}
	plan, err = semantic.Prepare(ctx, got.FamilyID, fragments, func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, got.FamilyID, keys)
	}, contract.CharsPerToken)
	if err != nil || plan.Missing() != 0 || plan.Found() != 2 {
		t.Fatalf("repeat prepare: found=%d missing=%d err=%v", plan.Found(), plan.Missing(), err)
	}
	repeated, err := plan.Execute(ctx, 100, 100, embed, nil)
	if err != nil || calls != 1 || len(repeated.NewVectors) != 0 {
		t.Fatalf("repeat execute: calls=%d result=%#v err=%v", calls, repeated, err)
	}
}

func TestDeltaViews(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	c, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}, CharsPerToken: 4}
	find := func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, contract.ID(), keys)
	}
	var sent []string
	embed := func(_ context.Context, inputs []string) ([][]float32, error) {
		sent = append(sent, inputs...)
		out := make([][]float32, len(inputs))
		for i, input := range inputs {
			out[i] = []float32{float32(len(input)), -0.5}
		}
		return out, nil
	}
	baseFragments := []semantic.Fragment{
		{Path: "changed", StartLine: 1, EndLine: 2, Text: "old shared", Input: "shared"},
		{Path: "changed", StartLine: 3, EndLine: 4, Text: "old other", Input: "old"},
		{Path: "deleted", StartLine: 5, EndLine: 6, Text: "deleted", Input: "deleted"},
		{Path: "empty", StartLine: 7, EndLine: 8, Text: "was nonempty", Input: "empty"},
		{Path: "untouched", StartLine: 9, EndLine: 10, Text: "untouched", Input: "shared"},
	}
	plan, err := semantic.Prepare(ctx, contract.ID(), baseFragments, find, 4)
	if err != nil {
		t.Fatal(err)
	}
	baseResult, err := plan.Execute(ctx, 100, 100, embed, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := Base{View: View{Contract: contract, Version: "base-v", PolicyDigest: "base-p", ContentDigest: "base-c"}, Files: []File{
		{"changed", "base-changed"}, {"deleted", "base-deleted"}, {"empty", "base-empty"}, {"untouched", "base-untouched"},
	}}
	if err := c.SaveBase(ctx, base, baseResult); err != nil {
		t.Fatal(err)
	}
	sent = nil
	changed := []semantic.Fragment{
		{Path: "changed", StartLine: 20, EndLine: 21, Text: "moved shared", Input: "shared", Language: "go", Kind: "function", Scope: "new"},
		{Path: "changed", StartLine: 22, EndLine: 23, Text: "new text", Input: "new"},
	}
	plan, err = semantic.Prepare(ctx, contract.ID(), changed, find, 4)
	if err != nil || plan.Found() != 1 || plan.Missing() != 1 {
		t.Fatalf("prepare found=%d missing=%d err=%v", plan.Found(), plan.Missing(), err)
	}
	deltaResult, err := plan.Execute(ctx, 100, 100, embed, nil)
	if err != nil || !reflect.DeepEqual(sent, []string{"new"}) || len(deltaResult.NewVectors) != 1 {
		t.Fatalf("execute sent=%v vectors=%d err=%v", sent, len(deltaResult.NewVectors), err)
	}
	first := Delta{View: View{Contract: contract, Version: "first-v", PolicyDigest: "first-p", ContentDigest: "first-c"}, Changes: []Change{
		{Path: "changed", Digest: "first-changed"}, {Path: "deleted", Deleted: true}, {Path: "empty", Digest: "first-empty"},
	}}
	if err := c.SaveDelta(ctx, "first", ownedBy("p"), first, deltaResult); err != nil {
		t.Fatal(err)
	}
	second := Delta{View: View{Contract: contract, Version: "second-v", PolicyDigest: "second-p", ContentDigest: "second-c"}}
	if err := c.SaveDelta(ctx, "second", ownedBy("p"), second, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveDelta(ctx, "first", ownedBy("p"), first, deltaResult); err == nil {
		t.Fatal("replaced published view")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	base.View.FamilyID = contract.ID()
	first.View.FamilyID = contract.ID()
	second.View.FamilyID = contract.ID()
	firstFiles := []File{{"changed", "first-changed"}, {"empty", "first-empty"}, {"untouched", "base-untouched"}}
	firstOccurrences := append(append([]semantic.Occurrence{}, deltaResult.Occurrences...), baseResult.Occurrences[4])
	cases := []struct {
		name        string
		view        View
		files       []File
		occurrences []semantic.Occurrence
		vectors     [][]float32
	}{
		{"", base.View, base.Files, baseResult.Occurrences, [][]float32{{6, -0.5}, {3, -0.5}, {7, -0.5}, {5, -0.5}, {6, -0.5}}},
		{"first", first.View, firstFiles, firstOccurrences, [][]float32{{6, -0.5}, {3, -0.5}, {6, -0.5}}},
		{"second", second.View, base.Files, baseResult.Occurrences, [][]float32{{6, -0.5}, {3, -0.5}, {7, -0.5}, {5, -0.5}, {6, -0.5}}},
	}
	for _, tc := range cases {
		got, err := c.View(ctx, contract, tc.name)
		if err != nil || !reflect.DeepEqual(got, tc.view) {
			t.Fatalf("view %q: %#v err=%v", tc.name, got, err)
		}
		files, err := c.Files(ctx, got.FamilyID, tc.name)
		if err != nil || !reflect.DeepEqual(files, tc.files) {
			t.Fatalf("files %q: %#v err=%v", tc.name, files, err)
		}
		var occurrences []semantic.Occurrence
		var vectors [][]float32
		err = c.Walk(ctx, got.FamilyID, tc.name, func(o semantic.Occurrence, v []float32) error {
			occurrences = append(occurrences, o)
			vectors = append(vectors, v)
			return nil
		})
		if err != nil || !reflect.DeepEqual(occurrences, tc.occurrences) || !reflect.DeepEqual(vectors, tc.vectors) {
			t.Fatalf("walk %q: %#v vectors=%v err=%v", tc.name, occurrences, vectors, err)
		}
	}
	if _, err := c.View(ctx, contract, "unknown"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown view: %v", err)
	}
	if _, err := c.Files(ctx, contract.ID(), "unknown"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown files: %v", err)
	}
	if err := c.Walk(ctx, contract.ID(), "unknown", func(semantic.Occurrence, []float32) error { return nil }); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown walk: %v", err)
	}
	var fileCount, vectorCount, occurrenceCount int
	if err := c.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM files), (SELECT count(*) FROM vectors), (SELECT count(*) FROM occurrences)`).Scan(&fileCount, &vectorCount, &occurrenceCount); err != nil {
		t.Fatal(err)
	}
	if fileCount != 7 || vectorCount != 5 || occurrenceCount != 7 {
		t.Fatalf("physical rows files=%d vectors=%d occurrences=%d", fileCount, vectorCount, occurrenceCount)
	}
}

func catalogPrepare(t *testing.T, ctx context.Context, c *Catalog, id string) (func([]semantic.Fragment) semantic.Result, *[]string) {
	t.Helper()
	find := func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, id, keys)
	}
	var sent []string
	embed := func(_ context.Context, inputs []string) ([][]float32, error) {
		sent = append(sent, inputs...)
		vectors := make([][]float32, len(inputs))
		for i, input := range inputs {
			vectors[i] = []float32{float32(input[0]), -float32(input[0])}
		}
		return vectors, nil
	}
	prepare := func(fragments []semantic.Fragment) semantic.Result {
		t.Helper()
		plan, err := semantic.Prepare(ctx, id, fragments, find, 4)
		if err != nil {
			t.Fatal(err)
		}
		result, err := plan.Execute(ctx, 100, 100, embed, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	return prepare, &sent
}

func catalogFragment(path, input string, line int) semantic.Fragment {
	return semantic.Fragment{Path: path, Input: input, Text: input, StartLine: line, EndLine: line + 1, Language: "go", Kind: "function", Scope: input}
}

func ownedBy(owner string) Retention { return Retention{Owner: &owner} }

type viewCase struct {
	name        string
	view        View
	files       []File
	occurrences []semantic.Occurrence
	vectors     [][]float32
}

func checkCatalogViews(t *testing.T, ctx context.Context, c *Catalog, contract semantic.Contract, cases []viewCase) {
	t.Helper()
	for _, tc := range cases {
		got, err := c.View(ctx, contract, tc.name)
		if err != nil || !reflect.DeepEqual(got, tc.view) {
			t.Fatalf("view %q: %#v err=%v", tc.name, got, err)
		}
		files, err := c.Files(ctx, contract.ID(), tc.name)
		if err != nil || !reflect.DeepEqual(files, tc.files) {
			t.Fatalf("files %q: %#v err=%v", tc.name, files, err)
		}
		var occurrences []semantic.Occurrence
		var vectors [][]float32
		err = c.Walk(ctx, contract.ID(), tc.name, func(o semantic.Occurrence, v []float32) error {
			occurrences = append(occurrences, o)
			vectors = append(vectors, v)
			return nil
		})
		if err != nil || !reflect.DeepEqual(occurrences, tc.occurrences) || !reflect.DeepEqual(vectors, tc.vectors) {
			t.Fatalf("walk %q: %#v vectors=%v err=%v", tc.name, occurrences, vectors, err)
		}
	}
}

func TestAdvanceBasePreservesViews(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	c, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}, CharsPerToken: 4}
	id := contract.ID()
	prepare, sent := catalogPrepare(t, ctx, c, id)
	fragment := catalogFragment
	baseResult := prepare([]semantic.Fragment{
		fragment("gone", "G", 3), fragment("keep", "K", 5), fragment("main", "A", 7), fragment("stale", "S", 9),
	})
	base := View{Contract: contract, Version: "base-old", PolicyDigest: "base-p", ContentDigest: "base-c"}
	if err := c.SaveBase(ctx, Base{View: base, Files: []File{
		{"gone", "G"}, {"keep", "K"}, {"main", "A"}, {"stale", "S"},
	}}, baseResult); err != nil {
		t.Fatal(err)
	}
	firstResult := prepare([]semantic.Fragment{fragment("main", "B", 11)})
	first := View{Contract: contract, Version: "first", PolicyDigest: "first-p", ContentDigest: "first-c"}
	if err := c.SaveDelta(ctx, "first", ownedBy("p"), Delta{View: first, Changes: []Change{
		{Path: "main", Digest: "B"}, {Path: "gone", Deleted: true}, {Path: "stale", Digest: "empty"},
	}}, firstResult); err != nil {
		t.Fatal(err)
	}
	second := View{Contract: contract, Version: "second", PolicyDigest: "second-p", ContentDigest: "second-c"}
	if err := c.SaveDelta(ctx, "second", ownedBy("p"), Delta{View: second, Changes: []Change{{Path: "stale", Deleted: true}}}, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	*sent = nil
	newResult := prepare([]semantic.Fragment{fragment("main", "B", 11), fragment("new", "K", 13)})
	if len(*sent) != 0 || newResult.Found != 2 || len(newResult.NewVectors) != 0 {
		t.Fatalf("advance calculations: sent=%v found=%d vectors=%d", *sent, newResult.Found, len(newResult.NewVectors))
	}
	base.Version, base.PolicyDigest, base.ContentDigest = "base-new", "new-p", "new-c"
	if err := c.AdvanceBase(ctx, base, []Change{
		{Path: "main", Digest: "B"}, {Path: "gone", Deleted: true},
		{Path: "stale", Deleted: true}, {Path: "new", Digest: "K"},
	}, newResult); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	base.FamilyID, first.FamilyID, second.FamilyID = id, id, id
	cases := []viewCase{
		{"", base, []File{{"keep", "K"}, {"main", "B"}, {"new", "K"}},
			[]semantic.Occurrence{baseResult.Occurrences[1], newResult.Occurrences[0], newResult.Occurrences[1]},
			[][]float32{{75, -75}, {66, -66}, {75, -75}}},
		{"first", first, []File{{"keep", "K"}, {"main", "B"}, {"stale", "empty"}},
			[]semantic.Occurrence{baseResult.Occurrences[1], firstResult.Occurrences[0]},
			[][]float32{{75, -75}, {66, -66}}},
		{"second", second, []File{{"gone", "G"}, {"keep", "K"}, {"main", "A"}},
			[]semantic.Occurrence{baseResult.Occurrences[0], baseResult.Occurrences[1], baseResult.Occurrences[2]},
			[][]float32{{71, -71}, {75, -75}, {65, -65}}},
	}
	checkCatalogViews(t, ctx, c, contract, cases)
	var redundant, vectorCount int
	if err := c.db.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM files WHERE family = ? AND view = 'first' AND path IN ('main', 'gone')) +
  (SELECT count(*) FROM files WHERE family = ? AND view = 'second' AND path = 'stale'),
  (SELECT count(*) FROM vectors WHERE family = ?)`, id, id, id).Scan(&redundant, &vectorCount); err != nil {
		t.Fatal(err)
	}
	keys := []semantic.Key{baseResult.Occurrences[0].Key, baseResult.Occurrences[1].Key,
		baseResult.Occurrences[2].Key, baseResult.Occurrences[3].Key, firstResult.Occurrences[0].Key}
	found, err := c.Find(ctx, id, keys)
	if err != nil || redundant != 0 || vectorCount != 4 || len(found) != 4 {
		t.Fatalf("physical rows: redundant=%d vectors=%d found=%v err=%v", redundant, vectorCount, found, err)
	}
	for i, key := range keys {
		_, ok := found[key]
		if ok != (i != 3) {
			t.Fatalf("physical vector %d: present=%v", i, ok)
		}
	}
}

func TestAdvanceDeltaPreservesOtherPaths(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	c, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}, CharsPerToken: 4}
	id := contract.ID()
	prepare, sent := catalogPrepare(t, ctx, c, id)
	baseResult := prepare([]semantic.Fragment{catalogFragment("a", "A", 1), catalogFragment("b", "B", 3), catalogFragment("c", "C", 5)})
	base := View{Contract: contract, Version: "base", PolicyDigest: "base-p", ContentDigest: "base-c"}
	baseFiles := []File{{"a", "A"}, {"b", "B"}, {"c", "C"}, {"f", "F"}}
	if err := c.SaveBase(ctx, Base{View: base, Files: baseFiles}, baseResult); err != nil {
		t.Fatal(err)
	}
	firstResult := prepare([]semantic.Fragment{catalogFragment("a", "X", 10), catalogFragment("b", "Y", 12), catalogFragment("d", "D", 14)})
	first := View{Contract: contract, Version: "first", PolicyDigest: "first-p", ContentDigest: "first-c"}
	if err := c.SaveDelta(ctx, "first", ownedBy("p"), Delta{View: first, Changes: []Change{
		{Path: "a", Digest: "X"}, {Path: "b", Digest: "Y"}, {Path: "d", Digest: "D"},
	}}, firstResult); err != nil {
		t.Fatal(err)
	}
	second := View{Contract: contract, Version: "second", PolicyDigest: "second-p", ContentDigest: "second-c"}
	if err := c.SaveDelta(ctx, "second", ownedBy("p"), Delta{View: second}, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	*sent = nil
	result := prepare([]semantic.Fragment{catalogFragment("a", "A", 100), catalogFragment("e", "D", 20), catalogFragment("e", "N", 22)})
	if !reflect.DeepEqual(*sent, []string{"N"}) || result.Found != 2 || len(result.NewVectors) != 1 {
		t.Fatalf("advance calculations: sent=%v found=%d vectors=%d", *sent, result.Found, len(result.NewVectors))
	}
	first.Version, first.PolicyDigest, first.ContentDigest = "first-new", "new-p", "new-c"
	changes := []Change{
		{Path: "a", Digest: "A"}, {Path: "c", Deleted: true}, {Path: "d", Deleted: true},
		{Path: "e", Digest: "DN"}, {Path: "f", Digest: "empty"}, {Path: "absent", Deleted: true},
	}
	if err := c.AdvanceDelta(ctx, "", first, changes, result); err == nil {
		t.Fatal("updated base using empty delta name")
	}
	if err := c.AdvanceDelta(ctx, "unknown", first, changes, result); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("updated unknown view: %v", err)
	}
	if err := c.AdvanceDelta(ctx, "first", first, changes, result); err != nil {
		t.Fatal(err)
	}
	broken := first
	broken.Version = "not-published"
	if err := c.AdvanceDelta(ctx, "first", broken, []Change{{Path: "b", Digest: "broken"}},
		semantic.Result{Occurrences: []semantic.Occurrence{{Path: "b"}}}); err == nil {
		t.Fatal("published an occurrence without a vector")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	base.FamilyID, first.FamilyID, second.FamilyID = id, id, id
	baseVectors := [][]float32{{65, -65}, {66, -66}, {67, -67}}
	checkCatalogViews(t, ctx, c, contract, []viewCase{
		{"", base, baseFiles, baseResult.Occurrences, baseVectors},
		{"second", second, baseFiles, baseResult.Occurrences, baseVectors},
		{"first", first, []File{{"a", "A"}, {"b", "Y"}, {"e", "DN"}, {"f", "empty"}},
			[]semantic.Occurrence{baseResult.Occurrences[0], firstResult.Occurrences[1], result.Occurrences[1], result.Occurrences[2]},
			[][]float32{{65, -65}, {89, -89}, {68, -68}, {78, -78}}},
	})
	var redundant, count int
	if err := c.db.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM files WHERE family = ? AND view = 'first' AND path IN ('a', 'd', 'absent')),
  (SELECT count(*) FROM vectors WHERE family = ?)`, id, id).Scan(&redundant, &count); err != nil {
		t.Fatal(err)
	}
	keys := []semantic.Key{firstResult.Occurrences[0].Key, firstResult.Occurrences[2].Key}
	found, err := c.Find(ctx, id, keys)
	if err != nil || redundant != 0 || count != 6 || len(found) != 1 {
		t.Fatalf("physical rows: redundant=%d vectors=%d found=%v err=%v", redundant, count, found, err)
	}
	if _, ok := found[keys[1]]; !ok || result.Occurrences[1].Key != keys[1] {
		t.Fatal("D vector was not reused")
	}
}

func TestViewOwnersRelease(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	c, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}, CharsPerToken: 4}
	id := contract.ID()
	prepare, _ := catalogPrepare(t, ctx, c, id)
	baseResult := prepare([]semantic.Fragment{catalogFragment("a", "A", 1)})
	base := View{FamilyID: id, Contract: contract, Version: "base", PolicyDigest: "base-p", ContentDigest: "base-c"}
	if err := c.SaveBase(ctx, Base{View: base, Files: []File{{"a", "A"}}}, baseResult); err != nil {
		t.Fatal(err)
	}
	firstResult := prepare([]semantic.Fragment{catalogFragment("x", "X", 3), catalogFragment("x", "D", 5)})
	first := View{FamilyID: id, Contract: contract, Version: "first", PolicyDigest: "first-p", ContentDigest: "first-c"}
	if err := c.SaveDelta(ctx, "first", ownedBy("p"), Delta{View: first, Changes: []Change{
		{Path: "a", Deleted: true}, {Path: "x", Digest: "XD"},
	}}, firstResult); err != nil {
		t.Fatal(err)
	}
	secondResult := prepare([]semantic.Fragment{catalogFragment("d", "D", 7)})
	second := View{FamilyID: id, Contract: contract, Version: "second", PolicyDigest: "second-p", ContentDigest: "second-c"}
	if err := c.SaveDelta(ctx, "second", ownedBy("p"), Delta{View: second, Changes: []Change{{Path: "d", Digest: "D"}}}, secondResult); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.AddOwner(ctx, id, "first", "q"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.AdvanceBase(ctx, base, nil, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	if err := c.AdvanceDelta(ctx, "first", first, nil, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	reopen := func() {
		t.Helper()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		c, err = Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	defer func() { c.Close() }()
	if err := c.RemoveOwner(ctx, id, "first", "p"); err != nil {
		t.Fatal(err)
	}
	keys := []semantic.Key{baseResult.Occurrences[0].Key, firstResult.Occurrences[0].Key, firstResult.Occurrences[1].Key}
	firstCase := viewCase{"first", first, []File{{"x", "XD"}}, firstResult.Occurrences, [][]float32{{88, -88}, {68, -68}}}
	checkCatalogViews(t, ctx, c, contract, []viewCase{firstCase})
	found, err := c.Find(ctx, id, keys)
	if err != nil || len(found) != 3 {
		t.Fatalf("keys after p: %v err=%v", found, err)
	}
	reopen()
	if err := c.RemoveOwner(ctx, id, "first", "q"); err != nil {
		t.Fatal(err)
	}
	reopen()
	if _, err := c.View(ctx, contract, "first"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("removed view: %v", err)
	}
	var files, occurrences, owners, secondOwner int
	if err := c.db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM files WHERE family = ? AND view = 'first'),
 (SELECT count(*) FROM occurrences WHERE family = ? AND view = 'first'),
 (SELECT count(*) FROM view_owners WHERE family = ? AND view = 'first'),
 (SELECT count(*) FROM view_owners WHERE family = ? AND view = 'second' AND owner = 'p')`,
		id, id, id, id).Scan(&files, &occurrences, &owners, &secondOwner); err != nil {
		t.Fatal(err)
	}
	if files != 0 || occurrences != 0 || owners != 0 || secondOwner != 1 {
		t.Fatalf("physical rows: files=%d occurrences=%d owners=%d secondOwner=%d", files, occurrences, owners, secondOwner)
	}
	found, err = c.Find(ctx, id, keys)
	if err != nil || len(found) != 2 {
		t.Fatalf("keys after q: %v err=%v", found, err)
	}
	if _, ok := found[keys[0]]; !ok {
		t.Fatal("base key A missing")
	}
	if _, ok := found[keys[1]]; ok {
		t.Fatal("key X still present")
	}
	if _, ok := found[keys[2]]; !ok {
		t.Fatal("shared key D missing")
	}
	checkCatalogViews(t, ctx, c, contract, []viewCase{
		{"", base, []File{{"a", "A"}}, baseResult.Occurrences, [][]float32{{65, -65}}},
		{"second", second, []File{{"a", "A"}, {"d", "D"}},
			[]semantic.Occurrence{baseResult.Occurrences[0], secondResult.Occurrences[0]}, [][]float32{{65, -65}, {68, -68}}},
	})
}

func TestIndependentViewCache(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	c, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2}, CharsPerToken: 4}
	id := contract.ID()
	prepare, _ := catalogPrepare(t, ctx, c, id)
	baseResult := prepare([]semantic.Fragment{catalogFragment("a", "A", 1)})
	base := View{FamilyID: id, Contract: contract, Version: "base"}
	if err := c.SaveBase(ctx, Base{View: base, Files: []File{{"a", "A"}}}, baseResult); err != nil {
		t.Fatal(err)
	}
	day0 := time.Date(2026, 1, 1, 12, 0, 0, 123, time.UTC)
	day := func(n int) time.Time { return day0.Add(time.Duration(n) * 24 * time.Hour) }
	firstResult := prepare([]semantic.Fragment{catalogFragment("x", "X", 3)})
	first := View{FamilyID: id, Contract: contract, Version: "first"}
	if err := c.SaveDelta(ctx, "first", Retention{CacheAt: &day0}, Delta{View: first, Changes: []Change{
		{Path: "a", Deleted: true}, {Path: "x", Digest: "X"},
	}}, firstResult); err != nil {
		t.Fatal(err)
	}
	if err := c.AddOwner(ctx, id, "first", "client"); err != nil {
		t.Fatal(err)
	}
	secondResult := prepare([]semantic.Fragment{catalogFragment("y", "Y", 5)})
	second := View{FamilyID: id, Contract: contract, Version: "second"}
	if err := c.SaveDelta(ctx, "second", ownedBy("watch"), Delta{View: second, Changes: []Change{
		{Path: "y", Digest: "Y"},
	}}, secondResult); err != nil {
		t.Fatal(err)
	}
	checkMaintenance := func(boundary time.Time, want []MaintenanceView) {
		t.Helper()
		got, err := c.Maintenance(ctx, boundary)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("maintenance at %s: %#v, want %#v, err=%v", boundary, got, want, err)
		}
	}
	baseMeta := MaintenanceView{FamilyID: id, Version: "base", Occurrences: 1}
	firstMeta := MaintenanceView{FamilyID: id, Name: "first", Version: "first", Owners: []string{"client"}, CacheAt: &day0, CacheExpired: true, Occurrences: 1}
	secondMeta := MaintenanceView{FamilyID: id, Name: "second", Version: "second", Owners: []string{"watch"}, Occurrences: 1}
	checkMaintenance(day(0).Add(-time.Nanosecond), []MaintenanceView{
		baseMeta, {FamilyID: id, Name: "first", Version: "first", Owners: []string{"client"}, CacheAt: &day0, Occurrences: 1}, secondMeta,
	})
	checkMaintenance(day(0), []MaintenanceView{baseMeta, firstMeta, secondMeta})
	if err := c.KeepCache(ctx, id, "second", day0); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveOwner(ctx, id, "second", "watch"); err != nil {
		t.Fatal(err)
	}
	if err := c.KeepCache(ctx, id, "second", day(4)); err != nil {
		t.Fatal(err)
	}
	if err := c.AdvanceBase(ctx, base, nil, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	if err := c.AdvanceDelta(ctx, "first", first, nil, semantic.Result{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	firstCase := viewCase{"first", first, []File{{"x", "X"}}, firstResult.Occurrences, [][]float32{{88, -88}}}
	secondCase := viewCase{"second", second, []File{{"a", "A"}, {"y", "Y"}},
		[]semantic.Occurrence{baseResult.Occurrences[0], secondResult.Occurrences[0]}, [][]float32{{65, -65}, {89, -89}}}
	checkCatalogViews(t, ctx, c, contract, []viewCase{firstCase, secondCase})
	day4 := day(4)
	secondMeta.Owners, secondMeta.CacheAt = nil, &day4
	checkMaintenance(day(8).Add(-7*24*time.Hour), []MaintenanceView{baseMeta, firstMeta, secondMeta})
	checkCatalogViews(t, ctx, c, contract, []viewCase{firstCase, secondCase})
	if err := c.RemoveCache(ctx, id, "first"); err != nil {
		t.Fatal(err)
	}
	firstMeta.CacheAt, firstMeta.CacheExpired = nil, false
	checkMaintenance(day(1), []MaintenanceView{baseMeta, firstMeta, secondMeta})
	checkCatalogViews(t, ctx, c, contract, []viewCase{firstCase, secondCase})
	if err := c.RemoveOwner(ctx, id, "first", "client"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.View(ctx, contract, "first"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("first view after client leaves: %v", err)
	}
	checkCatalogViews(t, ctx, c, contract, []viewCase{secondCase})
	checkMaintenance(day(4).Add(-time.Nanosecond), []MaintenanceView{baseMeta, secondMeta})
	secondMeta.CacheExpired = true
	checkMaintenance(day(4), []MaintenanceView{baseMeta, secondMeta})
	checkMaintenance(day(12).Add(-7*24*time.Hour), []MaintenanceView{baseMeta, secondMeta})
	checkCatalogViews(t, ctx, c, contract, []viewCase{secondCase})
	if err := c.RemoveCache(ctx, id, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.View(ctx, contract, "second"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second view after cache removal: %v", err)
	}
	keys := []semantic.Key{baseResult.Occurrences[0].Key, firstResult.Occurrences[0].Key, secondResult.Occurrences[0].Key}
	found, err := c.Find(ctx, id, keys)
	if _, ok := found[keys[0]]; err != nil || len(found) != 1 || !ok {
		t.Fatalf("remaining keys: %v, %v", found, err)
	}
	var views, files, occurrences, owners, caches int
	if err := c.db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM views), (SELECT count(*) FROM files),
 (SELECT count(*) FROM occurrences), (SELECT count(*) FROM view_owners),
 (SELECT count(*) FROM view_cache)`).Scan(&views, &files, &occurrences, &owners, &caches); err != nil {
		t.Fatal(err)
	}
	if views != 1 || files != 1 || occurrences != 1 || owners != 0 || caches != 0 {
		t.Fatalf("remaining rows: views=%d files=%d occurrences=%d owners=%d caches=%d", views, files, occurrences, owners, caches)
	}
	checkCatalogViews(t, ctx, c, contract, []viewCase{
		{"", base, []File{{"a", "A"}}, baseResult.Occurrences, [][]float32{{65, -65}}},
	})
	checkMaintenance(day(12), []MaintenanceView{baseMeta})
}

func TestMaintenanceFamilies(t *testing.T) {
	ctx := context.Background()
	c, err := Create(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cacheAt := time.Date(2026, 1, 1, 0, 0, 0, 456, time.UTC)
	var want []MaintenanceView
	for i := range 2 {
		contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "test", Dimensions: 2 + i}, CharsPerToken: 4}
		id := contract.ID()
		prepare, _ := catalogPrepare(t, ctx, c, id)
		baseResult := prepare([]semantic.Fragment{catalogFragment("base", "A", 1), catalogFragment("base", "A", 3)})
		base := View{Contract: contract, Version: "base"}
		if err := c.SaveBase(ctx, Base{View: base, Files: []File{{"base", "A"}}}, baseResult); err != nil {
			t.Fatal(err)
		}
		deltaResult := prepare([]semantic.Fragment{catalogFragment("delta", "A", 5)})
		delta := Delta{View: View{Contract: contract, Version: "delta"}, Changes: []Change{{Path: "delta", Digest: "A"}}}
		if err := c.SaveDelta(ctx, "same", ownedBy("z"), delta, deltaResult); err != nil {
			t.Fatal(err)
		}
		owners := []string{"z"}
		if i == 0 {
			if err := c.AddOwner(ctx, id, "same", "a"); err != nil {
				t.Fatal(err)
			}
			if err := c.KeepCache(ctx, id, "same", cacheAt); err != nil {
				t.Fatal(err)
			}
			owners = []string{"a", "z"}
		}
		var visible int
		if err := c.Walk(ctx, id, "same", func(semantic.Occurrence, []float32) error {
			visible++
			return nil
		}); err != nil || visible != 3 {
			t.Fatalf("family %s visible=%d err=%v", id, visible, err)
		}
		want = append(want, MaintenanceView{FamilyID: id, Version: "base", Occurrences: 2})
		meta := MaintenanceView{FamilyID: id, Name: "same", Version: "delta", Owners: owners, Occurrences: 1}
		if i == 0 {
			meta.CacheAt, meta.CacheExpired = &cacheAt, true
		}
		want = append(want, meta)
	}
	sort.Slice(want, func(i, j int) bool {
		if want[i].FamilyID != want[j].FamilyID {
			return want[i].FamilyID < want[j].FamilyID
		}
		return want[i].Name < want[j].Name
	})
	got, err := c.Maintenance(ctx, cacheAt)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("maintenance: %#v, want %#v, err=%v", got, want, err)
	}
}

// A search reads the catalog while the service saves a paid batch.
func TestSaveVectorsDuringWalk(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.db")
	writer, err := Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	contract := semantic.Contract{}
	key := semantic.Key{1}
	base := Base{View: View{Contract: contract, Version: "v", PolicyDigest: "p", ContentDigest: "d"}, Files: []File{{"a", "A"}}}
	if err := writer.SaveBase(ctx, base, semantic.Result{
		Occurrences: []semantic.Occurrence{{Path: "a", StartLine: 1, EndLine: 1, Text: "x", Key: key}},
		NewVectors:  []semantic.Vector{{Key: key, Values: []float32{1}}},
	}); err != nil {
		t.Fatal(err)
	}
	reader, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	// Without a busy timeout, probe fails as soon as the writer waits for the walk.
	probe, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	saved := make(chan error, 1)
	err = reader.Walk(ctx, contract.ID(), "", func(semantic.Occurrence, []float32) error {
		go func() {
			saved <- writer.SaveVectors(ctx, contract, []semantic.Vector{{Key: semantic.Key{2}, Values: []float32{1}}})
		}()
		for {
			select {
			case err := <-saved:
				return fmt.Errorf("save ended during walk: %w", err)
			default:
			}
			var n int
			if err := probe.QueryRowContext(ctx, `SELECT count(*) FROM families`).Scan(&n); err != nil {
				return nil
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
}
