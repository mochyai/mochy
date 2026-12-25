package main

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// The fixture plants each case and marks the lines that must be reported
// with "// reported": writes to outer variables, fields, map and pointer
// targets, a package variable, from a nested literal and through the
// lower-case wrapper. Variables reset in the closure's leading statements,
// declared inside it, the blank identifier and a closure that is not an
// InTx one are marked "not reported".
func TestFixture(t *testing.T) {
	src, err := os.ReadFile("testdata/fixture/a/a.go")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i, l := range strings.Split(string(src), "\n") {
		if strings.Contains(l, "// reported") {
			want = append(want, "a/a.go:"+strconv.Itoa(i+1))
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
		t.Fatalf("got\n%q\nwant (13 marked lines)\n%q", got, want)
	}
	if !strings.HasSuffix(lines[2], `: seen["a"] written inside an InTx closure`) {
		t.Errorf("a write names its target: %q", lines[2])
	}
}

func TestBrokenModuleFails(t *testing.T) {
	if _, err := run(t.TempDir()); err == nil {
		t.Fatal("a directory with no module loaded without error")
	}
}
