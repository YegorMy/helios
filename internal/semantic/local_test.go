package semantic

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestLocalTermsPlanAndReuse(t *testing.T) {
	profile, err := ParseProfile([]byte(`{"embedder":{"provider":"local","dimensions":64}}`))
	if err != nil {
		t.Fatal(err)
	}
	local, err := NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fragments := []Fragment{
		{Path: "a", Text: "First", Input: "Солнце светит ярко"},
		{Path: "duplicate", Text: "Repeated", Input: "Солнце светит ярко"},
		{Path: "b", Text: "Second", Input: "река течёт тихо"},
		{Path: "empty", Text: "Punctuation", Input: "... !!!"},
	}
	saved := make(map[Key][]float32)
	find := func(_ context.Context, keys []Key) (map[Key]struct{}, error) {
		found := make(map[Key]struct{})
		for _, key := range keys {
			if _, ok := saved[key]; ok {
				found[key] = struct{}{}
			}
		}
		return found, nil
	}
	var sent []string
	embed := func(ctx context.Context, inputs []string) ([][]float32, error) {
		sent = append(sent, inputs...)
		return local.Embed(ctx, inputs)
	}
	run := func() Result {
		t.Helper()
		plan, err := Prepare(ctx, profile.Contract.ID(), fragments, find, profile.Contract.CharsPerToken)
		if err != nil {
			t.Fatal(err)
		}
		result, err := plan.Execute(ctx, profile.MaxTokens, profile.BatchTokens, embed, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := run()
	if first.Found != 0 || len(first.Occurrences) != 4 || len(first.NewVectors) != 3 ||
		!reflect.DeepEqual(sent, []string{fragments[0].Input, fragments[2].Input, fragments[3].Input}) {
		t.Fatalf("first: %#v, sent: %#v", first, sent)
	}
	for i, occurrence := range first.Occurrences {
		if occurrence.Path != fragments[i].Path || occurrence.Text != fragments[i].Text {
			t.Fatalf("occurrence %d: %#v", i, occurrence)
		}
	}
	if first.Occurrences[0].Key != first.Occurrences[1].Key {
		t.Fatal("repeated input has different keys")
	}
	for i, occurrence := range []int{0, 2, 3} {
		vector := first.NewVectors[i]
		if vector.Key != first.Occurrences[occurrence].Key || len(vector.Values) != 64 {
			t.Fatalf("vector %d: %#v", i, vector)
		}
		saved[vector.Key] = vector.Values
	}
	query, err := local.Query(ctx, "СОЛНЦЕ, СВЕТИТ! ЯРКО?")
	if err != nil {
		t.Fatal(err)
	}
	dot := func(a, b []float32) float64 {
		var sum float64
		for i := range a {
			sum += float64(a[i]) * float64(b[i])
		}
		return sum
	}
	if match, other := dot(query, first.NewVectors[0].Values), dot(query, first.NewVectors[1].Values); match < 0.99999 || match <= other {
		t.Fatalf("similarities: match %f, other %f", match, other)
	}
	for _, value := range first.NewVectors[2].Values {
		if value != 0 {
			t.Fatal("punctuation vector is not zero")
		}
	}
	second := run()
	if second.Found != 3 || len(second.NewVectors) != 0 || len(sent) != 3 ||
		!reflect.DeepEqual(second.Occurrences, first.Occurrences) {
		t.Fatalf("second: %#v, sent: %#v", second, sent)
	}
}

func TestLocalTermsAlgorithm(t *testing.T) {
	local, err := NewLocalTerms(EmbedderOptions{Protocol: "local-terms-v1", Dimensions: 16})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{"HELLO hello, WORLD!", "?!", "world", "ПРИВЕТ １２3", "привет,１２3"}
	vectors, err := local.Embed(context.Background(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(vectors) != len(inputs) {
		t.Fatalf("got %d vectors", len(vectors))
	}
	for i, vector := range vectors {
		if len(vector) != 16 {
			t.Fatalf("vector %d has %d dimensions", i, len(vector))
		}
	}
	for i, value := range vectors[0] {
		var want float64
		switch i {
		case 11:
			want = 2 / math.Sqrt(5)
		case 3:
			want = 1 / math.Sqrt(5)
		}
		if math.Abs(float64(value)-want) > 1e-6 {
			t.Fatalf("component %d: %f, want %f", i, value, want)
		}
		if vectors[1][i] != 0 || (i == 3 && vectors[2][i] != 1) || (i != 3 && vectors[2][i] != 0) {
			t.Fatalf("zero or world vector at %d: %v, %v", i, vectors[1], vectors[2])
		}
	}
	if !reflect.DeepEqual(vectors[3], vectors[4]) {
		t.Fatalf("unicode case or punctuation: %v, %v", vectors[3], vectors[4])
	}
}

func TestLocalTermsMatchWords(t *testing.T) {
	local, err := NewLocalTerms(EmbedderOptions{Protocol: "local-terms-v1", Dimensions: 16})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		question   string
		occurrence Occurrence
		want       bool
	}{
		{"FIRST", Occurrence{Text: "first line"}, true},
		{"first", Occurrence{Text: "new second"}, false},
		{"first", Occurrence{Text: "firstly"}, false},
		{"ПРИВЕТ １２3", Occurrence{Text: "привет!"}, true},
		{"１２3", Occurrence{Path: "dir/１２3.go"}, true},
		{"scope", Occurrence{Scope: "Scope.Name"}, true},
		{"!!!", Occurrence{Text: "anything"}, false},
	} {
		if got := local.MatchWords(tc.question)(tc.occurrence); got != tc.want {
			t.Errorf("question %q occurrence %+v: got %v, want %v", tc.question, tc.occurrence, got, tc.want)
		}
	}
}

func TestLocalTermsRemoteProtocol(t *testing.T) {
	profile, err := ParseProfile([]byte(`{"embedder":{"provider":"voyageai","dimensions":64,"model":"m","deployment_revision":"r","endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30}}`))
	if err != nil {
		t.Fatal(err)
	}
	if local, err := NewLocalTerms(profile.Contract.Embedder); err == nil || local != nil {
		t.Fatalf("remote profile accepted: %#v, %v", local, err)
	}
}

func TestLocalTermsCancel(t *testing.T) {
	local, err := NewLocalTerms(EmbedderOptions{Protocol: "local-terms-v1", Dimensions: 16})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	vectors, err := local.Embed(ctx, []string{"", "second", "third"})
	if !errors.Is(err, context.Canceled) || vectors != nil {
		t.Fatalf("cancellation: %#v, %v", vectors, err)
	}
}
