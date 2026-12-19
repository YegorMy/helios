package semantic

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"unicode"
	"unicode/utf8"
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return vectors, nil
}

func (l *LocalTerms) Query(ctx context.Context, input string) ([]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	counts := make([]float64, l.dimensions)
	hash := fnv.New64a()
	var encoded [utf8.UTFMax]byte
	inTerm := false
	finish := func() {
		if inTerm {
			counts[hash.Sum64()%uint64(l.dimensions)]++
			hash.Reset()
			inTerm = false
		}
	}
	for offset, r := range input {
		if offset%4096 < utf8.UTFMax {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n := utf8.EncodeRune(encoded[:], unicode.ToLower(r))
			hash.Write(encoded[:n])
			inTerm = true
		} else {
			finish()
		}
	}
	finish()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
