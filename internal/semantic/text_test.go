package semantic

import (
	"context"
	"reflect"
	"testing"
)

func TestTextChunksPrepare(t *testing.T) {
	ctx := context.Background()
	live := map[Key][]float32{}
	var sent [][]string
	find := func(_ context.Context, keys []Key) (map[Key]struct{}, error) {
		found := make(map[Key]struct{})
		for _, key := range keys {
			if _, ok := live[key]; ok {
				found[key] = struct{}{}
			}
		}
		return found, nil
	}
	embed := func(_ context.Context, inputs []string) ([][]float32, error) {
		sent = append(sent, append([]string(nil), inputs...))
		vectors := make([][]float32, len(inputs))
		for i := range inputs {
			vectors[i] = []float32{float32(len(sent)), float32(i)}
		}
		return vectors, nil
	}
	prepare := func(name, text string) Result {
		t.Helper()
		result, err := prepareAndExecute(ctx, "contract", TextChunks(name, text, 2), find, embed)
		if err != nil {
			t.Fatal(err)
		}
		for _, vector := range result.NewVectors {
			live[vector.Key] = vector.Values
		}
		return result
	}

	first := prepare("docs/a.md", "a\r\nb\n\n\nc\n")
	want := []string{"# docs/a.md\n# Lines 1-2\n\na\r\nb", "# docs/a.md\n# Lines 5-6\n\nc\n"}
	if !reflect.DeepEqual(sent, [][]string{want}) || len(first.Occurrences) != 2 || len(first.NewVectors) != 2 {
		t.Fatalf("first result: %#v, sent: %#v", first, sent)
	}
	if first.Occurrences[0] != (Occurrence{Path: "docs/a.md", StartLine: 1, EndLine: 2, Text: "a\r\nb", Language: "markdown", Kind: "document", Key: first.NewVectors[0].Key}) ||
		first.Occurrences[1] != (Occurrence{Path: "docs/a.md", StartLine: 5, EndLine: 5, Text: "c\n", Language: "markdown", Kind: "document", Key: first.NewVectors[1].Key}) {
		t.Fatalf("first occurrences: %#v", first.Occurrences)
	}

	second := prepare("docs/a.md", "a\r\nb\n\n\nchanged\n")
	if second.Found != 1 || len(second.NewVectors) != 1 ||
		second.Occurrences[0].Key != first.Occurrences[0].Key ||
		second.Occurrences[1].Key == first.Occurrences[1].Key ||
		second.NewVectors[0].Key != second.Occurrences[1].Key ||
		second.Occurrences[1].StartLine != 5 || second.Occurrences[1].EndLine != 5 ||
		!reflect.DeepEqual(second.NewVectors[0].Values, []float32{2, 0}) ||
		!reflect.DeepEqual(sent[1], []string{"# docs/a.md\n# Lines 5-6\n\nchanged\n"}) {
		t.Fatalf("changed result: %#v, sent: %#v", second, sent)
	}

	renamed := prepare("docs/b.md", "a\r\nb\n\n\nchanged\n")
	if renamed.Found != 0 || len(renamed.NewVectors) != 2 ||
		renamed.Occurrences[0].Key == second.Occurrences[0].Key ||
		!reflect.DeepEqual(sent[2], []string{"# docs/b.md\n# Lines 1-2\n\na\r\nb", "# docs/b.md\n# Lines 5-6\n\nchanged\n"}) {
		t.Fatalf("renamed result: %#v, sent: %#v", renamed, sent)
	}
}

func TestTextChunksFormatsAndLines(t *testing.T) {
	tests := []struct {
		name, text string
		size       int
		want       []Fragment
	}{
		{"title.md", "title\n", 50, []Fragment{{Path: "title.md", StartLine: 1, EndLine: 1, Text: "title\n", Input: "# title.md\n# Lines 1-2\n\ntitle\n", Language: "markdown", Kind: "document"}}},
		{"title.md", "title\n", 1, []Fragment{{Path: "title.md", StartLine: 1, EndLine: 1, Text: "title", Input: "# title.md\n# Lines 1-1\n\ntitle", Language: "markdown", Kind: "document"}}},
		{"a.yml", "  key: value\r\n\n", 2, []Fragment{{Path: "a.yml", StartLine: 1, EndLine: 2, Text: "  key: value\r\n", Input: "# a.yml\n# Lines 1-2\n\n  key: value\r\n", Language: "yaml", Kind: "config"}}},
		{"a.yaml", "\n \t\nvalue", 2, []Fragment{{Path: "a.yaml", StartLine: 3, EndLine: 3, Text: "value", Input: "# a.yaml\n# Lines 3-3\n\nvalue", Language: "yaml", Kind: "config"}}},
		{"a.txt", "text", 2, nil},
		{"a.MD", "text", 2, nil},
		{"a.md", " \r\n\t\n", 2, nil},
		{"a.md", "", 2, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name+"/"+tt.text, func(t *testing.T) {
			if got := TextChunks(tt.name, tt.text, tt.size); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestTextChunksMetadataDoesNotChangeKey(t *testing.T) {
	fragments := TextChunks("settings.yaml", "enabled: true", 10)
	find := func(context.Context, []Key) (map[Key]struct{}, error) { return nil, nil }
	embed := func(context.Context, []string) ([][]float32, error) {
		return [][]float32{{1}}, nil
	}
	first, err := prepareAndExecute(context.Background(), "contract", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if first.Occurrences[0].Language != "yaml" || first.Occurrences[0].Kind != "config" {
		t.Fatalf("metadata: %#v", first.Occurrences[0])
	}
	fragments[0].Language, fragments[0].Kind = "other", "other"
	second, err := prepareAndExecute(context.Background(), "contract", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if second.Occurrences[0].Key != first.Occurrences[0].Key ||
		second.Occurrences[0].Language != "other" || second.Occurrences[0].Kind != "other" {
		t.Fatalf("metadata and key: %#v", second.Occurrences[0])
	}
}
