package netdeadline_test

import (
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel/netdeadline"
)

type fakeConn struct {
	readDeadline  time.Time
	writeDeadline time.Time
	ctrlType      int
	ctrlData      []byte
	ctrlDeadline  time.Time
	err           error
}

func (f *fakeConn) SetReadDeadline(t time.Time) error {
	f.readDeadline = t
	return f.err
}

func (f *fakeConn) SetWriteDeadline(t time.Time) error {
	f.writeDeadline = t
	return f.err
}

func (f *fakeConn) WriteControl(messageType int, data []byte, deadline time.Time) error {
	f.ctrlType = messageType
	f.ctrlData = append([]byte(nil), data...)
	f.ctrlDeadline = deadline
	return f.err
}

func TestSetReadAndWriteTimeout(t *testing.T) {
	t.Parallel()
	c := &fakeConn{}
	before := time.Now()
	if err := netdeadline.SetReadTimeout(c, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	after := time.Now()
	if c.readDeadline.Before(before.Add(5*time.Second)) || c.readDeadline.After(after.Add(5*time.Second)) {
		t.Fatalf("read deadline %v outside [%v, %v]", c.readDeadline, before.Add(5*time.Second), after.Add(5*time.Second))
	}

	before = time.Now()
	if err := netdeadline.SetWriteTimeout(c, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	after = time.Now()
	if c.writeDeadline.Before(before.Add(2*time.Second)) || c.writeDeadline.After(after.Add(2*time.Second)) {
		t.Fatalf("write deadline %v outside [%v, %v]", c.writeDeadline, before.Add(2*time.Second), after.Add(2*time.Second))
	}

	// Non-positive duration sets an immediate cutoff (never in the future).
	before = time.Now()
	if err := netdeadline.SetWriteTimeout(c, 0); err != nil {
		t.Fatal(err)
	}
	after = time.Now()
	if c.writeDeadline.Before(before) || c.writeDeadline.After(after) {
		t.Fatalf("zero write deadline %v outside [%v, %v]", c.writeDeadline, before, after)
	}
	if err := netdeadline.SetReadTimeout(c, -time.Second); err != nil {
		t.Fatal(err)
	}
	if c.readDeadline.Before(before) {
		t.Fatalf("negative read deadline %v before %v", c.readDeadline, before)
	}
}

func TestWriteControlTimeoutAndErrorPropagation(t *testing.T) {
	t.Parallel()
	c := &fakeConn{}
	before := time.Now()
	if err := netdeadline.WriteControlTimeout(c, 9, []byte("ping"), 3*time.Second); err != nil {
		t.Fatal(err)
	}
	after := time.Now()
	if c.ctrlType != 9 || string(c.ctrlData) != "ping" {
		t.Fatalf("control frame = (%d, %q), want (9, ping)", c.ctrlType, c.ctrlData)
	}
	if c.ctrlDeadline.Before(before.Add(3*time.Second)) || c.ctrlDeadline.After(after.Add(3*time.Second)) {
		t.Fatalf("control deadline %v outside [%v, %v]", c.ctrlDeadline, before.Add(3*time.Second), after.Add(3*time.Second))
	}

	wantErr := errors.New("boom")
	c.err = wantErr
	if err := netdeadline.SetReadTimeout(c, time.Second); !errors.Is(err, wantErr) {
		t.Fatalf("SetReadTimeout err = %v, want %v", err, wantErr)
	}
	if err := netdeadline.SetWriteTimeout(c, time.Second); !errors.Is(err, wantErr) {
		t.Fatalf("SetWriteTimeout err = %v, want %v", err, wantErr)
	}
	if err := netdeadline.WriteControlTimeout(c, 8, nil, time.Second); !errors.Is(err, wantErr) {
		t.Fatalf("WriteControlTimeout err = %v, want %v", err, wantErr)
	}
}
