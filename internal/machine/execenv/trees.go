package execenv

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

const (
	// maxPutBytes caps the raw file data carried by one fs.put RPC.
	maxPutBytes int64 = 4 << 20
	// putHeadBudget bounds the JSON header line of one fs.put RPC so many
	// small file descriptors never push the frame over the message limit.
	putHeadBudget int64 = 64 << 10
	// putWait bounds how long one fs.put call may run on the daemon.
	putWait = 2 * time.Minute
	// maxGetReqBytes bounds the JSON request payload of one fs.get RPC,
	// comfortably below RelayBodyBudget(MinMessageBytes) = 704 KiB.
	maxGetReqBytes int64 = 256 << 10
	// getWait bounds how long one fs.get call may run on the daemon.
	getWait = 2 * time.Minute
)

// treeFS adds execenv.Trees to fsys when the daemon speaks protocol >= 1.2.
type treeFS struct{ fsys }

var _ execenv.Trees = treeFS{}

// Archive is unsupported on machine worlds; callers fall back to per-file reads.
func (treeFS) Archive(context.Context, execenv.Target) (io.ReadCloser, error) {
	return nil, execenv.ErrUnsupported
}

// Extract unpacks regular files from tar stream r into directory t using
// batched stateless fs.put RPCs bounded by the provider's putBytes and
// putHeadBudget. Non-regular tar entries are skipped; non-local entry names
// are rejected with an error.
func (f treeFS) Extract(ctx context.Context, t execenv.Target, r io.Reader) error {
	putBytes := f.w.p.putBytes
	baseHead, err := json.Marshal(fsPutHead{World: f.w.h.world(), Root: t.Path})
	if err != nil {
		return err
	}
	// Reserve the ,"segs":[] wrapper bytes added when Segs is non-empty.
	baseBytes := int64(len(baseHead)) + int64(len(`,"segs":[]`))

	tr := tar.NewReader(r)
	var (
		segs       []fsPutSeg
		raw        []byte
		headBytes  = baseBytes
		largeBuf   []byte
		payloadBuf []byte
		sent       bool
	)
	flush := func() error {
		var err error
		payloadBuf, err = f.sendPut(ctx, t.Path, segs, raw, payloadBuf)
		if err != nil {
			return err
		}
		segs = segs[:0]
		raw = raw[:0]
		headBytes = baseBytes
		sent = true
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		rel := path.Clean(hdr.Name)
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "../") {
			return fmt.Errorf("machine: unsafe tar entry %q", hdr.Name)
		}
		segPath := joinChildPath(t.Path, rel)

		if hdr.Size > putBytes {
			if len(segs) > 0 {
				if err := flush(); err != nil {
					return err
				}
			}
			if largeBuf == nil {
				largeBuf = make([]byte, putBytes)
			}
			for off := int64(0); off < hdr.Size; {
				if err := ctx.Err(); err != nil {
					return err
				}
				want := min(putBytes, hdr.Size-off)
				if _, err := io.ReadFull(tr, largeBuf[:want]); err != nil {
					return err
				}
				if payloadBuf, err = f.sendPut(ctx, t.Path, []fsPutSeg{{Path: segPath, Off: off, Len: want}}, largeBuf[:want], payloadBuf); err != nil {
					return err
				}
				sent = true
				off += want
			}
			continue
		}

		seg := fsPutSeg{Path: segPath, Len: hdr.Size}
		segJSON, err := json.Marshal(seg)
		if err != nil {
			return err
		}
		segBytes := int64(len(segJSON)) + 1
		if len(segs) > 0 && (int64(len(raw))+hdr.Size > putBytes || headBytes+segBytes > putHeadBudget) {
			if err := flush(); err != nil {
				return err
			}
		}
		if hdr.Size > 0 {
			start := len(raw)
			raw = slices.Grow(raw, int(hdr.Size))[:start+int(hdr.Size)]
			if _, err := io.ReadFull(tr, raw[start:]); err != nil {
				return err
			}
		}
		segs = append(segs, seg)
		headBytes += segBytes
	}

	if len(segs) > 0 || !sent {
		return flush()
	}
	return nil
}

