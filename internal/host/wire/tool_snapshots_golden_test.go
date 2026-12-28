package wire

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestToolSnapshotsMatchGolden pins the exact Name, Desc, CompatVersion,
// ParamsJSON, and Hash of all 30 registered tools against the checked-in
// golden baseline so schema, description, or hash drift fails immediately.
func TestToolSnapshotsMatchGolden(t *testing.T) {
	t.Parallel()
	goldenPath := filepath.Join("testdata", "tool_snapshots.golden.json")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	var want []msgwire.ToolSnapshot
	if err := json.Unmarshal(goldenBytes, &want); err != nil {
		t.Fatalf("decode golden %s: %v", goldenPath, err)
	}
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "wire-root")
		s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), memoryOn(), "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.releaseBlob)
		entries := s.Tools.ListTools()
		got := make([]msgwire.ToolSnapshot, 0, len(entries))
		for _, e := range entries {
			snap, ok := s.Tools.Snapshot(e.Name)
			if !ok {
				t.Fatalf("missing snapshot for registered tool %q", e.Name)
			}
			got = append(got, snap)
		}
		slices.SortFunc(got, func(a, b msgwire.ToolSnapshot) int {
			return strings.Compare(a.Name, b.Name)
		})
		if len(got) != len(want) {
			t.Fatalf("tool snapshot count = %d, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i].Name != want[i].Name {
				t.Errorf("index %d: name = %q, want %q", i, got[i].Name, want[i].Name)
				continue
			}
			if got[i].Hash != want[i].Hash {
				t.Errorf("%s: hash = %q, want %q", got[i].Name, got[i].Hash, want[i].Hash)
			}
			if got[i].CompatVersion != want[i].CompatVersion {
				t.Errorf("%s: compat_version = %d, want %d", got[i].Name, got[i].CompatVersion, want[i].CompatVersion)
			}
			if got[i].Desc != want[i].Desc {
				t.Errorf("%s: desc mismatch\ngot:  %q\nwant: %q", got[i].Name, got[i].Desc, want[i].Desc)
			}
			// json.MarshalIndent HTML-escapes <, >, & inside json.RawMessage
			// when writing the golden file, whereas toolrt.SnapshotOf keeps
			// ParamsJSON unescaped for hashing; unescape only for the per-tool
			// message check while the full-file comparison below checks every
			// byte including key order and escaping.
			gotParams, err := compactUnescapedJSON(got[i].ParamsJSON)
			if err != nil {
				t.Errorf("%s: compact got params_json: %v", got[i].Name, err)
			}
			wantParams, err := compactUnescapedJSON(want[i].ParamsJSON)
			if err != nil {
				t.Errorf("%s: compact want params_json: %v", got[i].Name, err)
			}
			if !bytes.Equal(gotParams, wantParams) {
				t.Errorf("%s: params_json mismatch\ngot:  %s\nwant: %s", got[i].Name, gotParams, wantParams)
			}
		}
		gotBytes, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("marshal got snapshots: %v", err)
		}
		gotBytes = append(gotBytes, '\n')
		if !bytes.Equal(bytes.TrimSpace(gotBytes), bytes.TrimSpace(goldenBytes)) {
			t.Errorf("marshaled snapshots differ from %s byte-for-byte (got %d bytes, want %d bytes)",
				goldenPath, len(bytes.TrimSpace(gotBytes)), len(bytes.TrimSpace(goldenBytes)))
		}
	})
}

func compactUnescapedJSON(raw json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, err
	}
	b := buf.Bytes()
	b = bytes.ReplaceAll(b, []byte(`\u003c`), []byte("<"))
	b = bytes.ReplaceAll(b, []byte(`\u003e`), []byte(">"))
	b = bytes.ReplaceAll(b, []byte(`\u0026`), []byte("&"))
	return b, nil
}
