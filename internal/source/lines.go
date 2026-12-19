package source

type LineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type ShownLines map[string][]LineRange

func (shown ShownLines) Intersects(path string, lines LineRange) bool {
	for _, interval := range shown[path] {
		if interval.Start <= lines.End && lines.Start <= interval.End {
			return true
		}
	}
	return false
}
