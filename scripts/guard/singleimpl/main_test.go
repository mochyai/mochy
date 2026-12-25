package main

import (
	"reflect"
	"testing"
)

// The fixture plants each case: one implementation (reported), two, a
// production one plus a test fake, embedded interfaces and promoted or
// pointer methods across packages, an unexported method, and the kinds
// of interface that are not counted.
func TestFixture(t *testing.T) {
	got, err := run("testdata/fixture")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a/a.go:35: a.Embeds: one implementation, b.Both",
		"a/a.go:42: a.hidden: one implementation, a.H",
		"a/a.go:7: a.One: one implementation, a.impl",
		"httpapi/h.go:4: httpapi.Service: one implementation, a.Real",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestBrokenModuleFails(t *testing.T) {
	if _, err := run(t.TempDir()); err == nil {
		t.Fatal("a directory with no module loaded without error")
	}
}
