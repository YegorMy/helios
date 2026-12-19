package catalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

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
	result, err := plan.Execute(ctx, 100, 100, embed)
	if err != nil {
		t.Fatal(err)
	}
	base := Base{
		Contract: contract, Version: "version", PolicyDigest: "policy", ContentDigest: "content",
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
	got, err := c.Base(ctx, contract)
	if err != nil {
		t.Fatal(err)
	}
	base.FamilyID = contract.ID()
	if !reflect.DeepEqual(got, base) {
		t.Fatalf("base: %#v, want %#v", got, base)
	}
	other := contract
	other.Embedder.Dimensions++
	if _, err := c.Base(ctx, other); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("other contract: %v", err)
	}
	var occurrences []semantic.Occurrence
	var vectors [][]float32
	if err := c.Walk(ctx, got.FamilyID, func(o semantic.Occurrence, v []float32) error {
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
	repeated, err := plan.Execute(ctx, 100, 100, embed)
	if err != nil || calls != 1 || len(repeated.NewVectors) != 0 {
		t.Fatalf("repeat execute: calls=%d result=%#v err=%v", calls, repeated, err)
	}
}
