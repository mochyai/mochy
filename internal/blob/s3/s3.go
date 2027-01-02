// Package s3 is the blob.Store provider on an S3-compatible object store:
// the cloud form's, and single's when storage.blob_url is s3://.
//
// Every call goes through one native client of aws-sdk-go-v2 and names its
// object with key(), which puts the blob URL's prefix= in front: there is
// no second client with its own idea of the key, which once made a
// prefixed store delete and sign the bare key. A separate signing endpoint
// inherits the client's options. A public proxy origin only changes the
// URLs handed out after signing. Neither affects the store's own calls.
//
// Objects carry their verified SHA-256 in x-amz-meta-sha256, and up to
// multipartThreshold are buffered and verified before one PutObject; larger
// ones go up in parts whose checksums S3 verifies while the whole-object
// digest is summed here, and complete only when it matches. Writes omit
// If-None-Match so S3-compatible stores without conditional writes accept
// them; callers guarantee each key is bound to one content digest before Put.
package s3

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	s3api "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/mochyai/mochy/internal/blob"
)

// Config configures a Store.
type Config struct {
	// URL is the blob URL, s3://<bucket>?region=...&endpoint=...&prefix=...
	// (the old storage.blob_url); see parseURL for its parameters.
	// Credentials come from the AWS default chain, never from the URL.
	URL string
	// PresignEndpoint overrides the SDK endpoint for signing only.
	PresignEndpoint string
	// PresignPublicOrigin replaces the origin after signing. Its proxy must
	// restore the signed Host. Either setting declares public reachability.
	PresignPublicOrigin string
}

// maxConnsPerHost bounds idle keep-alive connections to the store; the SDK
// default (10) makes bulk transfers at higher concurrency re-handshake TLS
// on most requests (the old storage.MaxConnsPerHost).
const maxConnsPerHost = 64

// Store is a blob.Store on one bucket, under an optional key prefix.
type Store struct {
	client        *s3api.Client
	signer        *s3api.PresignClient
	bucket        string
	prefix        string
	public        bool
	rewriteOrigin string
	publicOrigin  string
}

var _ blob.Store = (*Store)(nil)

// New opens the bucket cfg.URL names. It makes no request: a bucket that
// does not exist or credentials that do not work show at the first call.
func New(ctx context.Context, cfg Config) (*Store, error) { return newStore(ctx, cfg, nil) }

// newStore is New with every request sent through wrap(client), for the
// tests that lose responses on the way back.
func newStore(ctx context.Context, cfg Config, wrap func(aws.HTTPClient) aws.HTTPClient) (*Store, error) {
	loc, err := parseURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	if err := checkEndpoint("presign endpoint", cfg.PresignEndpoint); err != nil {
		return nil, err
	}
	rewriteOrigin, err := parsePublicOrigin(cfg.PresignPublicOrigin)
	if err != nil {
		return nil, err
	}
	var opts []func(*config.LoadOptions) error
	if loc.region != "" {
		opts = append(opts, config.WithRegion(loc.region))
	}
	if loc.profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(loc.profile))
	}
	awsCfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("s3: load AWS config: %w", err)
	}
	// Extend the loaded client, which may carry AWS_CA_BUNDLE roots.
	hc, ok := awsCfg.HTTPClient.(*awshttp.BuildableClient)
	if !ok {
		hc = awshttp.NewBuildableClient()
	}
	var client aws.HTTPClient = hc.WithTransportOptions(func(t *http.Transport) {
		t.MaxIdleConns = maxConnsPerHost * 2
		t.MaxIdleConnsPerHost = maxConnsPerHost
	})
	if wrap != nil {
		client = wrap(client)
	}
	awsCfg.HTTPClient = client
	c := s3api.NewFromConfig(awsCfg, func(o *s3api.Options) {
		o.UsePathStyle = loc.pathStyle
		if loc.endpoint != "" {
			o.BaseEndpoint = aws.String(loc.endpoint)
		}
	})
	signing := c
	if cfg.PresignEndpoint != "" {
		signing = s3api.New(c.Options(), func(o *s3api.Options) { o.BaseEndpoint = aws.String(cfg.PresignEndpoint) })
	}
	prefix := loc.prefix
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	publicOrigin := effectivePublicOrigin(loc, cfg.PresignEndpoint, rewriteOrigin)
	return &Store{client: c, signer: s3api.NewPresignClient(signing), bucket: loc.bucket, prefix: prefix,
		public: cfg.PresignEndpoint != "" || rewriteOrigin != "", rewriteOrigin: rewriteOrigin, publicOrigin: publicOrigin}, nil
}

// key is the object name of k in the bucket: every call names its object
// through it.
func (s *Store) key(k string) *string { return aws.String(s.prefix + k) }

// Bucket is the bucket name parsed from the store's blob URL.
func (s *Store) Bucket() string { return s.bucket }

// Prefix is the normalized key prefix (ending with "/" when non-empty) parsed
// from the store's blob URL.
func (s *Store) Prefix() string { return s.prefix }

// Capabilities reports the deployment's declaration of public reachability.
func (s *Store) Capabilities() blob.Caps {
	return blob.Caps{PublicURLReachable: s.public, PublicOrigin: s.publicOrigin}
}
