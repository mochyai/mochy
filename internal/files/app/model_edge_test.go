package app_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

func insertCommittedAttachment(t *testing.T, f *fx, owner kernel.OwnerID, id domain.ObjectID, key, mediaType, name string, data []byte) {
	t.Helper()
	if _, err := f.blobs.Put(f.ctx, key, bytes.NewReader(data), blob.PutOpts{
		ContentType: mediaType,
		Size:        int64(len(data)),
		SHA256:      blob.SHA256(domain.HashOf(data)),
	}); err != nil {
		t.Fatal(err)
	}
	obj := domain.RestoreObject(domain.ObjectSnapshot{
		Owner: owner,
		ID:    id,
		Use:   domain.UseAttachment,
		Declared: domain.Declared{
			Size:      int64(len(data)),
			Hash:      domain.HashOf(data),
			MediaType: mediaType,
			Name:      name,
		},
		State:     domain.Committed,
		ExpiresAt: f.clock.Now().Add(time.Hour),
		Key:       key,
	})
	if err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
		return f.bind.Bind(ctx, tx).Apply(app.Changes{
			Objects: []app.ObjectWrite{{Obj: obj}},
		})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestModelEdgeHMACGoldenVector(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		const (
			origin = "https://oss.example.com"
			kid    = "k1"
			secret = "0123456789abcdef0123456789abcdef"
			bucket = "mochy-bucket"
			owner  = kernel.OwnerID("owner-1")
			id     = domain.ObjectID("0123456789abcdef0123456789")
			key    = "u/owner-1/o/0123456789abcdef0123456789"
			ct     = "image/png"
			name   = "shot.png"
		)
		raw := encodePNGForKeysTest(t, 4, 4)
		insertCommittedAttachment(t, f, owner, id, key, ct, name, raw)

		lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 1 << 20, domain.UseEntry: 1 << 20}, pendingTTL)
		if err != nil {
			t.Fatal(err)
		}
		g, err := domain.NewGrantTable()
		if err != nil {
			t.Fatal(err)
		}
		baseCfg, err := app.NewConfig(lim, g, testPolicy)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := baseCfg.WithModelEdge(app.ModelEdgeConfig{
			Mode:   app.ModelEdgeHMAC,
			Origin: origin,
			Bucket: bucket,
			KeyID:  kid,
			Secret: kernel.NewSecret(secret),
		})
		if err != nil {
			t.Fatal(err)
		}
		counting := &countingGetBlobs{Blobs: f.blobs}
		k := app.NewKeys(f.db, f.bind, counting, false, f.clock, cfg)

		if !k.EdgeModelURLsEnabled() || k.AppModelURLsEnabled() || !k.StableModelURLs() || !k.ModelURLReachable() {
			t.Fatalf("flags = edge:%v app:%v stable:%v reachable:%v",
				k.EdgeModelURLsEnabled(), k.AppModelURLsEnabled(), k.StableModelURLs(), k.ModelURLReachable())
		}

		gotURL, err := k.ModelReadURL(f.ctx, owner, key, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if counting.gets.Load() != 0 {
			t.Fatalf("raw edge ModelReadURL called blob Get %d times, want 0", counting.gets.Load())
		}

		wantPayload := "v1\x00k1\x00oss.example.com\x00mochy-bucket\x00u/owner-1/o/0123456789abcdef0123456789\x00image/png\x00attachment; filename=\"shot.png\""
		wantBody := base64.RawURLEncoding.EncodeToString([]byte(wantPayload))
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte("mochy-edge-model-v1\x00" + wantBody))
		wantSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		wantToken := wantBody + "." + wantSig
		const wantGoldenToken = "djEAazEAb3NzLmV4YW1wbGUuY29tAG1vY2h5LWJ1Y2tldAB1L293bmVyLTEvby8wMTIzNDU2Nzg5YWJjZGVmMDEyMzQ1Njc4OQBpbWFnZS9wbmcAYXR0YWNobWVudDsgZmlsZW5hbWU9InNob3QucG5nIg.-7HJv1ejMFopY7TUnh2G4hrqwvncOIh_JoqdpnqwIKM"
		if wantToken != wantGoldenToken {
			t.Fatalf("computed token %q != pinned golden token %q", wantToken, wantGoldenToken)
		}
		wantURL := origin + "/model?token=" + wantGoldenToken

		if gotURL != wantURL {
			t.Fatalf("golden HMAC URL =\n  got:  %s\n  want: %s", gotURL, wantURL)
		}
		t.Logf("GOLDEN_EDGE_HMAC_TOKEN=%s", wantGoldenToken)
		t.Logf("GOLDEN_EDGE_HMAC_URL=%s", gotURL)

		// Repeating after advancing time produces the exact same immutable URL.
		f.clock.advance(400 * 24 * time.Hour)
		again, err := k.ModelReadURL(f.ctx, owner, key, "", false)
		if err != nil || again != gotURL {
			t.Fatalf("replayed HMAC URL = %q, %v; want %q", again, err, gotURL)
		}
	})
}

