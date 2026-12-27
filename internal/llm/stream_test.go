package llm

import (
	"errors"
	"io"
	"testing"
	"time"
)

func TestPipeDrainAndBareEOF(t *testing.T) {
	sr, sw := Pipe[int](3)
	if sw.Send(1, nil) || sw.Send(2, nil) {
		t.Fatal("unexpected closed on open pipe")
	}
	sw.Close()
	sw.Close() // idempotent

	var got []int
	for {
		v, err := sr.Recv()
		if err != nil {
			if err != io.EOF {
				t.Fatalf("Recv err = %v, want bare io.EOF", err)
			}
			break
		}
		got = append(got, v)
	}
	sr.Close()
	sr.Close() // idempotent

	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("drained = %v, want [1 2]", got)
	}
	// After reader closes, Send returns closed=true without panic or deadlock.
	if !sw.Send(3, nil) {
		t.Fatal("Send after Close returned closed=false")
	}
}

func TestPipeCloseUnblocksBlockedProducer(t *testing.T) {
	sr, sw := Pipe[int](0)
	entered := make(chan struct{})
	done := make(chan bool, 1)
	go func() {
		defer sw.Close()
		close(entered)
		done <- sw.Send(42, nil)
	}()

	<-entered
	timer := time.AfterFunc(10*time.Millisecond, sr.Close)
	defer timer.Stop()

	select {
	case closed := <-done:
		if !closed {
			t.Fatal("blocked Send returned closed=false after consumer Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("producer remained blocked after consumer Close")
	}
}

func TestPipePropagatesSendError(t *testing.T) {
	want := errors.New("boom")
	sr, sw := Pipe[string](2)
	sw.Send("first", nil)
	sw.Send("", want)
	sw.Close()
	defer sr.Close()

	if v, err := sr.Recv(); err != nil || v != "first" {
		t.Fatalf("first recv = %q, %v", v, err)
	}
	if _, err := sr.Recv(); !errors.Is(err, want) {
		t.Fatalf("second recv err = %v, want %v", err, want)
	}
	if _, err := sr.Recv(); err != io.EOF {
		t.Fatalf("third recv err = %v, want bare io.EOF", err)
	}
}

func TestStreamReaderFromArrayAndConvert(t *testing.T) {
	base := StreamReaderFromArray([]int{1, 2, 3})
	converted := StreamReaderWithConvert(base, func(n int) (int, error) {
		if n == 3 {
			return 0, errors.New("stop")
		}
		return n * 10, nil
	})
	defer converted.Close()

	for _, want := range []int{10, 20} {
		got, err := converted.Recv()
		if err != nil || got != want {
			t.Fatalf("Recv = %d, %v; want %d, nil", got, err, want)
		}
	}
	if _, err := converted.Recv(); err == nil || err.Error() != "stop" {
		t.Fatalf("Recv err = %v, want stop", err)
	}

	empty := StreamReaderWithConvert(StreamReaderFromArray([]int{}), func(n int) (int, error) {
		return n, nil
	})
	defer empty.Close()
	if _, err := empty.Recv(); err != io.EOF {
		t.Fatalf("empty convert Recv err = %v, want bare io.EOF", err)
	}
}

func TestStreamReaderClosePropagatesThroughConvert(t *testing.T) {
	sr, sw := Pipe[int](0)
	converted := StreamReaderWithConvert(sr, func(n int) (int, error) { return n, nil })
	entered := make(chan struct{})
	done := make(chan bool, 1)
	go func() {
		defer sw.Close()
		close(entered)
		done <- sw.Send(7, nil)
	}()

	<-entered
	timer := time.AfterFunc(10*time.Millisecond, converted.Close)
	defer timer.Stop()

	select {
	case closed := <-done:
		if !closed {
			t.Fatal("Send returned closed=false after converted.Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("producer remained blocked after converted.Close")
	}
}
