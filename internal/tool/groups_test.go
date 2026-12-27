package tool

import (
	"reflect"
	"testing"
)

func TestExpandGroups(t *testing.T) {
	cases := []struct{ in, want []string }{
		{nil, nil},
		{[]string{"web"}, []string{"web"}},
		{[]string{"runner", "web"}, []string{"fs", "shell", "todo", "web"}},
		{[]string{"fs", "s3", "runner"}, []string{"fs", "s3", "shell", "todo"}},
		{[]string{"agent"}, []string{"delegation", "sessions"}},
		{[]string{"delegation"}, []string{"delegation", "sessions"}},
		{[]string{"sessions"}, []string{"sessions"}},
		{[]string{"memories", "web"}, []string{"web"}},
		{[]string{"memory", "memories"}, nil},
		{[]string{"memory"}, nil},
	}
	for _, c := range cases {
		if got := ExpandGroups(c.in); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("ExpandGroups(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestSwitchableGroups(t *testing.T) {
	want := []string{"agent", "image", "runner", "s3", "web"}
	for _, groups := range [][]string{
		{"delegation", "fs", "image", "interaction", "memory", "s3", "sessions", "shell", "skills", "todo", "web"},
		{"delegation", "fs", "image", "interaction", "memories", "s3", "shell", "skills", "todo", "web"},
		{"delegation", "fs", "image", "interaction", "s3", "shell", "skills", "todo", "web"},
	} {
		got := SwitchableGroups(groups, []string{"interaction"})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("SwitchableGroups(%v) = %v, want %v", groups, got, want)
		}
	}
	if got := SwitchableGroups(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("empty SwitchableGroups = %#v, want non-nil empty slice", got)
	}
}
