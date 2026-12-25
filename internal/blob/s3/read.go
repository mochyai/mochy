package s3

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3api "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/mochyai/mochy/internal/blob"
)

// Get reads the whole object or a byte span in one GetObject without a
// preceding HeadObject. A span sends a Range header and validates the object's
// full size from Content-Range (falling back to Stat only for zero-length
// spans or 416 responses, where exact-EOF selects zero bytes).
func (s *Store) Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	if err := blob.ValidKey(key); err != nil {
		return nil, blob.Info{}, err
	}
	if o == blob.Whole {
		out, err := s.client.GetObject(ctx, &s3api.GetObjectInput{Bucket: aws.String(s.bucket), Key: s.key(key)})
		if err != nil {
			return nil, blob.Info{}, readErr("get", key, err)
		}
		info, err := objectInfo(key, aws.ToInt64(out.ContentLength), out.ContentType, out.Metadata)
		if err != nil {
			out.Body.Close()
			return nil, blob.Info{}, err
		}
		return out.Body, info, nil
	}
	if o.Offset < 0 {
		return nil, blob.Info{}, fmt.Errorf("%w: offset %d", blob.ErrInvalidRange, o.Offset)
	}
	if o.Length == 0 || (o.Length > 0 && o.Offset > math.MaxInt64-o.Length) {
		return s.getEmptyOrInvalidSpan(ctx, key, o)
	}
	in := &s3api.GetObjectInput{Bucket: aws.String(s.bucket), Key: s.key(key)}
	if o.Length > 0 {
		in.Range = aws.String(fmt.Sprintf("bytes=%d-%d", o.Offset, o.Offset+o.Length-1))
	} else {
		in.Range = aws.String(fmt.Sprintf("bytes=%d-", o.Offset))
	}
	out, err := s.client.GetObject(ctx, in)
	if err != nil {
		rerr := readErr("get", key, err)
		if errors.Is(rerr, blob.ErrInvalidRange) {
			return s.getEmptyOrInvalidSpan(ctx, key, o)
		}
		return nil, blob.Info{}, rerr
	}
	if cr := aws.ToString(out.ContentRange); cr != "" {
		total, err := parseContentRangeTotal(cr)
		if err != nil {
			out.Body.Close()
			return nil, blob.Info{}, fmt.Errorf("s3: get %q: %w", key, err)
		}
		_, n, err := blob.Span(total, o)
		if err != nil {
			out.Body.Close()
			return nil, blob.Info{}, err
		}
		if gotLen := aws.ToInt64(out.ContentLength); gotLen != n {
			out.Body.Close()
			return nil, blob.Info{}, fmt.Errorf("s3: get %q: range length %d, want %d", key, gotLen, n)
		}
		info, err := objectInfo(key, total, out.ContentType, out.Metadata)
		if err != nil {
			out.Body.Close()
			return nil, blob.Info{}, err
		}
		return out.Body, info, nil
	}
	// Server returned 200 OK (full object, e.g., empty object or ignored Range).
	total := aws.ToInt64(out.ContentLength)
	off, n, err := blob.Span(total, o)
	if err != nil {
		out.Body.Close()
		return nil, blob.Info{}, err
	}
	info, err := objectInfo(key, total, out.ContentType, out.Metadata)
	if err != nil {
		out.Body.Close()
		return nil, blob.Info{}, err
	}
	if n == 0 {
		out.Body.Close()
		return io.NopCloser(strings.NewReader("")), info, nil
	}
	if off == 0 && n == total {
		return out.Body, info, nil
	}
	if _, err := io.CopyN(io.Discard, out.Body, off); err != nil {
		out.Body.Close()
		return nil, blob.Info{}, fmt.Errorf("s3: get %q: skip offset: %w", key, err)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(out.Body, n), out.Body}, info, nil
}

func (s *Store) getEmptyOrInvalidSpan(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	info, err := s.Stat(ctx, key)
	if err != nil {
		return nil, blob.Info{}, err
	}
	_, n, err := blob.Span(info.Size, o)
	if err != nil {
		return nil, blob.Info{}, err
	}
	if n == 0 {
		return io.NopCloser(strings.NewReader("")), info, nil
	}
	return nil, blob.Info{}, fmt.Errorf("%w: unexpected empty range for %q", blob.ErrInvalidRange, key)
}

func parseContentRangeTotal(cr string) (int64, error) {
	_, rest, ok := strings.Cut(cr, "/")
	if !ok || rest == "" || rest == "*" {
		return 0, fmt.Errorf("invalid Content-Range %q", cr)
	}
	total, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || total < 0 {
		return 0, fmt.Errorf("invalid Content-Range %q", cr)
	}
	return total, nil
}

// GetForeign reads the whole object as stored, without the digest every
// object a Store writes carries: for objects another system wrote in the
// bucket (the old system's images and memory files, which import-v0 reads).
func (s *Store) GetForeign(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := blob.ValidKey(key); err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(ctx, &s3api.GetObjectInput{Bucket: aws.String(s.bucket), Key: s.key(key)})
	if err != nil {
		return nil, readErr("get", key, err)
	}
	return out.Body, nil
}

// Stat reads the object's metadata with HeadObject.
func (s *Store) Stat(ctx context.Context, key string) (blob.Info, error) {
	if err := blob.ValidKey(key); err != nil {
		return blob.Info{}, err
	}
	out, err := s.client.HeadObject(ctx, &s3api.HeadObjectInput{Bucket: aws.String(s.bucket), Key: s.key(key)})
	if err != nil {
		return blob.Info{}, readErr("stat", key, err)
	}
	return objectInfo(key, aws.ToInt64(out.ContentLength), out.ContentType, out.Metadata)
}

// objectInfo is key's Info from a response's headers. An object without a valid
// digest is only accepted in the staging namespace for legacy uploads.
func objectInfo(key string, size int64, ct *string, meta map[string]string) (blob.Info, error) {
	i := blob.Info{Key: key, Size: size, ContentType: aws.ToString(ct)}
	if blob.IsStagingKey(key) && meta[metaSHA256] == "" {
		return i, nil
	}
	b, err := hex.DecodeString(meta[metaSHA256])
	if err != nil || len(b) != len(i.SHA256) {
		return blob.Info{}, fmt.Errorf("s3: object %q has no valid x-amz-meta-%s", key, metaSHA256)
	}
	copy(i.SHA256[:], b)
	return i, nil
}

// Delete removes the object; S3 answers a missing key with success.
func (s *Store) Delete(ctx context.Context, key string) error {
	if err := blob.ValidKey(key); err != nil {
		return err
	}
	_, err := s.client.DeleteObject(ctx, &s3api.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: s.key(key)})
	if err != nil {
		return fmt.Errorf("s3: delete %q: %w", key, err)
	}
	return nil
}

// List pages through the objects under prefix, handing back keys without
// the store's own prefix.
func (s *Store) List(ctx context.Context, prefix string) iter.Seq2[blob.ListEntry, error] {
	return func(yield func(blob.ListEntry, error) bool) {
		p := s3api.NewListObjectsV2Paginator(s.client, &s3api.ListObjectsV2Input{
			Bucket: aws.String(s.bucket), Prefix: s.key(prefix),
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				yield(blob.ListEntry{}, fmt.Errorf("s3: list %q: %w", prefix, err))
				return
			}
			for _, obj := range page.Contents {
				k, _ := strings.CutPrefix(aws.ToString(obj.Key), s.prefix)
				if !yield(blob.ListEntry{Key: k, Size: aws.ToInt64(obj.Size)}, nil) {
					return
				}
			}
		}
	}
}
