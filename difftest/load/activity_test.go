package load

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadSSE(t *testing.T) {
	body := "id: 1\ndata: {\"a\":1}\n\n: comment\n\ndata: line one\ndata: line two\n\nevent: x\ndata:tail"
	var got []string
	if err := readSSE(strings.NewReader(body), func(d []byte) bool { got = append(got, string(d)); return true }); err != nil {
		t.Fatal(err)
	}
	want := []string{`{"a":1}`, "line one\nline two", "tail"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("events %q, want %q", got, want)
	}
	n := 0
	_ = readSSE(strings.NewReader(body), func([]byte) bool { n++; return false })
	if n != 1 {
		t.Fatalf("read %d events after stop, want 1", n)
	}
}

func frame(session string, running bool, preview string) []byte {
	r := "false"
	if running {
		r = "true"
	}
	return []byte(`{"trees":{"t1":{"version":1,"branches":[{"branch_id":"` + session + `","running":` + r +
		`,"last_message":"` + preview + `"}]}}}`)
}

func newActivity() *activity {
	return &activity{branches: map[string]branch{}, changed: make(chan struct{})}
}

func TestActivitySettled(t *testing.T) {
	t0 := time.Unix(1000, 0)
	tests := []struct {
		name   string
		frames [][]byte
		token  string
		ok     bool
		at     time.Time
	}{
		{"settled with token", [][]byte{frame("s", true, "old"), frame("s", false, "answer tok-1")}, "tok-1", true, t0.Add(time.Second)},
		{"still running", [][]byte{frame("s", true, "answer tok-1")}, "tok-1", false, time.Time{}},
		{"stale preview", [][]byte{frame("s", false, "answer tok-0")}, "tok-1", false, time.Time{}},
		{"other session", [][]byte{frame("other", false, "answer tok-1")}, "tok-1", false, time.Time{}},
		// A repeat of an unchanged branch keeps the time it first showed.
		{"repeat keeps time", [][]byte{frame("s", false, "answer tok-1"), frame("s", false, "answer tok-1")}, "tok-1", true, t0},
		{"bad frame ignored", [][]byte{[]byte("not json"), frame("s", false, "tok-1")}, "tok-1", true, t0.Add(time.Second)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newActivity()
			for i, f := range tt.frames {
				a.apply(f, t0.Add(time.Duration(i)*time.Second))
			}
			at, ok := a.settled("s", tt.token, 10*time.Millisecond)
			if ok != tt.ok || !at.Equal(tt.at) {
				t.Fatalf("settled = %v %v, want %v %v", at, ok, tt.ok, tt.at)
			}
		})
	}
}

func TestActivitySettledWakesOnFrame(t *testing.T) {
	a := newActivity()
	go func() {
		time.Sleep(20 * time.Millisecond)
		a.apply(frame("s", false, "answer tok-9"), time.Now())
	}()
	if _, ok := a.settled("s", "tok-9", 5*time.Second); !ok {
		t.Fatal("a frame arriving during the wait did not settle it")
	}
	if frames, _ := a.counts(); frames != 1 {
		t.Fatalf("frames %d, want 1", frames)
	}
}

// TestActivityReconnects: a stream the server ends is opened again, and the
// new stream's snapshot settles a turn the first stream never showed.
func TestActivityReconnects(t *testing.T) {
	var opens atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if opens.Add(1) == 1 {
			fmt.Fprintf(w, "data: %s\n\n", frame("s", true, "q"))
			return // the server ends the stream, as a dropped slow subscriber does
		}
		fmt.Fprintf(w, "data: %s\n\n", frame("s", false, "answer tok-2"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	a, err := watchActivity(&proc{api: srv.URL + "/api"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if _, ok := a.settled("s", "tok-2", 5*time.Second); !ok {
		t.Fatal("the reopened stream's snapshot did not settle the turn")
	}
	if _, re := a.counts(); re != 1 {
		t.Fatalf("reconnects %d, want 1", re)
	}
}
