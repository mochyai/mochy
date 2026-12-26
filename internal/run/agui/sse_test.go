package agui_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/run/agui"
)

func TestAppendFrame(t *testing.T) {
	b, err := agui.AppendFrame(nil, "3.7", agui.TextMessageEnd{MessageID: "m"})
	if err != nil {
		t.Fatal(err)
	}
	b, err = agui.AppendFrame(b, "", agui.RunFinished{ThreadID: "t", RunID: "r"})
	if err != nil {
		t.Fatal(err)
	}
	want := "id: 3.7\ndata: {\"type\":\"TEXT_MESSAGE_END\",\"messageId\":\"m\"}\n\n" +
		"data: {\"type\":\"RUN_FINISHED\",\"threadId\":\"t\",\"runId\":\"r\"}\n\n"
	if string(b) != want {
		t.Errorf("got %q\nwant %q", b, want)
	}
}

func TestAppendFrameRefusesAnIDThatBreaksTheFrame(t *testing.T) {
	for _, id := range []string{"a\nb", "a\rb", "a\x00b"} {
		b, err := agui.AppendFrame([]byte("x"), id, agui.TextMessageEnd{MessageID: "m"})
		if err == nil || string(b) != "x" {
			t.Errorf("id %q: %q, %v", id, b, err)
		}
	}
}

func TestReadFrames(t *testing.T) {
	stream := ": keepalive\n\n" +
		"id: 1.0\nevent: ignored\nretry: 10\ndata: {\"a\":1}\n\n" +
		"data: one\r\ndata:two\r\n\r\n" +
		"id: 2.0\n\n" +
		"data: cut off"
	var got []agui.Frame
	for f, err := range agui.ReadFrames(strings.NewReader(stream)) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, f)
	}
	want := []agui.Frame{{ID: "1.0", Data: []byte(`{"a":1}`)}, {Data: []byte("one\ntwo")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestFramesRoundTrip(t *testing.T) {
	events := []agui.Event{
		agui.RunStarted{ThreadID: "t", RunID: "r", ProtocolVersion: agui.Version},
		agui.TextMessageContent{MessageID: "m", Delta: "line one\nline two"},
		agui.RunFinished{ThreadID: "t", RunID: "r", Outcome: agui.CancelledOutcome{}},
	}
	var b []byte
	for i, e := range events {
		var err error
		if b, err = agui.AppendFrame(b, strings.Repeat("x", i), e); err != nil {
			t.Fatal(err)
		}
	}
	var got []agui.Event
	for f, err := range agui.ReadFrames(strings.NewReader(string(b))) {
		if err != nil {
			t.Fatal(err)
		}
		e, err := agui.Decode(f.Data)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	if !reflect.DeepEqual(got, events) {
		t.Errorf("got %#v\nwant %#v", got, events)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestReadFramesReportsAReadError(t *testing.T) {
	for _, err := range agui.ReadFrames(failingReader{}) {
		if err == nil || err.Error() != "boom" {
			t.Fatalf("err = %v", err)
		}
		return
	}
	t.Fatal("no error reported")
}