func (f treeFS) sendPut(ctx context.Context, root string, segs []fsPutSeg, raw, buf []byte) ([]byte, error) {
	head, err := json.Marshal(fsPutHead{World: f.w.h.world(), Root: root, Segs: segs})
	if err != nil {
		return buf, err
	}
	need := len(head) + 1 + len(raw)
	if cap(buf) < need {
		buf = make([]byte, need)
	} else {
		buf = buf[:need]
	}
	copy(buf, head)
	buf[len(head)] = '\n'
	copy(buf[len(head)+1:], raw)
	return buf, f.w.p.callJSON(ctx, f.w.h, opFSPut, buf, nil, putWait)
}

func joinChildPath(root, rel string) string {
	return strings.TrimRight(root, "/") + "/" + rel
}

// bulkFS adds execenv.BatchReader to treeFS when the daemon speaks protocol >= 1.3.
type bulkFS struct{ treeFS }

var _ execenv.BatchReader = bulkFS{}

// ReadFiles fetches regular files in batches over fs.get, chunking request
// payloads under maxGetReqBytes and looping when the daemon truncates a reply
// at its 1 MiB response cap.
func (f bulkFS) ReadFiles(ctx context.Context, ts []execenv.Target) ([][]byte, error) {
	if len(ts) == 0 {
		return nil, nil
	}
	baseReq, err := json.Marshal(fsGetReq{World: f.w.h.world(), Paths: []string{}})
	if err != nil {
		return nil, err
	}
	baseBytes := int64(len(baseReq))
	out := make([][]byte, 0, len(ts))

	for i := 0; i < len(ts); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var paths []string
		reqBytes := baseBytes
		for j := i; j < len(ts); j++ {
			p := ts[j].Path
			pJSON, err := json.Marshal(p)
			if err != nil {
				return nil, err
			}
			pBytes := int64(len(pJSON)) + 1
			if len(paths) > 0 && reqBytes+pBytes > maxGetReqBytes {
				break
			}
			paths = append(paths, p)
			reqBytes += pBytes
		}
		payload, err := json.Marshal(fsGetReq{World: f.w.h.world(), Paths: paths})
		if err != nil {
			return nil, err
		}
		body, err := f.w.p.invokeRaw(ctx, f.w.h, opFSGet, payload, getWait)
		if err != nil {
			return nil, err
		}
		headBytes, raw, hasNL := bytes.Cut(body, []byte{'\n'})
		var head fsGetHead
		if err := json.Unmarshal(headBytes, &head); err != nil {
			return nil, fmt.Errorf("machine: %s reply: %w", opFSGet, err)
		}
		if head.Err != nil {
			return nil, replyError(opFSGet, head.Err)
		}
		if !hasNL || len(head.Lens) == 0 || len(head.Lens) > len(paths) {
			return nil, fmt.Errorf("machine: %s malformed reply (hasNL=%v lens=%d paths=%d)", opFSGet, hasNL, len(head.Lens), len(paths))
		}
		rawLen := int64(len(raw))
		var pos int64
		for _, l := range head.Lens {
			if l < 0 || l > rawLen-pos {
				return nil, fmt.Errorf("machine: %s malformed reply length %d (remaining %d)", opFSGet, l, rawLen-pos)
			}
			pos += l
		}
		if pos != rawLen {
			return nil, fmt.Errorf("machine: %s reply length sum %d does not match body %d", opFSGet, pos, rawLen)
		}
		pos = 0
		for _, l := range head.Lens {
			out = append(out, raw[pos:pos+l:pos+l])
			pos += l
		}
		i += len(head.Lens)
	}
	return out, nil
}
