package semantic

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCodeChunksIntegration(t *testing.T) {
	module := os.Getenv("HELIOS_TEST_CODE_CHUNK")
	if module == "" {
		t.Skip("HELIOS_TEST_CODE_CHUNK is not set")
	}
	ctx := context.Background()
	options := CodeChunkOptions{MaxChunkSize: 55, OverlapLines: 0, ContextMode: "full", SiblingDetail: "signatures"}
	c, err := StartCodeChunks(ctx, module, options)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	js := "function first() { return 1; }\n\nfunction second() { return 2; }\n\nfunction third() { return 3; }\n"
	goSource := "package sample\n\nfunc Hello() string {\n\treturn \"hello\"\n}\n"
	first, err := c.Chunk("src/box.js", js)
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.Chunk("pkg/hello.go", goSource)
	if err != nil {
		t.Fatal(err)
	}
	want := []Fragment{
		{
			Path: "src/box.js", StartLine: 1, EndLine: 3,
			Text:     "function first() { return 1; }\n\nfunction second() { return 2; }",
			Input:    "# src/box.js\n# Scope: first\n# Defines: function first(), function second()\n# Before: third\n\nfunction first() { return 1; }\n\nfunction second() { return 2; }",
			Language: "javascript", Kind: "function", Scope: "first",
		},
		{
			Path: "src/box.js", StartLine: 5, EndLine: 5,
			Text:     "function third() { return 3; }",
			Input:    "# src/box.js\n# Scope: third\n# Defines: function third()\n# After: second, first\n\nfunction third() { return 3; }",
			Language: "javascript", Kind: "function", Scope: "third",
		},
		{
			Path: "pkg/hello.go", StartLine: 1, EndLine: 5,
			Text:     "package sample\n\nfunc Hello() string {\n\treturn \"hello\"\n}",
			Input:    "# pkg/hello.go\n# Defines: func Hello() string\n# Uses: <anonymous>\n\npackage sample\n\nfunc Hello() string {\n\treturn \"hello\"\n}",
			Language: "go", Kind: "import",
		},
	}
	fragments := append(first, second...)
	if !reflect.DeepEqual(fragments, want) {
		t.Fatalf("fragments: %#v", fragments)
	}
	live := map[Key]struct{}{}
	var sent []string
	find := func(_ context.Context, keys []Key) (map[Key]struct{}, error) {
		found := map[Key]struct{}{}
		for _, key := range keys {
			if _, ok := live[key]; ok {
				found[key] = struct{}{}
			}
		}
		return found, nil
	}
	embed := func(_ context.Context, inputs []string) ([][]float32, error) {
		sent = append(sent, inputs...)
		vectors := make([][]float32, len(inputs))
		for i := range vectors {
			vectors[i] = []float32{float32(i)}
		}
		return vectors, nil
	}
	result, err := prepareAndExecute(ctx, "contract", fragments, find, embed)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, []string{want[0].Input, want[1].Input, want[2].Input}) ||
		len(result.Occurrences) != 3 || len(result.NewVectors) != 3 {
		t.Fatalf("prepare: %#v, sent: %#v", result, sent)
	}
	for i, occurrence := range result.Occurrences {
		if occurrence != (Occurrence{
			Path: want[i].Path, StartLine: want[i].StartLine, EndLine: want[i].EndLine,
			Text: want[i].Text, Language: want[i].Language, Kind: want[i].Kind,
			Scope: want[i].Scope, Key: result.NewVectors[i].Key,
		}) {
			t.Fatalf("occurrence %d: %#v", i, occurrence)
		}
		live[result.NewVectors[i].Key] = struct{}{}
	}
	repeatedFirst, err := c.Chunk("src/box.js", js)
	if err != nil {
		t.Fatal(err)
	}
	repeatedSecond, err := c.Chunk("pkg/hello.go", goSource)
	if err != nil {
		t.Fatal(err)
	}
	reused, err := prepareAndExecute(ctx, "contract", append(repeatedFirst, repeatedSecond...), find, embed)
	if err != nil || reused.Found != 3 || len(reused.NewVectors) != 0 ||
		!reflect.DeepEqual(reused.Occurrences, result.Occurrences) || len(sent) != 3 {
		t.Fatalf("reuse: %#v, %v, sent: %#v", reused, err, sent)
	}
	unknown, err := c.Chunk("file.txt", "nothing")
	if err != nil || len(unknown) != 0 {
		t.Fatalf("unsupported: %#v, %v", unknown, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	options.ContextMode = "none"
	c, err = StartCodeChunks(ctx, module, options)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	plain, err := c.Chunk("src/box.js", js)
	if err != nil || len(plain) != 2 || plain[0].Language != "js" || plain[0].Input != plain[0].Text {
		t.Fatalf("no context: %#v, %v", plain, err)
	}
}

func TestCodeChunksErrors(t *testing.T) {
	t.Setenv("NODE_OPTIONS", "--not-a-node-option")
	t.Setenv("HELIOS_TEST_PRIVATE_SETTING", "must not be inherited")
	dir := t.TempDir()
	module := filepath.Join(dir, "test.mjs")
	script := `import { createInterface } from 'node:readline'
for await (const line of createInterface({input: process.stdin})) {
  const request = JSON.parse(line)
  if (request.path === 'fail.js') {
    process.stdout.write(JSON.stringify({error: 'chunk failed'}) + '\n')
  } else {
    process.stdout.write(JSON.stringify({fragments: [{path: request.path, input: JSON.stringify(request.options), kind: process.env.HELIOS_TEST_PRIVATE_SETTING || ''}]}) + '\n')
  }
}
`
	if err := os.WriteFile(module, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	options := CodeChunkOptions{MaxChunkSize: 50, OverlapLines: 0, ContextMode: "none", SiblingDetail: "none", FilterImports: true}
	c, err := StartCodeChunks(context.Background(), module, options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Chunk("fail.js", ""); err == nil || !strings.Contains(err.Error(), "chunk failed") {
		t.Fatalf("chunk error: %v", err)
	}
	got, err := c.Chunk("ok.js", "")
	if err != nil || len(got) != 1 || got[0].Kind != "" || got[0].Input != `{"maxChunkSize":50,"overlapLines":0,"contextMode":"none","siblingDetail":"none","filterImports":true}` {
		t.Fatalf("options: %#v, %v", got, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Chunk("ok.js", ""); err == nil {
		t.Fatal("closed chunker accepted request")
	}
}

func TestCodeChunksExitAndCancel(t *testing.T) {
	dir := t.TempDir()
	module := filepath.Join(dir, "exit.mjs")
	if err := os.WriteFile(module, []byte(`console.error('failure reason'); process.exit(1)`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := StartCodeChunks(context.Background(), module, CodeChunkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Chunk("a.js", "x"); err == nil || !strings.Contains(err.Error(), "failure reason") {
		t.Fatalf("exit error: %v", err)
	}
	if err := os.WriteFile(module, []byte(`process.stdin.resume(); setInterval(() => {}, 1000)`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	c, err = StartCodeChunks(ctx, module, CodeChunkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Chunk("a.js", "x"); err != context.DeadlineExceeded {
		t.Fatalf("cancellation: %v", err)
	}
}