func TestModelEdgeRSASigningAndTimeBucketStability(t *testing.T) {
	t.Parallel()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8DER})

	runStore(t, func(t *testing.T, f *fx) {
		const (
			origin = "https://cdn.example.com/"
			kid    = "K2EDGE123"
			prefix = "env/prod/"
			owner  = kernel.OwnerID("owner-1")
			id     = domain.ObjectID("0123456789abcdef0123456789")
			key    = "u/owner-1/o/0123456789abcdef0123456789"
		)
		raw := encodePNGForKeysTest(t, 16, 16)
		insertCommittedAttachment(t, f, owner, id, key, "text/html", "evil report.html", raw)

		cfg, err := f.cfg.WithModelEdge(app.ModelEdgeConfig{
			Mode:       app.ModelEdgeCloudFrontRSA,
			Origin:     origin,
			KeyPrefix:  prefix,
			KeyID:      kid,
			Secret:     kernel.NewSecret(string(pemKey)),
			TimeBucket: 7 * 24 * time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		k := app.NewKeys(f.db, f.bind, f.blobs, false, f.clock, cfg)

		u1, err := k.ModelReadURL(f.ctx, owner, key, "", false)
		if err != nil {
			t.Fatal(err)
		}
		// Advance within the same 7-day bucket: URL stays byte-identical.
		f.clock.advance(2 * time.Hour)
		u2, err := k.ModelReadURL(f.ctx, owner, key, "", false)
		if err != nil || u2 != u1 {
			t.Fatalf("URL drifted within time bucket:\n  u1=%s\n  u2=%s\n  err=%v", u1, u2, err)
		}

		// Verify URL structure and RSA-SHA256 signature against the canned policy.
		parsed, err := url.Parse(u1)
		if err != nil {
			t.Fatal(err)
		}
		if parsed.Scheme != "https" || parsed.Host != "cdn.example.com" || parsed.Path != "/env/prod/"+key {
			t.Fatalf("unexpected RSA URL path: %s", u1)
		}
		q := parsed.Query()
		if q.Get("response-content-type") != "application/octet-stream" {
			t.Fatalf("active HTML was not forced to octet-stream: %q", q.Get("response-content-type"))
		}
		if q.Get("response-content-disposition") != `attachment; filename="evil_report.html"` {
			t.Fatalf("unexpected disposition: %q", q.Get("response-content-disposition"))
		}
		if q.Get("Key-Pair-Id") != kid || q.Get("Hash-Algorithm") != "SHA256" {
			t.Fatalf("missing key-pair-id or hash-algorithm: %v", q)
		}
		expStr := q.Get("Expires")
		exp, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil {
			t.Fatalf("invalid Expires %q: %v", expStr, err)
		}
		if exp <= f.clock.Now().Unix()+86400 {
			t.Fatalf("Expires %d does not leave >= 24h grace past %d", exp, f.clock.Now().Unix())
		}

		// Reconstruct resourceURL and canned policy verbatim and verify RSA signature.
		idx := strings.Index(u1, "&Expires=")
		if idx < 0 {
			t.Fatalf("missing &Expires= in %s", u1)
		}
		resourceURL := u1[:idx]
		policy := `{"Statement":[{"Resource":"` + resourceURL + `","Condition":{"DateLessThan":{"AWS:EpochTime":` + expStr + `}}}]}`
		digest := sha256.Sum256([]byte(policy))

		undoCF := strings.NewReplacer("-", "+", "_", "=", "~", "/")
		sigBytes, err := base64.StdEncoding.DecodeString(undoCF.Replace(q.Get("Signature")))
		if err != nil {
			t.Fatalf("decode signature: %v", err)
		}
		if err := rsa.VerifyPKCS1v15(&priv.PublicKey, crypto.SHA256, digest[:], sigBytes); err != nil {
			t.Fatalf("rsa.VerifyPKCS1v15 failed: %v", err)
		}

		// Advancing past one full bucket rolls to the next quantized expiry.
		f.clock.advance(7 * 24 * time.Hour)
		u3, err := k.ModelReadURL(f.ctx, owner, key, "", false)
		if err != nil || u3 == u1 {
			t.Fatalf("URL did not roll across bucket boundary: err=%v", err)
		}
	})
}

func TestModelEdgeRoutingFallbacksAndCaching(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 40 << 20, domain.UseEntry: 1 << 20}, pendingTTL)
		if err != nil {
			t.Fatal(err)
		}
		g, err := domain.NewGrantTable()
		if err != nil {
			t.Fatal(err)
		}
		baseCfg, err := app.NewConfig(lim, g, testPolicy)
		if err != nil {
			t.Fatal(err)
		}

		edgeCfg := app.ModelEdgeConfig{
			Mode:   app.ModelEdgeHMAC,
			Origin: "https://oss.example.com",
			Bucket: "mochy-bucket",
			KeyID:  "k1",
			Secret: kernel.NewSecret(strings.Repeat("e", 32)),
		}
		cfgEdgeOnly, err := baseCfg.WithModelEdge(edgeCfg)
		if err != nil {
			t.Fatal(err)
		}
		cfgBoth, err := cfgEdgeOnly.WithModelURLs("https://app.example.com", kernel.NewSecret(strings.Repeat("a", 32)))
		if err != nil {
			t.Fatal(err)
		}

		counting := &countingGetBlobs{Blobs: f.blobs}
		kEdgeOnly := app.NewKeys(f.db, f.bind, counting, false, f.clock, cfgEdgeOnly)
		kBoth := app.NewKeys(f.db, f.bind, counting, false, f.clock, cfgBoth)

		// 1. NamedKey is reusable and must NOT be signed on the edge.
		namedMeta, err := kBoth.Upload(f.ctx, app.UploadRequest{
			Actor:     user,
			Kind:      app.UploadImage,
			Dir:       "docs",
			Filename:  "named.png",
			MediaType: "image/png",
			Data:      encodePNGForKeysTest(t, 32, 32),
		})
		if err != nil {
			t.Fatal(err)
		}
		if u, err := kBoth.ModelReadURL(f.ctx, user.Owner, namedMeta.Key, "", false); err != nil || !strings.HasPrefix(u, "https://app.example.com/api/signed/model-attachment?token=") {
			t.Fatalf("NamedKey with both enabled = %q, %v; want AppProxy fallback", u, err)
		}
		if u, err := kEdgeOnly.ModelReadURL(f.ctx, user.Owner, namedMeta.Key, "", false); err == nil || u != "" {
			t.Fatalf("NamedKey with edge-only private store = %q, %v; want error", u, err)
		}
		if st, err := kEdgeOnly.Stat(f.ctx, user.Owner, namedMeta.Key); err != nil || !st.ModelInlineOnly {
			t.Fatalf("Stat(NamedKey) with edge-only private = (%+v, %v); want ModelInlineOnly=true", st, err)
		}

		// 2. Small immutable PNG (<= 2000px): cold fitImage reads blob once, warm reads 0 times, returns edge URL.
		smallKey, err := kBoth.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(encodePNGForKeysTest(t, 64, 64)))
		if err != nil {
			t.Fatal(err)
		}
		if st, err := kEdgeOnly.Stat(f.ctx, user.Owner, smallKey); err != nil || st.ModelInlineOnly {
			t.Fatalf("Stat(immutable) with edge-only = (%+v, %v); want ModelInlineOnly=false", st, err)
		}
		before := counting.gets.Load()
		uRaw, err := kBoth.ModelReadURL(f.ctx, user.Owner, smallKey, "", false)
		if err != nil || !strings.HasPrefix(uRaw, "https://oss.example.com/model?token=") {
			t.Fatalf("raw immutable URL = %q, %v", uRaw, err)
		}
		if counting.gets.Load() != before {
			t.Fatalf("raw edge signing read blob %d times, want 0", counting.gets.Load()-before)
		}

		uFitCold, err := kBoth.ModelReadURL(f.ctx, user.Owner, smallKey, "", true)
		if err != nil || uFitCold != uRaw {
			t.Fatalf("passthrough fitImage URL = %q, %v; want %q", uFitCold, err, uRaw)
		}
		if counting.gets.Load() != before+1 {
			t.Fatalf("cold fitImage read blob %d times, want 1", counting.gets.Load()-before)
		}
		uFitWarm, err := kBoth.ModelReadURL(f.ctx, user.Owner, smallKey, "", true)
		if err != nil || uFitWarm != uRaw {
			t.Fatalf("warm passthrough fitImage URL = %q, %v; want %q", uFitWarm, err, uRaw)
		}
		if counting.gets.Load() != before+1 {
			t.Fatalf("warm fitImage read blob %d times, want 0 extra", counting.gets.Load()-(before+1))
		}

		// 3. Oversized (> 2000px) immutable PNG: cannot passthrough to edge.
		// With AppProxy enabled -> AppProxy fitted grant; edge-only -> error for inline fallback.
		largeKey, err := kBoth.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(encodePNGForKeysTest(t, 2200, 100)))
		if err != nil {
			t.Fatal(err)
		}
		uLargeBoth, err := kBoth.ModelReadURL(f.ctx, user.Owner, largeKey, "", true)
		if err != nil || !strings.HasPrefix(uLargeBoth, "https://app.example.com/api/signed/model-attachment?token=") {
			t.Fatalf("oversized >2000px with AppProxy = %q, %v; want AppProxy fitted grant", uLargeBoth, err)
		}
		if uLargeEdgeOnly, err := kEdgeOnly.ModelReadURL(f.ctx, user.Owner, largeKey, "", true); err == nil || uLargeEdgeOnly != "" {
			t.Fatalf("oversized >2000px edge-only = %q, %v; want error for inline fallback", uLargeEdgeOnly, err)
		}

		// 4. Corrupt image on fitImage=true is rejected directly (never signed on edge or AppProxy).
		corruptKey, err := kBoth.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\ncorrupt")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := kBoth.ModelReadURL(f.ctx, user.Owner, corruptKey, "", true); !errors.Is(err, domain.ErrImageDecode) {
			t.Fatalf("corrupt image fitImage = %v, want ErrImageDecode", err)
		}

		// 5. Missing blob on fitImage=true returns error directly (never falls back to AppProxy).
		missingKey, err := kBoth.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(encodePNGForKeysTest(t, 20, 20)))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.blobs.Delete(f.ctx, missingKey); err != nil {
			t.Fatal(err)
		}
		if _, err := kBoth.ModelReadURL(f.ctx, user.Owner, missingKey, "", true); err == nil {
			t.Fatal("missing blob fitImage with AppProxy succeeded, want error")
		}
		if _, err := kEdgeOnly.ModelReadURL(f.ctx, user.Owner, missingKey, "", true); err == nil {
			t.Fatal("missing blob fitImage edge-only succeeded, want error")
		}

		// 6. Revoked fileID returns ErrObjectDeleted before signing.
		mSmall, err := kBoth.Stat(f.ctx, user.Owner, smallKey)
		if err != nil {
			t.Fatal(err)
		}
		fid := domain.NewFileID()
		if err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			s := f.bind.Bind(ctx, tx)
			if err := s.InsertReferences([]domain.FileReference{{
				RefID:     "ref-1",
				Owner:     user.Owner,
				FileID:    fid,
				ObjectID:  mSmall.ID,
				BranchID:  "b1",
				NodeID:    "n1",
				CreatedAt: f.clock.Now(),
			}}); err != nil {
				return err
			}
			_, err := s.RevokeReferencesByFiles(user.Owner, []domain.FileID{fid}, f.clock.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := kBoth.ModelReadURL(f.ctx, user.Owner, smallKey, fid, false); !errors.Is(err, domain.ErrObjectDeleted) {
			t.Fatalf("revoked fileID = %v, want ErrObjectDeleted", err)
		}

		// 7. Attachment > MaxFitSourceBytes skips fitting and signs directly on edge with 0 blob reads.
		hugeID := domain.NewObjectID()
		hugeKey := domain.ObjectKey(user.Owner, hugeID)
		hugeObj := domain.RestoreObject(domain.ObjectSnapshot{
			Owner: user.Owner,
			ID:    hugeID,
			Use:   domain.UseAttachment,
			Declared: domain.Declared{
				Size:      domain.MaxFitSourceBytes + 1,
				Hash:      domain.HashOf([]byte("huge")),
				MediaType: "image/png",
				Name:      "huge.png",
			},
			State:     domain.Committed,
			ExpiresAt: f.clock.Now().Add(time.Hour),
			Key:       hugeKey,
		})
		if err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			return f.bind.Bind(ctx, tx).Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: hugeObj}}})
		}); err != nil {
			t.Fatal(err)
		}
		beforeHuge := counting.gets.Load()
		uHuge, err := kEdgeOnly.ModelReadURL(f.ctx, user.Owner, hugeKey, "", true)
		if err != nil || !strings.HasPrefix(uHuge, "https://oss.example.com/model?token=") {
			t.Fatalf(">MaxFitSourceBytes fitImage = %q, %v; want edge URL", uHuge, err)
		}
		if counting.gets.Load() != beforeHuge {
			t.Fatalf(">MaxFitSourceBytes fitImage read blob %d times, want 0", counting.gets.Load()-beforeHuge)
		}

		// 8. Reclaiming an immutable ObjectKey and uploading a NamedAttachment in dir="o"
		// with name == oldID steps aside to 5-segment u/<owner>/o/<fresh>/<oldID> and
		// never reuses or edge-signs the old 4-segment ObjectKey.
		oldKey, err := kBoth.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(encodePNGForKeysTest(t, 12, 12)))
		if err != nil {
			t.Fatal(err)
		}
		oldMeta, err := kBoth.Stat(f.ctx, user.Owner, oldKey)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.blobs.Delete(f.ctx, oldKey); err != nil {
			t.Fatal(err)
		}
		if err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			s := f.bind.Bind(ctx, tx)
			_, v, err := s.Object(user.Owner, oldMeta.ID)
			if err != nil {
				return err
			}
			return s.Apply(app.Changes{DropObjects: []app.ObjectRef{{Owner: user.Owner, ID: oldMeta.ID, Expected: v}}})
		}); err != nil {
			t.Fatal(err)
		}
		reusedMeta, err := kBoth.Upload(f.ctx, app.UploadRequest{
			Actor:     user,
			Kind:      app.UploadImage,
			Dir:       "o",
			Filename:  string(oldMeta.ID),
			MediaType: "image/png",
			Data:      encodePNGForKeysTest(t, 12, 12),
		})
		if err != nil {
			t.Fatal(err)
		}
		if reusedMeta.Key == oldKey || domain.IsImmutableObjectKey(user.Owner, reusedMeta.ID, reusedMeta.Key) {
			t.Fatalf("named upload after reclaim reused immutable key %q (old=%q)", reusedMeta.Key, oldKey)
		}
		if u, err := kBoth.ModelReadURL(f.ctx, user.Owner, reusedMeta.Key, "", false); err != nil || !strings.HasPrefix(u, "https://app.example.com/api/signed/model-attachment?token=") {
			t.Fatalf("stepped-aside named key = %q, %v; want AppProxy fallback", u, err)
		}
	})
}

