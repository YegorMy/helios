package semantic

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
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
	embed func(context.Context, []string) ([][]float32, error),
) (Result, error) {
	var result Result
	var keys []Key
	var inputs []string
	seen := make(map[Key]struct{}, len(fragments))
	for _, fragment := range fragments {
		key := documentKey(contract, fragment.Input)
		result.Occurrences = append(result.Occurrences, Occurrence{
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
		return result, nil
	}

	found, err := find(ctx, keys)
	if err != nil {
		return Result{}, err
	}
	var missingKeys []Key
	var missingInputs []string
	for i, key := range keys {
		if _, ok := found[key]; ok {
			result.Found++
		} else {
			missingKeys = append(missingKeys, key)
			missingInputs = append(missingInputs, inputs[i])
		}
	}
	if len(missingInputs) == 0 {
		return result, nil
	}
	vectors, err := embed(ctx, missingInputs)
	if err != nil {
		return Result{}, err
	}
	for i, key := range missingKeys {
		result.NewVectors = append(result.NewVectors, Vector{Key: key, Values: vectors[i]})
	}
	return result, nil
}
