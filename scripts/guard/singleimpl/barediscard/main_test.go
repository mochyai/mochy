package main

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestFixture(t *testing.T) {
	src, err := os.ReadFile("testdata/fixture/a/a.go")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	linesSrc := strings.Split(string(src), "\n")
	for i, l := range linesSrc {
		switch strings.TrimSpace(l) {
		case "// MUST_REPORT":
			want = append(want, "a/a.go:"+strconv.Itoa(i+2))
		case "// MUST_REPORT_2":
			want = append(want, "a/a.go:"+strconv.Itoa(i+2), "a/a.go:"+strconv.Itoa(i+2))
		}
	}
	lines, err := run("testdata/fixture")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lines {
		where, _, _ := strings.Cut(strings.TrimPrefix(l, "a/a.go:"), ":")
		got = append(got, "a/a.go:"+where)
	}
	if len(want) != 13 || !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%q\nwant (13 reported error slots)\n%q\nfull output:\n%s", got, want, strings.Join(lines, "\n"))
	}
}

func TestBrokenModuleFails(t *testing.T) {
	if _, err := run(t.TempDir()); err == nil {
		t.Fatal("a directory with no module loaded without error")
	}
}
