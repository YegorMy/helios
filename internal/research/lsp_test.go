package research

import (
	"context"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/navigation"
)

func TestLSPBatchValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		query LSPQuery
		want  string
	}{
		{LSPQuery{}, "requests are required"},
		{LSPQuery{Requests: []navigation.Request{{Path: "file.txt"}}}, "unsupported file extension"},
		{LSPQuery{Requests: []navigation.Request{{Path: "a.go"}, {Path: "b.rs"}}}, "one server"},
	} {
		_, err := LSP(context.Background(), tc.query, index.Store{})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: %v", tc.query, err)
		}
	}
}
