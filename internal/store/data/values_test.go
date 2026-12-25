package data

import (
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

func TestRebindPG(t *testing.T) {
	tests := []struct{ in, want string }{
		{"SELECT ?", "SELECT $1"},
		{"a = ? AND b = ?", "a = $1 AND b = $2"},
		{"x = '?' AND y = ?", "x = '?' AND y = $1"},
		{`"we?ird" = ?`, `"we?ird" = $1`},
		{"x = 'it''s ?' AND y = ?", "x = 'it''s ?' AND y = $1"},
		{"-- why?\nSELECT ?", "-- why?\nSELECT $1"},
		{"x = 'open ?", "x = 'open ?"},
		{"SELECT ? -- tail?", "SELECT $1 -- tail?"},
	}
	for _, tt := range tests {
		if got := rebindPG(tt.in); got != tt.want {
			t.Errorf("rebindPG(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestConvertArg(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6789, time.FixedZone("x", 3600))
	var nilSeq *kernel.Seq
	seq := kernel.Seq(7)
	tests := []struct {
		name   string
		e      store.Engine
		in     any
		want   any
		reject bool
	}{
		{"nil", store.EnginePG, nil, nil, false},
		{"nil bytes", store.EngineSQLite, []byte(nil), nil, false},
		{"named int", store.EnginePG, kernel.Seq(3), int64(3), false},
		{"int", store.EngineSQLite, 5, int64(5), false},
		{"pointer", store.EnginePG, &seq, int64(7), false},
		{"nil pointer", store.EnginePG, nilSeq, nil, false},
		{"time pg", store.EnginePG, at, at.UTC().Truncate(time.Microsecond), false},
		{"time sqlite", store.EngineSQLite, at, at.Truncate(time.Microsecond).UnixMicro(), false},
		{"NUL", store.EnginePG, "a\x00", "a\uFFFD", false},
		{"JSON NUL", store.EngineSQLite, `{"a":["\u0000"]}`, `{"a":["` + "\uFFFD" + `"]}`, false},
		{"JSON NUL key", store.EnginePG, `{"\u0000":1}`, `{"` + "\uFFFD" + `":1}`, false},
		{"JSON raw and escaped NUL", store.EnginePG, "{\"a\":\"x\x00y\",\"b\":\"\\u0000\"}", "{\"a\":\"x\uFFFDy\",\"b\":\"\uFFFD\"}", false},
		{"JSON raw NUL and escaped backslash", store.EngineSQLite, "{\"a\":\"x\x00y\",\"b\":\"\\\\u0000\"}", "{\"a\":\"x\uFFFDy\",\"b\":\"\\\\u0000\"}", false},
		{"escaped backslash", store.EngineSQLite, `{"a":"\\u0000"}`, `{"a":"\\u0000"}`, false},
		{"plain text with escape", store.EnginePG, `not json \u0000`, `not json \u0000`, false},
		{"plain text raw and escaped NUL", store.EnginePG, "not json \x00 \\u0000", "not json \uFFFD \\u0000", false},
		{"float", store.EnginePG, 1.5, nil, true},
		{"struct", store.EngineSQLite, struct{}{}, nil, true},
		{"uint overflow", store.EnginePG, ^uint64(0), nil, true},
	}
	for _, tt := range tests {
		got, err := convertArg(tt.e, tt.in)
		if tt.reject {
			if !errors.Is(err, errValue) {
				t.Errorf("%s: err = %v, want errValue", tt.name, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%s: got %#v, %v; want %#v", tt.name, got, err, tt.want)
		}
	}
}

func TestTimeScan(t *testing.T) {
	want := time.Date(2026, 5, 6, 7, 8, 9, 123000, time.UTC)
	tests := []struct {
		name string
		src  any
	}{
		{"pg", want.In(time.FixedZone("y", -7200))},
		{"sqlite", want.UnixMicro()},
	}
	for _, tt := range tests {
		var got time.Time
		if err := (timeScan{&got}).Scan(tt.src); err != nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("%s: %v (%v), %v", tt.name, got, got.Location(), err)
		}
	}
	p := &want
	if err := (timeScan{&p}).Scan(nil); err != nil || p != nil {
		t.Errorf("NULL into *time.Time: %v, %v", p, err)
	}
	var v time.Time
	if err := (timeScan{&v}).Scan(nil); !errors.Is(err, errValue) {
		t.Errorf("NULL into time.Time: err = %v", err)
	}
}
