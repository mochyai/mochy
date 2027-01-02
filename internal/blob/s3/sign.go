package s3

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	s3api "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/mochyai/mochy/internal/blob"
)

// SignedURL presigns a GetObject or a PutObject on the presign client.
// Unmeasured PUTs use temporary staging keys with only Content-Type bound.
// Declared PUTs follow the immutable-object rules below.
//
// A PUT signs Content-Length, Content-Type, the SHA-256 checksum and
// x-amz-meta-sha256 with the same digest, so the store refuses any other
// body or type, and the metadata Stat reads cannot be set apart from the
// checksum S3 verified: a leaked or replayed URL can only write the same
// declared bytes. If-None-Match is omitted so S3-compatible stores without
// conditional writes accept signed uploads. Every signed header but Host
// and Content-Length, which the client sets itself, is in Signed.Headers:
// the signer never hoists checksum or metadata headers into the query, so
// the client must send them.
//
// A GET uses o.ContentType directly when the caller supplies the object's
// authoritative stored media type, avoiding a HeadObject round-trip; when
// empty, it reads the object's type via Stat. Either way, a type outside
// blob.InlineSafe is overridden to an octet-stream attachment through the
// signed response-content-* parameters, so user content never renders as a page.
func (s *Store) SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	if err := blob.ValidKey(key); err != nil {
		return blob.Signed{}, err
	}
	if o.Unmeasured && !blob.IsStagingKey(key) {
		return blob.Signed{}, fmt.Errorf("blob: unmeasured upload needs a staging key")
	}
	if err := blob.CheckSignOpts(o); err != nil {
		return blob.Signed{}, err
	}
	// The signer stamps X-Amz-Date in whole seconds after this instant, so
	// the URL lives at least until now, truncated, plus the TTL.
	now := time.Now()
	expires := s3api.WithPresignExpires(o.TTL)
	var req *v4.PresignedHTTPRequest
	var err error
	if o.Method == http.MethodPut {
		in := &s3api.PutObjectInput{
			Bucket: aws.String(s.bucket), Key: s.key(key), ContentLength: aws.Int64(o.Size),
			ContentType: aws.String(o.ContentType), ChecksumSHA256: checksum(o.SHA256[:]),
			Metadata: map[string]string{metaSHA256: hex.EncodeToString(o.SHA256[:])},
		}
		if o.Unmeasured {
			in.ContentLength, in.ChecksumSHA256 = nil, nil
			in.Metadata = nil
		}
		req, err = s.signer.PresignPutObject(ctx, in, expires, keepContentType(o.ContentType))
	} else {
		mediaType := o.ContentType
		if mediaType == "" {
			var info blob.Info
			if info, err = s.Stat(ctx, key); err != nil {
				return blob.Signed{}, err
			}
			mediaType = info.ContentType
		}
		ct, disp := blob.Download(mediaType, o.Filename, o.Attachment)
		req, err = s.signer.PresignGetObject(ctx, &s3api.GetObjectInput{
			Bucket: aws.String(s.bucket), Key: s.key(key),
			ResponseContentType: aws.String(ct), ResponseContentDisposition: aws.String(disp),
		}, expires)
	}
	if err != nil {
		return blob.Signed{}, fmt.Errorf("s3: sign %s %q: %w", o.Method, key, err)
	}
	sg := blob.Signed{URL: req.URL, Method: o.Method, Headers: http.Header{}, ExpiresAt: now.Truncate(time.Second).Add(o.TTL)}
	if s.rewriteOrigin != "" {
		// Keep the SDK's escaped path and raw query together, including the
		// signature. The proxy restores the signed Host on its upstream hop.
		u, err := url.Parse(req.URL)
		if err != nil {
			return blob.Signed{}, fmt.Errorf("s3: invalid presigned URL")
		}
		sg.URL = s.rewriteOrigin + u.RequestURI()
	}
	for k, vs := range req.SignedHeader {
		if k != "Host" && k != "Content-Length" {
			sg.Headers[k] = vs
		}
	}
	if exp, err := s.credentialExpiry(ctx); err != nil {
		return blob.Signed{}, err
	} else if !exp.IsZero() && exp.Before(sg.ExpiresAt) {
		sg.ExpiresAt = exp
	}
	return sg, nil
}

// keepContentType signs Content-Type on a zero-length PUT too: the SDK's
// presign drops the header when Content-Length is 0
// (awshttp.RemoveContentTypeHeader), which would leave an empty upload's
// type up to the client.
func keepContentType(ct string) func(*s3api.PresignOptions) {
	set := middleware.BuildMiddlewareFunc("KeepContentType", func(ctx context.Context, in middleware.BuildInput,
		next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
		if req, ok := in.Request.(*smithyhttp.Request); ok {
			req.Header.Set("Content-Type", ct)
		}
		return next.HandleBuild(ctx, in)
	})
	return func(o *s3api.PresignOptions) {
		o.ClientOptions = append(o.ClientOptions, func(co *s3api.Options) {
			co.APIOptions = append(co.APIOptions, func(st *middleware.Stack) error {
				return st.Build.Insert(set, "RemoveContentTypeHeader", middleware.After)
			})
		})
	}
}

// credentialExpiry is when the signing credentials expire, zero when they
// do not: a URL signed with STS credentials stops working then.
func (s *Store) credentialExpiry(ctx context.Context) (time.Time, error) {
	creds, err := s.client.Options().Credentials.Retrieve(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("s3: credentials: %w", err)
	}
	if !creds.CanExpire {
		return time.Time{}, nil
	}
	return creds.Expires, nil
}
