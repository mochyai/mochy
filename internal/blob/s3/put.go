package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3api "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/mochyai/mochy/internal/blob"
)

// multipartThreshold is the largest object written with one PutObject; it
// is buffered whole, so it is also the most a small Put holds in memory.
const multipartThreshold = 20 << 20

// partSize is the size of every part but the last. 8 MiB parts keep a
// 5 GiB object (blob.MaxPutSize) under S3's 10000 parts.
const partSize = 8 << 20

// metaSHA256 is the user metadata holding the verified whole-object digest
// in hex, which Stat reads back: a multipart object has no whole-object
// checksum S3 would return.
const metaSHA256 = "sha256"

// abortBudget bounds the abort of a failed multipart upload, which runs
// even when the Put's ctx is done.
const abortBudget = 30 * time.Second

// Put verifies r against o while writing and creates the object only when
// both match. A body up to multipartThreshold is read and checked before
// anything is sent; a larger one is sent in parts and completed only when
// its whole digest matches.
func (s *Store) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	if err := blob.ValidKey(key); err != nil {
		return blob.Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return blob.Info{}, err
	}
	if o.Size < 0 {
		return blob.Info{}, fmt.Errorf("%w: negative size %d", blob.ErrMismatch, o.Size)
	}
	var err error
	if o.Size <= multipartThreshold {
		err = s.putOne(ctx, key, r, o)
	} else {
		err = s.putParts(ctx, key, r, o)
	}
	if err != nil {
		return blob.Info{}, err
	}
	return blob.Info{Key: key, Size: o.Size, ContentType: o.ContentType, SHA256: o.SHA256}, nil
}

func (s *Store) putOne(ctx context.Context, key string, r io.Reader, o blob.PutOpts) error {
	// One byte past the declared size is read so an oversized body is caught.
	b, err := io.ReadAll(io.LimitReader(ctxReader{ctx, r}, o.Size+1))
	if err != nil {
		return fmt.Errorf("s3: read body of %q: %w", key, err)
	}
	if int64(len(b)) != o.Size || blob.SHA256(sha256.Sum256(b)) != o.SHA256 {
		return fmt.Errorf("%w: %q got %d bytes", blob.ErrMismatch, key, len(b))
	}
	_, err = s.client.PutObject(ctx, &s3api.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: s.key(key), Body: bytes.NewReader(b),
		ContentLength: aws.Int64(o.Size), ContentType: contentType(o.ContentType),
		ChecksumSHA256: checksum(o.SHA256[:]),
		Metadata:       map[string]string{metaSHA256: hex.EncodeToString(o.SHA256[:])},
	})
	if err != nil {
		return putErr(key, err)
	}
	return nil
}

func (s *Store) putParts(ctx context.Context, key string, r io.Reader, o blob.PutOpts) error {
	up, err := s.client.CreateMultipartUpload(ctx, &s3api.CreateMultipartUploadInput{
		Bucket: aws.String(s.bucket), Key: s.key(key), ContentType: contentType(o.ContentType),
		ChecksumAlgorithm: types.ChecksumAlgorithmSha256,
		Metadata:          map[string]string{metaSHA256: hex.EncodeToString(o.SHA256[:])},
	})
	if err != nil {
		return fmt.Errorf("s3: start upload of %q: %w", key, err)
	}
	done := false
	defer func() {
		if !done {
			s.abort(key, up.UploadId)
		}
	}()
	parts, err := s.sendParts(ctx, key, up.UploadId, r, o)
	if err != nil {
		return err
	}
	_, err = s.client.CompleteMultipartUpload(ctx, &s3api.CompleteMultipartUploadInput{
		Bucket: aws.String(s.bucket), Key: s.key(key), UploadId: up.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil {
		return putErr(key, err)
	}
	done = true
	return nil
}

// sendParts uploads r in parts while counting and hashing it, and returns
// the parts only when the whole body matches o.
func (s *Store) sendParts(ctx context.Context, key string, id *string, r io.Reader, o blob.PutOpts) ([]types.CompletedPart, error) {
	whole := sha256.New()
	body := io.TeeReader(io.LimitReader(ctxReader{ctx, r}, o.Size+1), whole)
	buf := make([]byte, partSize)
	var parts []types.CompletedPart
	var sent int64
	for n := int32(1); ; n++ {
		m, err := io.ReadFull(body, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, fmt.Errorf("s3: read body of %q: %w", key, err)
		}
		if m == 0 {
			break
		}
		sent += int64(m)
		if sent > o.Size {
			return nil, fmt.Errorf("%w: %q is longer than %d bytes", blob.ErrMismatch, key, o.Size)
		}
		sum := sha256.Sum256(buf[:m])
		out, err := s.client.UploadPart(ctx, &s3api.UploadPartInput{
			Bucket: aws.String(s.bucket), Key: s.key(key), UploadId: id, PartNumber: aws.Int32(n),
			Body: bytes.NewReader(buf[:m]), ContentLength: aws.Int64(int64(m)), ChecksumSHA256: checksum(sum[:]),
		})
		if err != nil {
			if digestRefused(err) {
				return nil, fmt.Errorf("%w: part %d of %q refused by the store", blob.ErrMismatch, n, key)
			}
			return nil, fmt.Errorf("s3: upload part %d of %q: %w", n, key, err)
		}
		parts = append(parts, types.CompletedPart{PartNumber: aws.Int32(n), ETag: out.ETag, ChecksumSHA256: out.ChecksumSHA256})
		if m < partSize {
			break
		}
	}
	if sent != o.Size || blob.SHA256(whole.Sum(nil)) != o.SHA256 {
		return nil, fmt.Errorf("%w: %q got %d bytes", blob.ErrMismatch, key, sent)
	}
	return parts, nil
}

// abort drops a failed upload's parts. It runs on its own budget, so a
// cancelled Put still cleans up; a failure leaves the parts to the
// bucket's lifecycle rule, and the object is not created either way.
func (s *Store) abort(key string, id *string) {
	ctx, cancel := context.WithTimeout(context.Background(), abortBudget)
	defer cancel()
	if _, err := s.client.AbortMultipartUpload(ctx, &s3api.AbortMultipartUploadInput{
		Bucket: aws.String(s.bucket), Key: s.key(key), UploadId: id,
	}); err != nil {
		slog.WarnContext(ctx, "blob/s3: abort multipart upload failed", "key", key, "err", err)
	}
}

func checksum(sum []byte) *string { return aws.String(base64.StdEncoding.EncodeToString(sum)) }

// contentType is nil for an empty type, which S3 stores as its default.
func contentType(ct string) *string {
	if ct == "" {
		return nil
	}
	return aws.String(ct)
}

// ctxReader fails reads once ctx is done, so a cancelled Put stops reading.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
