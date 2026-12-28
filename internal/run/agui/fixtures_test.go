package agui_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/run/agui"
)

// Every valid upstream fixture decodes into its type and encodes back to
// the same JSON: no member is unknown to the types, none is lost, and
// required ones stay present.
func TestValidFixturesRoundTrip(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "spec", "fixtures", "*", "valid", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, f := range files {
		def := filepath.Base(filepath.Dir(filepath.Dir(f)))
		t.Run(def+"/"+strings.TrimSuffix(filepath.Base(f), ".json"), func(t *testing.T) {
			want, ok := defTypes[def]
			if !ok {
				t.Fatalf("fixture of %s, which has no Go type", def)
			}
			in, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeAs(in, want)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if reflect.TypeOf(got) != reflect.TypeOf(want) {
				t.Fatalf("decoded %T, want %T", got, want)
			}
			out, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if !sameJSON(t, in, out) {
				t.Errorf("round trip changed the fixture:\n in: %s\nout: %s", in, out)
			}
		})
	}
}

// decodeAs decodes an event with Decode and anything else into want's
// type.
func decodeAs(b []byte, want any) (any, error) {
	if _, ok := want.(agui.Event); ok {
		return agui.Decode(b)
	}
	p := reflect.New(reflect.TypeOf(want))
	err := json.Unmarshal(b, p.Interface())
	return p.Elem().Interface(), err
}

func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}
