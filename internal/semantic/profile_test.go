package semantic

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func TestProfileDefaultsAndIdentity(t *testing.T) {
	parse := func(s string) Profile {
		t.Helper()
		p, err := ParseProfile([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := parse(`{"embedder":{"provider":"local","dimensions":64}}`)
	explicit := parse(`{"embedder":{"provider":"local","dimensions":64},"chars_per_token":4,"text_chunk_lines":50,"code":{"maxChunkSize":1500,"overlapLines":10,"contextMode":"full","siblingDetail":"signatures","filterImports":false},"max_tokens":500000,"batch_tokens":25000,"allow_voyage":false}`)
	if !reflect.DeepEqual(base, explicit) || base.Contract.ID() != explicit.Contract.ID() {
		t.Fatalf("defaults differ: %#v %#v", base, explicit)
	}
	nulls := parse(`{"embedder":{"provider":"local","dimensions":64},"chars_per_token":null,"text_chunk_lines":null,"code":{"maxChunkSize":null,"overlapLines":null,"contextMode":null,"siblingDetail":null,"filterImports":null},"max_tokens":null,"batch_tokens":null,"allow_voyage":null}`)
	nullCode := parse(`{"embedder":{"provider":"local","dimensions":64},"code":null}`)
	if !reflect.DeepEqual(base, nulls) || !reflect.DeepEqual(base, nullCode) {
		t.Fatalf("null defaults differ: %#v %#v", nulls, nullCode)
	}
	if base.Contract.Embedder.Protocol != "local-terms-v1" || base.Contract.CodeAlgorithm != "code-chunk-0.1.14" ||
		base.Contract.TextAlgorithm != "text-line-groups-v1" || base.Contract.TokenAlgorithm != "utf16-v1" {
		t.Fatalf("algorithm versions: %#v", base.Contract)
	}
	id := base.Contract.ID()
	if len(id) != 64 || strings.ToLower(id) != id {
		t.Fatalf("invalid ID: %q", id)
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatal(err)
	}
	limited := parse(`{"embedder":{"provider":"local","dimensions":64},"max_tokens":1,"batch_tokens":2,"allow_voyage":true,"reranker":{"provider":"voyageai","model":"rank","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30}}`)
	if limited.Contract.ID() != id || limited.MaxTokens != 1 || limited.BatchTokens != 2 || !limited.AllowVoyage || limited.Reranker == nil || limited.Reranker.CandidateLimit != 30 || base.Reranker != nil {
		t.Fatalf("operation limits: %#v", limited)
	}
	zero := parse(`{"embedder":{"provider":"local","dimensions":64},"code":{"overlapLines":0}}`)
	if zero.Contract.Code.OverlapLines != 0 || zero.Contract.ID() == id {
		t.Fatalf("zero overlap: %#v", zero)
	}
	changed := parse(`{"embedder":{"provider":"local","dimensions":65}}`)
	if changed.Contract.ID() == id {
		t.Fatal("dimensions did not change identity")
	}
	voyage := parse(`{"embedder":{"provider":"voyageai","dimensions":64,"model":"model-a","deployment_revision":"rev-1","endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"rank-a","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":1}}`)
	otherModel := parse(`{"embedder":{"provider":"voyageai","dimensions":64,"model":"model-b","deployment_revision":"rev-1","endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"rank-a","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":1}}`)
	otherRank := parse(`{"embedder":{"provider":"voyageai","dimensions":64,"model":"model-a","deployment_revision":"rev-1","endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"rank-b","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":1000},"allow_voyage":true}`)
	if voyage.Contract.Embedder.Endpoint != VoyageEmbeddingsEndpoint {
		t.Fatalf("endpoint changed: %q", voyage.Contract.Embedder.Endpoint)
	}
	if voyage.Contract.Embedder.Protocol != "voyage-embeddings-v1" || voyage.Contract.ID() == otherModel.Contract.ID() {
		t.Fatal("model did not change identity")
	}
	if voyage.AllowVoyage || !otherRank.AllowVoyage || voyage.Contract.ID() != otherRank.Contract.ID() {
		t.Fatal("reranker or consent changed identity")
	}
}

func TestProfileErrors(t *testing.T) {
	for _, input := range []string{
		`null`, `{}`, `{"embedder":null}`, `{"embedder":{"provider":"local","dimensions":0}}`,
		`{"embedder":{"provider":"local","dimensions":1,"model":null}}`,
		`{"embedder":{"provider":"local","dimensions":1,"secret":"x"}}`,
		`{"embedder":{"provider":"other","dimensions":1}}`,
		`{"embedder":{"provider":"local","dimensions":1},"allow_embedding":true}`,
		`{"embedder":{"provider":"voyageai","dimensions":1,"model":"m","deployment_revision":"r","endpoint":"https://api.voyageai.com/v1/embeddings"}}`,
		`{"embedder":{"provider":"local","dimensions":1},"reranker":{"provider":"voyageai","model":"m","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":0}}`,
		`{"embedder":{"provider":"local","dimensions":1},"reranker":{"provider":"voyageai","model":"m","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":1001}}`,
		`{"embedder":{"provider":"local","dimensions":1},"reranker":{"provider":"voyageai","model":"m","endpoint":"https://example.invalid","candidate_limit":30}}`,
		`{"embedder":{"provider":"local","dimensions":1},"reranker":{"provider":"voyageai","model":"m","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30,"secret":"x"}}`,
		`{"embedder":{"provider":"voyageai","dimensions":1,"model":"m","deployment_revision":"r","endpoint":"http://example.invalid/embed"}}`,
		`{"embedder":{"provider":"voyageai","dimensions":1,"model":"m","deployment_revision":"r","endpoint":"https://example.invalid/embed#fragment"}}`,
		`{"embedder":{"provider":"voyageai","dimensions":1,"model":"","deployment_revision":"r","endpoint":"https://example.invalid/embed"}}`,
		`{"embedder":{"provider":"local","dimensions":1},"code":{"overlapLines":-1}}`,
		`{"embedder":{"provider":"local","dimensions":1},"code":{"contextMode":"bad"}}`,
		`{"embedder":{"provider":"local","dimensions":1},"code":{"siblingDetail":"bad"}}`,
		`{"embedder":{"provider":"local","dimensions":1},"chars_per_token":0}`,
		`{"embedder":{"provider":"local","dimensions":1},"batch_tokens":1.5}`,
		`{"embedder":{"provider":"local","dimensions":1},"unknown":true}`,
	} {
		if _, err := ParseProfile([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}
