package kernel_test

import (
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestPrefHintGoldenJSON(t *testing.T) {
	cases := []struct {
		name string
		hint kernel.PrefHint
		want string
	}{
		{
			name: "without tree omits tree field",
			hint: kernel.PrefHint{Owner: "o1", Topic: "identity"},
			want: `{"owner":"o1","topic":"identity"}`,
		},
		{
			name: "with tree includes tree field",
			hint: kernel.PrefHint{Owner: "o2", Topic: "agent.draft", Tree: "t9"},
			want: `{"owner":"o2","topic":"agent.draft","tree":"t9"}`,
		},
		{
			name: "with paths includes paths field",
			hint: kernel.PrefHint{Owner: "o3", Topic: "space", Paths: []string{"docs", "notes/"}},
			want: `{"owner":"o3","topic":"space","paths":["docs","notes/"]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := tc.hint.Encode()
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if string(b) != tc.want {
				t.Fatalf("Encode = %s, want %s", b, tc.want)
			}
			got, err := kernel.DecodePrefHint(b)
			if err != nil {
				t.Fatalf("DecodePrefHint: %v", err)
			}
			if !reflect.DeepEqual(got, tc.hint) {
				t.Fatalf("DecodePrefHint = %+v, want %+v", got, tc.hint)
			}
		})
	}
	if _, err := kernel.DecodePrefHint([]byte(`{bad`)); err == nil {
		t.Fatal("DecodePrefHint invalid JSON = nil, want error")
	}
	if kernel.PrefTopic != "account-pref-changed" {
		t.Fatalf("PrefTopic = %q, want account-pref-changed", kernel.PrefTopic)
	}
}
