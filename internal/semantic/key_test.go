package semantic

import (
	"errors"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestVoyageKey(t *testing.T) {
	keyring.MockInit()
	t.Setenv("VOYAGEAI_API_KEY", "")
	if _, err := voyageKey(); err == nil || !strings.Contains(err.Error(), "VOYAGEAI_API_KEY") || !strings.Contains(err.Error(), "helios key") {
		t.Fatalf("no key: %v", err)
	}
	if err := StoreVoyageKey(" \n"); err == nil {
		t.Fatal("accepted an empty key")
	}
	for _, key := range []string{"first", "second"} {
		if err := StoreVoyageKey("  " + key + "\n"); err != nil {
			t.Fatal(err)
		}
		if got, err := voyageKey(); err != nil || got != key {
			t.Fatalf("stored %q: %q %v", key, got, err)
		}
	}
	t.Setenv("VOYAGEAI_API_KEY", "from-env")
	if got, err := voyageKey(); err != nil || got != "from-env" {
		t.Fatalf("environment: %q %v", got, err)
	}
	t.Setenv("VOYAGEAI_API_KEY", "")
	failure := errors.New("keyring locked")
	keyring.MockInitWithError(failure)
	t.Cleanup(keyring.MockInit)
	if _, err := voyageKey(); !errors.Is(err, failure) {
		t.Fatalf("keyring failure: %v", err)
	}
}
