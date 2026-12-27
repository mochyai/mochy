package sealbox_test

import (
	"bytes"
	"errors"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/clientexec/data/sealbox"
	"github.com/mochyai/mochy/internal/clientexec/domain"
)

func TestSealOpenRoundTripAndAADBinding(t *testing.T) {
	t.Parallel()
	if _, err := sealbox.New([]byte("short")); !errors.Is(err, sealbox.ErrKeySize) {
		t.Fatalf("short key err = %v, want ErrKeySize", err)
	}
	key := bytes.Repeat([]byte{0x42}, sealbox.KeySize)
	box, err := sealbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{"Authorization": {"Bearer sk-secret"}, "X-Custom": {"a", "b"}}
	callID := domain.CallID("11111111-2222-4333-8444-555555555555")
	sealed, err := box.Seal(callID, hdr)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("sk-secret")) {
		t.Fatal("plaintext secret leaked in sealed headers")
	}
	got, err := box.Open(callID, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("Authorization") != "Bearer sk-secret" || len(got.Values("X-Custom")) != 2 {
		t.Fatalf("opened headers = %v", got)
	}
	if _, err := box.Open("other-call-id", sealed); !errors.Is(err, sealbox.ErrOpen) {
		t.Fatalf("wrong AAD err = %v, want ErrOpen", err)
	}
}
