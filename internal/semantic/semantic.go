package semantic

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

type Key [sha256.Size]byte

type Fragment struct {
	Path      string
	StartLine int
	EndLine   int
	Text      string
	Input     string
	Language  string
	Kind      string
	Scope     string
}

type Occurrence struct {
	Path      string
	StartLine int
	EndLine   int
	Text      string
	Key       Key
	Language  string
	Kind      string
	Scope     string
}

type Vector struct {
	Key    Key
	Values []float32
}

type Result struct {
	Occurrences []Occurrence
	NewVectors  []Vector
	Found       int
}

type plannedInput struct {
	key    Key
	input  string
	tokens int
}

type Plan struct {
	occurrences []Occurrence
	found       int
	tokens      int
	missing     []plannedInput
}

func (p Plan) Occurrences() []Occurrence { return append([]Occurrence(nil), p.occurrences...) }
func (p Plan) Found() int                { return p.found }
func (p Plan) Missing() int              { return len(p.missing) }
func (p Plan) EstimatedTokens() int      { return p.tokens }

func documentKey(contract, input string) Key {
	h := sha256.New()
	for _, part := range []string{contract, "document", input} {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(part)))
		h.Write(size[:])
		h.Write([]byte(part))
	}
	var key Key
	copy(key[:], h.Sum(nil))
	return key
}

func Prepare(
	ctx context.Context,
	contract string,
	fragments []Fragment,
	find func(context.Context, []Key) (map[Key]struct{}, error),
	charsPerToken int,
) (Plan, error) {
	var plan Plan
	var keys []Key
	var inputs []string
	seen := make(map[Key]struct{}, len(fragments))
	for _, fragment := range fragments {
		key := documentKey(contract, fragment.Input)
		plan.occurrences = append(plan.occurrences, Occurrence{
			Path: fragment.Path, StartLine: fragment.StartLine, EndLine: fragment.EndLine,
			Text: fragment.Text, Key: key, Language: fragment.Language, Kind: fragment.Kind, Scope: fragment.Scope,
		})
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			keys = append(keys, key)
			inputs = append(inputs, fragment.Input)
		}
	}
	if len(keys) == 0 {
		return plan, nil
	}

	found, err := find(ctx, keys)
	if err != nil {
		return Plan{}, err
	}
	for i, key := range keys {
		if _, ok := found[key]; ok {
			plan.found++
		} else {
			units := 0
			for _, r := range inputs[i] {
				units++
				if r > 0xffff {
					units++
				}
			}
			tokens := units / charsPerToken
			if units%charsPerToken != 0 {
				tokens++
			}
			plan.tokens += tokens
			plan.missing = append(plan.missing, plannedInput{key: key, input: inputs[i], tokens: tokens})
		}
	}
	return plan, nil
}

func (p Plan) Execute(
	ctx context.Context,
	limit, batchTarget int,
	embed func(context.Context, []string) ([][]float32, error),
	save func(context.Context, []Vector) error,
) (Result, error) {
	if limit > 0 && p.tokens > limit {
		return Result{}, fmt.Errorf("estimated tokens %d exceed limit %d", p.tokens, limit)
	}
	result := Result{Occurrences: p.Occurrences(), Found: p.found}
	for start := 0; start < len(p.missing); {
		end, tokens := start, 0
		for end < len(p.missing) && end-start < 1000 {
			next := p.missing[end].tokens
			if end > start && next > batchTarget-tokens {
				break
			}
			tokens += next
			end++
		}
		inputs := make([]string, end-start)
		for i := start; i < end; i++ {
			inputs[i-start] = p.missing[i].input
		}
		vectors, err := embed(ctx, inputs)
		if err != nil {
			return Result{}, err
		}
		batch := len(result.NewVectors)
		for i := start; i < end; i++ {
			result.NewVectors = append(result.NewVectors, Vector{Key: p.missing[i].key, Values: vectors[i-start]})
		}
		if save != nil {
			if err := save(ctx, result.NewVectors[batch:]); err != nil {
				return Result{}, err
			}
		}
		start = end
	}
	return result, nil
}
