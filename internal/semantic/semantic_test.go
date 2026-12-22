package semantic

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPlanInputLimit(t *testing.T) {
	var fragments []Fragment
	for i := 0; i < 1001; i++ {
		fragments = append(fragments, Fragment{Input: fmt.Sprint(i)})
	}
	ctx := context.Background()
	plan, err := Prepare(ctx, "contract", fragments, func(context.Context, []Key) (map[Key]struct{}, error) {
		return nil, nil
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int
	result, err := plan.Execute(ctx, 10000, 10000, func(_ context.Context, inputs []string) ([][]float32, error) {
		sizes = append(sizes, len(inputs))
		vectors := make([][]float32, len(inputs))
		for i := range inputs {
			vectors[i] = []float32{1}
		}
		return vectors, nil
	}, nil)
	if err != nil || !reflect.DeepEqual(sizes, []int{1000, 1}) || len(result.NewVectors) != 1001 {
		t.Fatalf("sizes=%v vectors=%d err=%v", sizes, len(result.NewVectors), err)
	}
}

func prepareAndExecute(
	ctx context.Context,
	contract string,
	fragments []Fragment,
	find func(context.Context, []Key) (map[Key]struct{}, error),
	embed func(context.Context, []string) ([][]float32, error),
) (Result, error) {
	plan, err := Prepare(ctx, contract, fragments, find, 4)
	if err != nil {
		return Result{}, err
	}
	return plan.Execute(ctx, int(^uint(0)>>1), int(^uint(0)>>1), embed, nil)
}

func TestPrepareReuse(t *testing.T) {
	ctx := context.WithValue(context.Background(), contextKey{}, "project")
	live := make(map[Key][]float32)
	var lookups [][]Key
	var sent [][]string
	find := func(got context.Context, keys []Key) (map[Key]struct{}, error) {
		if got != ctx {
			t.Fatal("find received another context")
		}
		lookups = append(lookups, append([]Key(nil), keys...))
		found := make(map[Key]struct{})
		for _, key := range keys {
			if _, ok := live[key]; ok {
				found[key] = struct{}{}
			}
		}
		return found, nil
	}
	embed := func(got context.Context, inputs []string) ([][]float32, error) {
		if got != ctx {
			t.Fatal("embed received another context")
		}
		sent = append(sent, append([]string(nil), inputs...))
		vectors := make([][]float32, len(inputs))
		for i := range inputs {
			vectors[i] = []float32{float32(len(sent)), float32(i)}
		}
		return vectors, nil
	}
	store := func(result Result) {
		for _, vector := range result.NewVectors {
			if _, ok := live[vector.Key]; ok {
				t.Fatal("vector written twice")
			}
			live[vector.Key] = vector.Values
		}
	}

	fragments := []Fragment{
		{Path: "a.md", StartLine: 1, EndLine: 2, Text: "body", Input: "context\nbody"},
		{Path: "b.md", StartLine: 4, EndLine: 5, Text: "body", Input: "context\nbody"},
		{Path: "c.md", StartLine: 7, EndLine: 7, Text: "other", Input: "other"},
	}
	first, err := prepareAndExecute(ctx, "contract-1", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, [][]string{{"context\nbody", "other"}}) {
		t.Fatalf("sent: %#v", sent)
	}
	if len(lookups) != 1 || len(lookups[0]) != 2 ||
		lookups[0][0] != first.Occurrences[0].Key || lookups[0][1] != first.Occurrences[2].Key {
		t.Fatalf("lookups: %#v", lookups)
	}
	if len(first.Occurrences) != 3 || len(first.NewVectors) != 2 || first.Found != 0 ||
		first.Occurrences[0].Key != first.Occurrences[1].Key ||
		first.NewVectors[0].Key != first.Occurrences[0].Key ||
		first.NewVectors[1].Key != first.Occurrences[2].Key ||
		!reflect.DeepEqual(first.NewVectors[0].Values, []float32{1, 0}) ||
		!reflect.DeepEqual(first.NewVectors[1].Values, []float32{1, 1}) {
		t.Fatalf("first result: %#v", first)
	}
	store(first)

	fragments[0].StartLine, fragments[0].EndLine = 20, 21
	fragments[1].Path, fragments[1].StartLine, fragments[1].EndLine = "new.md", 30, 31
	second, err := prepareAndExecute(ctx, "contract-1", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || len(second.NewVectors) != 0 || second.Found != 2 ||
		second.Occurrences[0] != (Occurrence{Path: "a.md", StartLine: 20, EndLine: 21, Text: "body", Key: first.Occurrences[0].Key}) ||
		second.Occurrences[1] != (Occurrence{Path: "new.md", StartLine: 30, EndLine: 31, Text: "body", Key: first.Occurrences[1].Key}) {
		t.Fatalf("reused result: %#v; sent: %#v", second, sent)
	}

	fragments[0].Input = "changed context\nbody"
	third, err := prepareAndExecute(ctx, "contract-1", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent[1], []string{"changed context\nbody"}) ||
		len(third.NewVectors) != 1 || third.Found != 2 ||
		third.Occurrences[0].Key == first.Occurrences[0].Key ||
		third.NewVectors[0].Key != third.Occurrences[0].Key ||
		third.Occurrences[1].Key != first.Occurrences[1].Key {
		t.Fatalf("changed context result: %#v; sent: %#v", third, sent)
	}
	store(third)

	fourth, err := prepareAndExecute(ctx, "contract-2", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent[2], []string{"changed context\nbody", "context\nbody", "other"}) ||
		len(fourth.NewVectors) != 3 || fourth.Found != 0 ||
		fourth.Occurrences[0].Key == third.Occurrences[0].Key ||
		fourth.Occurrences[1].Key == third.Occurrences[1].Key {
		t.Fatalf("changed contract result: %#v; sent: %#v", fourth, sent)
	}
}

type contextKey struct{}

func TestPrepareErrorsAndEmpty(t *testing.T) {
	errFind := errors.New("find")
	errEmbed := errors.New("embed")
	fragment := []Fragment{{Input: "input"}}
	findError := func(context.Context, []Key) (map[Key]struct{}, error) {
		return nil, errFind
	}
	findNone := func(context.Context, []Key) (map[Key]struct{}, error) {
		return nil, nil
	}
	embedError := func(context.Context, []string) ([][]float32, error) {
		return nil, errEmbed
	}
	neverEmbed := func(context.Context, []string) ([][]float32, error) {
		t.Fatal("unexpected embed")
		return nil, nil
	}
	if _, err := prepareAndExecute(context.Background(), "", fragment, findError, neverEmbed); !errors.Is(err, errFind) {
		t.Fatalf("find error: %v", err)
	}
	if _, err := prepareAndExecute(context.Background(), "", fragment, findNone, embedError); !errors.Is(err, errEmbed) {
		t.Fatalf("embed error: %v", err)
	}
	result, err := prepareAndExecute(context.Background(), "", nil, findError, neverEmbed)
	if err != nil || len(result.Occurrences) != 0 || len(result.NewVectors) != 0 || result.Found != 0 {
		t.Fatalf("empty result: %#v, %v", result, err)
	}
}

func TestPlanEstimateLimitAndBatches(t *testing.T) {
	ctx := context.WithValue(context.Background(), contextKey{}, "plan")
	fragments := []Fragment{
		{Path: "known", Text: "known body", Input: "known input"},
		{Path: "first", Text: "body one", Input: "abc😀"},
		{Path: "duplicate", Text: "body two", Input: "abc😀"},
		{Path: "second", Text: "another body", Input: "я"},
		{Path: "third", Text: "last body", Input: "z"},
	}
	lookups := 0
	find := func(got context.Context, keys []Key) (map[Key]struct{}, error) {
		if got != ctx || len(keys) != 4 {
			t.Fatalf("lookup context or keys: %v, %#v", got, keys)
		}
		lookups++
		return map[Key]struct{}{keys[0]: {}}, nil
	}
	plan, err := Prepare(ctx, "contract", fragments, find, 4)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Found() != 1 || plan.Missing() != 3 || plan.EstimatedTokens() != 4 {
		t.Fatalf("plan: found %d, missing %d, tokens %d", plan.Found(), plan.Missing(), plan.EstimatedTokens())
	}
	occurrences := plan.Occurrences()
	if len(occurrences) != 5 || occurrences[1].Key != occurrences[2].Key ||
		occurrences[1].Text != "body one" || occurrences[2].Path != "duplicate" {
		t.Fatalf("occurrences: %#v", occurrences)
	}
	fragments[1].Input = "changed after planning"
	var sent [][]string
	embed := func(got context.Context, inputs []string) ([][]float32, error) {
		if got != ctx {
			t.Fatal("embed received another context")
		}
		sent = append(sent, append([]string(nil), inputs...))
		vectors := make([][]float32, len(inputs))
		for i := range inputs {
			vectors[i] = []float32{float32(len(sent)), float32(i)}
		}
		return vectors, nil
	}
	_, err = plan.Execute(ctx, 3, 2, embed, nil)
	if err == nil || !strings.Contains(err.Error(), "4") || !strings.Contains(err.Error(), "3") ||
		strings.Contains(err.Error(), "abc") || len(sent) != 0 {
		t.Fatalf("limit error: %v, sent: %#v", err, sent)
	}
	result, err := plan.Execute(ctx, 4, 2, embed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if lookups != 1 || !reflect.DeepEqual(sent, [][]string{{"abc😀"}, {"я", "z"}}) ||
		!reflect.DeepEqual(result.Occurrences, occurrences) || result.Found != 1 {
		t.Fatalf("result: %#v, lookups: %d, sent: %#v", result, lookups, sent)
	}
	wantVectors := []Vector{
		{Key: occurrences[1].Key, Values: []float32{1, 0}},
		{Key: occurrences[3].Key, Values: []float32{2, 0}},
		{Key: occurrences[4].Key, Values: []float32{2, 1}},
	}
	if !reflect.DeepEqual(result.NewVectors, wantVectors) {
		t.Fatalf("vectors: %#v, want: %#v", result.NewVectors, wantVectors)
	}
}

func TestPlanOversizedInputAndEmbedError(t *testing.T) {
	ctx := context.Background()
	fragments := []Fragment{{Input: "123456789"}, {Input: "x"}, {Input: "y"}, {Input: "z"}}
	plan, err := Prepare(ctx, "contract", fragments, func(context.Context, []Key) (map[Key]struct{}, error) {
		return nil, nil
	}, 4)
	if err != nil || plan.EstimatedTokens() != 6 {
		t.Fatalf("plan: %#v, %v", plan, err)
	}
	errEmbed := errors.New("batch failed")
	var sent [][]string
	_, err = plan.Execute(ctx, 6, 2, func(_ context.Context, inputs []string) ([][]float32, error) {
		sent = append(sent, append([]string(nil), inputs...))
		if len(sent) == 2 {
			return nil, errEmbed
		}
		return [][]float32{{1}}, nil
	}, nil)
	if !errors.Is(err, errEmbed) || !reflect.DeepEqual(sent, [][]string{{"123456789"}, {"x", "y"}}) {
		t.Fatalf("error: %v, sent: %#v", err, sent)
	}
}

func TestDocumentKeyExactInputs(t *testing.T) {
	keys := []Key{
		documentKey("ab", "c"),
		documentKey("a", "bc"),
		documentKey("ab", "c\n"),
		documentKey("ab", "c\r\n"),
	}
	for i, key := range keys {
		for j := 0; j < i; j++ {
			if key == keys[j] {
				t.Fatalf("keys %d and %d match", i, j)
			}
		}
	}
}