type countingTx struct {
	store.Transactor
	txs atomic.Int64
}

func (c *countingTx) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error {
	c.txs.Add(1)
	return c.Transactor.InTx(ctx, fn, opts...)
}

type countingBlobOps struct {
	app.Blobs
	gets  atomic.Int64
	stats atomic.Int64
}

func (b *countingBlobOps) Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	b.gets.Add(1)
	return b.Blobs.Get(ctx, key, o)
}

func (b *countingBlobOps) Stat(ctx context.Context, key string) (blob.Info, error) {
	b.stats.Add(1)
	return b.Blobs.Stat(ctx, key)
}

func TestModelEdgeCrossInstanceColdWarmCounts(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		const (
			origin = "https://oss.example.com"
			bucket = "mochy-bucket"
			kid    = "k1"
			secret = "0123456789abcdef0123456789abcdef"
		)
		lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 1 << 20, domain.UseEntry: 1 << 20}, pendingTTL)
		if err != nil {
			t.Fatal(err)
		}
		g, err := domain.NewGrantTable()
		if err != nil {
			t.Fatal(err)
		}
		baseCfg, err := app.NewConfig(lim, g, testPolicy)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := baseCfg.WithModelEdge(app.ModelEdgeConfig{
			Mode:   app.ModelEdgeHMAC,
			Origin: origin,
			Bucket: bucket,
			KeyID:  kid,
			Secret: kernel.NewSecret(secret),
		})
		if err != nil {
			t.Fatal(err)
		}
		tx1 := &countingTx{Transactor: f.db}
		tx2 := &countingTx{Transactor: f.db}
		appBlobs1 := &countingBlobOps{Blobs: f.blobs}
		appBlobs2 := &countingBlobOps{Blobs: f.blobs}
		edgeBlobs := &countingBlobOps{Blobs: f.blobs}

		k1 := app.NewKeys(tx1, f.bind, appBlobs1, false, f.clock, cfg)
		k2 := app.NewKeys(tx2, f.bind, appBlobs2, false, f.clock, cfg)

		raw := encodePNGForKeysTest(t, 48, 48)
		key, err := k1.PutImage(f.ctx, user.Owner, "image/png", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		// Reset counters after setup upload.
		tx1.txs.Store(0)
		appBlobs1.gets.Store(0)
		appBlobs1.stats.Store(0)

		simEdgeFetch := func(edgeURL string) {
			t.Helper()
			parsed, err := url.Parse(edgeURL)
			if err != nil {
				t.Fatal(err)
			}
			body, _, ok := strings.Cut(parsed.Query().Get("token"), ".")
			if !ok {
				t.Fatalf("missing edge token in %s", edgeURL)
			}
			dec, err := base64.RawURLEncoding.DecodeString(body)
			if err != nil {
				t.Fatal(err)
			}
			parts := strings.Split(string(dec), "\x00")
			if len(parts) != 7 {
				t.Fatalf("payload parts = %d, want 7", len(parts))
			}
			rc, _, err := edgeBlobs.Get(f.ctx, parts[4], blob.Whole)
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			var buf bytes.Buffer
			if _, err := buf.ReadFrom(rc); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(buf.Bytes(), raw) {
				t.Fatal("simulated edge fetch bytes mismatch")
			}
		}

		// Instance 1, Turn 1 (cold): 1 DB tx, 1 app->blob Get, 0 Stat, 1 edge->blob Get.
		u1Cold, err := k1.ModelReadURL(f.ctx, user.Owner, key, "", true)
		if err != nil {
			t.Fatal(err)
		}
		simEdgeFetch(u1Cold)
		if tx1.txs.Load() != 1 || appBlobs1.gets.Load() != 1 || appBlobs1.stats.Load() != 0 || edgeBlobs.gets.Load() != 1 {
			t.Fatalf("inst1 cold counts = tx:%d appGet:%d appStat:%d edgeGet:%d; want 1,1,0,1",
				tx1.txs.Load(), appBlobs1.gets.Load(), appBlobs1.stats.Load(), edgeBlobs.gets.Load())
		}

		// Instance 1, Turn 2 (warm LRU): +1 DB tx, 0 extra app->blob calls, identical URL.
		u1Warm, err := k1.ModelReadURL(f.ctx, user.Owner, key, "", true)
		if err != nil || u1Warm != u1Cold {
			t.Fatalf("inst1 warm URL = %q, %v; want %q", u1Warm, err, u1Cold)
		}
		if tx1.txs.Load() != 2 || appBlobs1.gets.Load() != 1 || appBlobs1.stats.Load() != 0 {
			t.Fatalf("inst1 warm counts = tx:%d appGet:%d appStat:%d; want 2,1,0",
				tx1.txs.Load(), appBlobs1.gets.Load(), appBlobs1.stats.Load())
		}

		// Instance 2, Turn 1 (cold on peer instance): 1 DB tx, 1 app->blob Get, byte-identical URL.
		u2Cold, err := k2.ModelReadURL(f.ctx, user.Owner, key, "", true)
		if err != nil || u2Cold != u1Cold {
			t.Fatalf("inst2 cold URL = %q, %v; want %q", u2Cold, err, u1Cold)
		}
		simEdgeFetch(u2Cold)
		if tx2.txs.Load() != 1 || appBlobs2.gets.Load() != 1 || appBlobs2.stats.Load() != 0 || edgeBlobs.gets.Load() != 2 {
			t.Fatalf("inst2 cold counts = tx:%d appGet:%d appStat:%d edgeGet:%d; want 1,1,0,2",
				tx2.txs.Load(), appBlobs2.gets.Load(), appBlobs2.stats.Load(), edgeBlobs.gets.Load())
		}

		// Instance 2, Turn 2 (warm LRU on peer instance): +1 DB tx, 0 extra app->blob calls, identical URL.
		u2Warm, err := k2.ModelReadURL(f.ctx, user.Owner, key, "", true)
		if err != nil || u2Warm != u1Cold {
			t.Fatalf("inst2 warm URL = %q, %v; want %q", u2Warm, err, u1Cold)
		}
		if tx2.txs.Load() != 2 || appBlobs2.gets.Load() != 1 || appBlobs2.stats.Load() != 0 {
			t.Fatalf("inst2 warm counts = tx:%d appGet:%d appStat:%d; want 2,1,0",
				tx2.txs.Load(), appBlobs2.gets.Load(), appBlobs2.stats.Load())
		}
	})
}
