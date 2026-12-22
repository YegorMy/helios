package semantic

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
)

const (
	keyService = "helios"
	keyName    = "voyageai"
)

// StoreVoyageKey replaces the key in the system keyring. Errors never contain it.
func StoreVoyageKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("Voyage key is empty")
	}
	if err := keyring.Set(keyService, keyName, key); err != nil {
		return fmt.Errorf("store Voyage key in the system keyring: %w", err)
	}
	return nil
}

func voyageKey() (string, error) {
	if key := os.Getenv("VOYAGEAI_API_KEY"); key != "" {
		return key, nil
	}
	key, err := keyring.Get(keyService, keyName)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", fmt.Errorf("Voyage requires a key: set VOYAGEAI_API_KEY or store it with `helios key`")
	}
	if err != nil {
		return "", fmt.Errorf("read Voyage key from the system keyring: %w", err)
	}
	return key, nil
}
