package semantic

import "math"

type Match struct {
	Occurrence Occurrence
	Score      float64
}

func Nearest(query []float32, limit int, walk func(func(Occurrence, []float32) error) error) ([]Match, error) {
	var querySquared float64
	for _, value := range query {
		querySquared += float64(value) * float64(value)
	}
	var matches []Match
	err := walk(func(occurrence Occurrence, vector []float32) error {
		var dot, squared float64
		for i, value := range vector {
			v := float64(value)
			dot += float64(query[i]) * v
			squared += v * v
		}
		if querySquared == 0 || squared == 0 || dot <= 0 {
			return nil
		}
		score := dot / (math.Sqrt(querySquared) * math.Sqrt(squared))
		position := 0
		for position < len(matches) && matches[position].Score >= score {
			position++
		}
		if position >= limit {
			return nil
		}
		if len(matches) < limit {
			matches = append(matches, Match{})
		}
		copy(matches[position+1:], matches[position:len(matches)-1])
		matches[position] = Match{Occurrence: occurrence, Score: score}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
}
