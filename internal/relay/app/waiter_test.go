package app_test

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	relayapp "github.com/mochyai/mochy/internal/relay/app"
)

func TestByteQueueFIFOCopyAndFinish(t *testing.T) {
	t.Parallel()
	q := relayapp.NewByteQueue(16)

	if _, _, _, ok := q.Pop(); ok {
		t.Fatal("empty open queue should return ok=false")
	}

	in := []byte("hello")
	overflow, accepted := q.Push(in)
	if overflow || !accepted {
		t.Fatalf("Push(hello) = (%v, %v), want (false, true)", overflow, accepted)
	}
	in[0] = 'X' // mutate caller slice to verify copy

	overflow, accepted = q.Push(nil)
	if overflow || !accepted {
		t.Fatalf("Push(nil) = (%v, %v), want (false, true)", overflow, accepted)
	}
	overflow, accepted = q.Push([]byte(" world"))
	if overflow || !accepted {
		t.Fatalf("Push(world) = (%v, %v), want (false, true)", overflow, accepted)
	}
	q.Finish()

	if overflow, accepted := q.Push([]byte("late")); overflow || accepted {
		t.Fatalf("Push after Finish = (%v, %v), want (false, false)", overflow, accepted)
	}

	data, done, err, ok := q.Pop()
	if !ok || done || err != nil || string(data) != "hello" {
		t.Fatalf("Pop 1 = (%q, %v, %v, %v), want (hello, false, nil, true)", data, done, err, ok)
	}
	data, done, err, ok = q.Pop()
	if !ok || done || err != nil || string(data) != " world" {
		t.Fatalf("Pop 2 = (%q, %v, %v, %v), want (\" world\", false, nil, true)", data, done, err, ok)
	}
	data, done, err, ok = q.Pop()
	if !ok || !done || err != nil || data != nil {
		t.Fatalf("Pop 3 = (%q, %v, %v, %v), want (nil, true, nil, true)", data, done, err, ok)
	}
}

func TestByteQueueDrainsBeforeFailAndPreservesErrOnClose(t *testing.T) {
	t.Parallel()
	q := relayapp.NewByteQueue(64)
	q.Push([]byte("a"))
	q.Push([]byte("b"))
	boom := errors.New("stream broke")
	q.Fail(boom)
	q.Close() // must not overwrite recorded error

	for _, want := range []string{"a", "b"} {
		data, done, err, ok := q.Pop()
		if !ok || done || err != nil || string(data) != want {
			t.Fatalf("Pop = (%q, %v, %v, %v), want (%q, false, nil, true)", data, done, err, ok, want)
		}
	}
	data, done, err, ok := q.Pop()
	if !ok || !done || !errors.Is(err, boom) || data != nil {
		t.Fatalf("terminal Pop = (%q, %v, %v, %v), want (nil, true, boom, true)", data, done, err, ok)
	}
}

func TestByteQueueOverflowClosesAndWakes(t *testing.T) {
	t.Parallel()
	q := relayapp.NewByteQueue(10)
	if overflow, accepted := q.Push([]byte("123456")); overflow || !accepted {
		t.Fatalf("Push 6B = (%v, %v), want (false, true)", overflow, accepted)
	}
	<-q.Notify()

	if overflow, accepted := q.Push([]byte("78901")); !overflow || accepted {
		t.Fatalf("Push 5B over 10B cap = (%v, %v), want (true, false)", overflow, accepted)
	}
	select {
	case <-q.Notify():
	default:
		t.Fatal("expected Notify after overflow")
	}

	// Queue is now closed; even a small push is rejected without overflow.
	if overflow, accepted := q.Push([]byte("x")); overflow || accepted {
		t.Fatalf("Push after overflow = (%v, %v), want (false, false)", overflow, accepted)
	}
	// Prior chunk still drains before terminal ErrByteQueueOverflow.
	data, done, err, ok := q.Pop()
	if !ok || done || err != nil || string(data) != "123456" {
		t.Fatalf("Pop 1 = (%q, %v, %v, %v)", data, done, err, ok)
	}
	data, done, err, ok = q.Pop()
	if !ok || !done || !errors.Is(err, relayapp.ErrByteQueueOverflow) || data != nil {
		t.Fatalf("Pop 2 = (%q, %v, %v, %v), want (nil, true, ErrByteQueueOverflow, true)", data, done, err, ok)
	}
}

func TestByteQueueConcurrentProducerConsumer(t *testing.T) {
	t.Parallel()
	q := relayapp.NewByteQueue(1 << 20)
	var want bytes.Buffer
	var wg sync.WaitGroup
	wg.Go(func() {
		chunk := []byte("0123456789abcdef")
		for range 200 {
			want.Write(chunk)
			if overflow, accepted := q.Push(chunk); overflow || !accepted {
				t.Errorf("unexpected push failure: overflow=%v accepted=%v", overflow, accepted)
				return
			}
		}
		q.Finish()
	})

	var got bytes.Buffer
	for {
		data, done, err, ok := q.Pop()
		if ok {
			if done {
				if err != nil {
					t.Fatalf("unexpected err: %v", err)
				}
				break
			}
			got.Write(data)
			continue
		}
		<-q.Notify()
	}
	wg.Wait()
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Fatalf("got %d bytes, want %d bytes", got.Len(), want.Len())
	}
}
