package blobtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
)

// sizes are the object sizes write cases cover: a small object and one large
// enough to take the multipart path.
var sizes = []struct {
	name string
	n    int
}{
	{"small", 1 << 10},
	{"large", LargeSize},
}

func testRoundTrip(t *testing.T, s Subject) {
	for _, n := range []int{0, 1, 1 << 10, LargeSize} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			key := fmt.Sprintf("rt/%d", n)
			b := payload(n, 1)
			info := mustPut(t, s.Store, key, b, "application/octet-stream")
			want := blob.Info{Key: key, Size: int64(n), ContentType: "application/octet-stream", SHA256: digest(b)}
			if info != want {
				t.Fatalf("Put info = %+v, want %+v", info, want)
			}
			wantContent(t, s.Store, key, b, "application/octet-stream")
		})
	}
}

func testIntegrity(t *testing.T, s Subject) {
	for _, sz := range sizes {
		b := payload(sz.n, 2)
		base := declare(b, "text/plain")
		wrongHash := base
		wrongHash.SHA256[0] ^= 1
		tooBig := base
		tooBig.Size++
		tooSmall := base
		tooSmall.Size--
		for _, tc := range []struct {
			name string
			opts blob.PutOpts
		}{
			{"sha256", wrongHash},
			{"size larger", tooBig},
			{"size smaller", tooSmall},
		} {
			t.Run(sz.name+"/"+tc.name, func(t *testing.T) {
				key := "integrity/" + sz.name + "/" + tc.name
				_, err := s.Store.Put(context.Background(), key, bytes.NewReader(b), tc.opts)
				wantErr(t, "Put with wrong "+tc.name, err, blob.ErrMismatch)
				wantAbsent(t, s.Store, key)
				mustPut(t, s.Store, key, b, "text/plain")
				wantContent(t, s.Store, key, b, "text/plain")
			})
		}
	}
}

func testNotFound(t *testing.T, s Subject) {
	ctx := context.Background()
	wantAbsent(t, s.Store, "nf/never")
	if err := s.Store.Delete(ctx, "nf/never"); err != nil {
		t.Fatalf("Delete of a missing key = %v, want nil", err)
	}
	mustPut(t, s.Store, "nf/gone", []byte("x"), "text/plain")
	if err := s.Store.Delete(ctx, "nf/gone"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	wantAbsent(t, s.Store, "nf/gone")
	if err := s.Store.Delete(ctx, "nf/gone"); err != nil {
		t.Fatalf("second Delete = %v, want nil", err)
	}
}

func testCreateOnly(t *testing.T, s Subject) {
	for _, sz := range sizes {
		t.Run(sz.name+"/same content retry", func(t *testing.T) {
			key := "co/same/" + sz.name
			first := payload(sz.n, 3)
			mustPut(t, s.Store, key, first, "text/plain")
			_, err := s.Store.Put(context.Background(), key, bytes.NewReader(first), declare(first, "text/plain"))
			if err != nil && !errors.Is(err, blob.ErrExists) {
				t.Fatalf("same-content Put = %v, want nil or ErrExists", err)
			}
			wantContent(t, s.Store, key, first, "text/plain")
		})
		t.Run(sz.name+"/same content concurrent", func(t *testing.T) {
			concurrentSamePut(t, s.Store, "co/samepar/"+sz.name, sz.n)
		})
		t.Run(sz.name+"/sequential", func(t *testing.T) {
			if !s.NotApplicable.Has(t, "CreateOnly", s.CreateOnly) {
				return
			}
			key := "co/seq/" + sz.name
			first := payload(sz.n, 3)
			mustPut(t, s.Store, key, first, "text/plain")
			second := payload(sz.n, 4)
			_, err := s.Store.Put(context.Background(), key, bytes.NewReader(second), declare(second, "image/png"))
			wantErr(t, "second Put", err, blob.ErrExists)
			wantContent(t, s.Store, key, first, "text/plain")
		})
		t.Run(sz.name+"/concurrent", func(t *testing.T) {
			if !s.NotApplicable.Has(t, "CreateOnly", s.CreateOnly) {
				return
			}
			concurrentPut(t, s.Store, "co/par/"+sz.name, sz.n)
		})
	}
}

// concurrentSamePut races writers with identical content on one key: at least
// one succeeds, every writer gets nil or ErrExists, and the key holds the body.
func concurrentSamePut(t *testing.T, st blob.Store, key string, n int) {
	const writers = 6
	body := payload(n, 7)
	opts := declare(body, "text/plain")
	errs := make([]error, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Go(func() {
			<-start
			_, errs[i] = st.Put(context.Background(), key, bytes.NewReader(body), opts)
		})
	}
	close(start)
	wg.Wait()
	succeeded := 0
	for i, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, blob.ErrExists):
			t.Fatalf("writer %d: %v, want nil or ErrExists", i, err)
		}
	}
	if succeeded == 0 {
		t.Fatal("no writer succeeded")
	}
	wantContent(t, st, key, body, "text/plain")
}

// concurrentPut races writers with distinct content on one key: exactly one
// wins, the rest get ErrExists, and the key holds the winner's bytes.
func concurrentPut(t *testing.T, st blob.Store, key string, n int) {
	const writers = 6
	bodies := make([][]byte, writers)
	errs := make([]error, writers)
	for i := range bodies {
		bodies[i] = payload(n, byte(10+i))
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Go(func() {
			<-start
			_, errs[i] = st.Put(context.Background(), key, bytes.NewReader(bodies[i]), declare(bodies[i], "text/plain"))
		})
	}
	close(start)
	wg.Wait()
	winner := -1
	for i, err := range errs {
		switch {
		case err == nil && winner < 0:
			winner = i
		case err == nil:
			t.Fatalf("writers %d and %d both succeeded", winner, i)
		case !errors.Is(err, blob.ErrExists):
			t.Fatalf("writer %d: %v, want nil or ErrExists", i, err)
		}
	}
	if winner < 0 {
		t.Fatal("no writer succeeded")
	}
	wantContent(t, st, key, bodies[winner], "text/plain")
}

func testAckLost(t *testing.T, s Subject) {
	if s.AckLost == nil {
		t.Fatal("Subject.AckLost is required")
	}
	b := payload(4<<10, 5)
	opts := declare(b, "text/plain")
	_, err := s.AckLost.Put(context.Background(), "ack/lost", bytes.NewReader(b), opts)
	if err == nil {
		t.Fatal("AckLost Put returned nil; it must report a lost acknowledgement")
	}
	for _, definite := range []error{blob.ErrExists, blob.ErrMismatch, blob.ErrInvalidKey} {
		if errors.Is(err, definite) {
			t.Fatalf("lost acknowledgement reported as definite %v", err)
		}
	}
	_, err = s.Store.Put(context.Background(), "ack/lost", bytes.NewReader(b), opts)
	if s.NotApplicable.Has(t, "CreateOnly", s.CreateOnly) {
		wantErr(t, "retried Put", err, blob.ErrExists)
	} else if err != nil && !errors.Is(err, blob.ErrExists) {
		t.Fatalf("retried Put = %v, want nil or ErrExists", err)
	}
	wantContent(t, s.Store, "ack/lost", b, "text/plain")
}

func testCapabilities(t *testing.T, s Subject) {
	first := s.Store.Capabilities()
	for range 3 {
		if got := s.Store.Capabilities(); got != first {
			t.Fatalf("Capabilities changed from %+v to %+v", first, got)
		}
	}
}
