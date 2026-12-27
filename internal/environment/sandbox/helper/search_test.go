package helper

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

func TestSearchRetriesAfterTransportErrorAndCachesOnlyMissingBinary(t *testing.T) {
	var cache SearchCache
	attempts := 0
	transport := errors.New("disconnected")
	run := func() ([]byte, []byte, int, bool, error) {
		attempts++
		if attempts == 1 {
			return nil, nil, 0, false, transport
		}
		return nil, nil, 127, false, nil
	}
	fallbacks := 0
	fallback := func() (execenv.GrepResult, error) { fallbacks++; return execenv.GrepResult{}, nil }
	if _, err := cache.Search(run, fallback); !errors.Is(err, transport) {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := cache.Search(run, fallback); err != nil {
			t.Fatal(err)
		}
	}
	if attempts != 2 || fallbacks != 2 {
		t.Fatalf("attempts=%d fallbacks=%d", attempts, fallbacks)
	}
}
