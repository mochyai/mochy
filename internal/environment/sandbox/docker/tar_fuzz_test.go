package docker

import (
	"archive/tar"
	"bytes"
	"testing"
)

func FuzzReadTarFile(f *testing.F) {
	var seed bytes.Buffer
	tw := tar.NewWriter(&seed)
	if err := tw.WriteHeader(&tar.Header{Name: "file", Mode: 0o600, Size: 2}); err != nil {
		f.Fatal(err)
	}
	if _, err := tw.Write([]byte("ok")); err != nil {
		f.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		f.Fatal(err)
	}
	f.Add(seed.Bytes(), int64(0), int64(1<<20))
	f.Add(seed.Bytes(), int64(1), int64(1))
	f.Add([]byte("bad header"), int64(0), int64(1<<20))
	f.Add([]byte{}, int64(0), int64(1<<20))
	f.Fuzz(func(t *testing.T, b []byte, off, max int64) {
		if off < 0 {
			off = 0
		}
		if max < 0 {
			max = 0
		}
		if max > 1<<20 {
			max = 1 << 20
		}
		data, ver, found, err := readTarFile(bytes.NewReader(b), "file", off, max, true, -1)
		sliceData, sliceVer, sliceFound, sliceErr := readTarFile(bytes.NewReader(b), "file", off, max, false, -1)
		if sliceErr == nil && sliceFound {
			if int64(len(sliceData)) > max {
				t.Fatalf("no-hash captured %d bytes > max %d", len(sliceData), max)
			}
			if sliceVer != "" {
				t.Fatalf("no-hash returned non-empty version %q", sliceVer)
			}
		}
		if err != nil || !found {
			return
		}
		if sliceErr != nil || !sliceFound {
			t.Fatalf("no-hash mismatch on valid tar: found=%v err=%v", sliceFound, sliceErr)
		}
		if int64(len(data)) > max {
			t.Fatalf("captured %d bytes > max %d", len(data), max)
		}
		if ver == "" {
			t.Fatal("found regular file with empty version")
		}
		statData, statVer, statFound, statErr := readTarFile(bytes.NewReader(b), "file", 0, 0, true, -1)
		if statErr != nil || !statFound || len(statData) != 0 || statVer != ver {
			t.Fatalf("stat mismatch: data=%d ver=%q (want %q) found=%v err=%v", len(statData), statVer, ver, statFound, statErr)
		}
	})
}
