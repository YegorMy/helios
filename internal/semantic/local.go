package semantic

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

type LocalTerms struct {
	dimensions int
}

func NewLocalTerms(options EmbedderOptions) (*LocalTerms, error) {
	if options.Protocol != "local-terms-v1" {
		return nil, fmt.Errorf("unsupported local protocol %q", options.Protocol)
	}
	if options.Dimensions <= 0 {
		return nil, fmt.Errorf("dimensions must be positive")
	}
	return &LocalTerms{dimensions: options.Dimensions}, nil
}

func (l *LocalTerms) Embed(ctx context.Context, inputs []string) ([][]float32, error) {
	vectors := make([][]float32, 0, len(inputs))
	for _, input := range inputs {
		vector, err := l.Query(ctx, input)
		if err != nil {
			return nil, err
		}
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

func (l *LocalTerms) Query(ctx context.Context, input string) ([]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	counts := make([]float64, l.dimensions)
	hash := fnv.New64a()
	walkLocalTerms(input, func(term string) bool {
		hash.Write([]byte(term))
		counts[hash.Sum64()%uint64(l.dimensions)]++
		hash.Reset()
		return true
	})
	var squared float64
	for _, count := range counts {
		squared += count * count
	}
	vector := make([]float32, l.dimensions)
	if squared != 0 {
		norm := math.Sqrt(squared)
		for i, count := range counts {
			vector[i] = float32(count / norm)
		}
	}
	return vector, nil
}

func (l *LocalTerms) MatchWords(question string) func(Occurrence) bool {
	words := make(map[string]struct{})
	walkLocalTerms(question, func(term string) bool {
		words[term] = struct{}{}
		return true
	})
	return func(occurrence Occurrence) bool {
		matched := false
		for _, input := range [...]string{occurrence.Text, occurrence.Path, occurrence.Scope} {
			walkLocalTerms(input, func(term string) bool {
				_, matched = words[term]
				return !matched
			})
			if matched {
				return true
			}
		}
		return false
	}
}

func walkLocalTerms(input string, visit func(string) bool) {
	start := -1
	for i, r := range input {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			if !visit(strings.ToLower(input[start:i])) {
				return
			}
			start = -1
		}
	}
	if start >= 0 {
		visit(strings.ToLower(input[start:]))
	}
}
