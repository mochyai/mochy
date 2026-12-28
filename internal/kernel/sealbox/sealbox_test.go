package sealbox_test

import (
	"bytes"
	"errors"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/kernel/sealbox"
)

func TestRoundTripAndAuthBinding(t *testing.T) {
	t.Parallel()
	if _, err := sealbox.New([]byte("short")); !errors.Is(err, sealbox.ErrKeySize) {
		t.Fatalf("short key err = %v, want ErrKeySize", err)
	}
	box, err := sealbox.New(bytes.Repeat([]byte{0x42}, sealbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	in := http.Header{"Authorization": {"Bearer secret-token"}, "X-Multi": {"a", "b"}}
	sealed, err := box.Seal("call-1", in)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("secret-token")) {
		t.Fatal("plaintext leaked in sealed headers")
	}
	got, err := box.Open("call-1", sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("Authorization") != "Bearer secret-token" || len(got["X-Multi"]) != 2 {
		t.Fatalf("opened headers = %v", got)
	}
	if _, err := box.Open("call-2", sealed); !errors.Is(err, sealbox.ErrOpen) {
		t.Fatalf("wrong AAD err = %v, want ErrOpen", err)
	}
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := box.Open("call-1", tampered); !errors.Is(err, sealbox.ErrOpen) {
		t.Fatalf("tampered err = %v, want ErrOpen", err)
	}
}
