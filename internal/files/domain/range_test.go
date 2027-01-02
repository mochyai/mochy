package domain

import (
	"net/http"
	"testing"
)

// Port of internal/api/file_preview_test.go::TestParseSingleRange.
func TestParseSingleRange(t *testing.T) {
	for _, tt := range []struct {
		name, header   string
		size           int64
		offset, length int64
		status         int
		wantErr        bool
	}{
		{name: "full", size: 10, length: 10, status: http.StatusOK},
		{name: "bounded", header: "bytes=2-5", size: 10, offset: 2, length: 4, status: http.StatusPartialContent},
		{name: "open ended", header: "bytes=7-", size: 10, offset: 7, length: 3, status: http.StatusPartialContent},
		{name: "suffix", header: "bytes=-4", size: 10, offset: 6, length: 4, status: http.StatusPartialContent},
		{name: "clamped end", header: "bytes=7-99", size: 10, offset: 7, length: 3, status: http.StatusPartialContent},
		{name: "start outside", header: "bytes=10-", size: 10, wantErr: true},
		{name: "reversed", header: "bytes=8-3", size: 10, wantErr: true},
		{name: "multiple", header: "bytes=0-1,4-5", size: 10, wantErr: true},
		{name: "range empty file", header: "bytes=0-0", size: 0, wantErr: true},
		{name: "not bytes", header: "items=0-1", size: 10, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseRange(tt.header, tt.size)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && (got.Offset != tt.offset || got.Length != tt.length || got.Status != tt.status) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestZeroOffsetOpenLen(t *testing.T) {
	for _, tt := range []struct {
		header string
		wantOK bool
		wantLn int64
	}{
		{header: "", wantOK: true, wantLn: -1},
		{header: "bytes=0-", wantOK: true, wantLn: -1},
		{header: "bytes=0-0", wantOK: true, wantLn: int64(SniffBytes)},
		{header: "bytes=0-1023", wantOK: true, wantLn: 1024},
		{header: "bytes=0-9223372036854775807", wantOK: true, wantLn: -1},
		{header: "bytes=1-10", wantOK: false, wantLn: 0},
		{header: "bytes=-10", wantOK: false, wantLn: 0},
		{header: "bytes=0-1,2-3", wantOK: false, wantLn: 0},
		{header: "items=0-1", wantOK: false, wantLn: 0},
		{header: "bytes=0--1", wantOK: false, wantLn: 0},
	} {
		t.Run(tt.header, func(t *testing.T) {
			ok, ln := ZeroOffsetOpenLen(tt.header)
			if ok != tt.wantOK || ln != tt.wantLn {
				t.Fatalf("ZeroOffsetOpenLen(%q) = (%v, %d), want (%v, %d)", tt.header, ok, ln, tt.wantOK, tt.wantLn)
			}
		})
	}
}
