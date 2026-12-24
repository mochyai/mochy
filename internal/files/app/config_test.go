package app

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestModelURLConfig(t *testing.T) {
	t.Parallel()
	var cfg Config
	key := kernel.NewSecret("synthetic model attachment key for tests")
	for _, base := range []string{"", "/relative", "http://chat.example", "https://localhost:8080", "https://a.localhost.",
		"https://127.0.0.1", "https://127.1", "https://[::1]", "https://10.1.2.3", "https://[::ffff:127.0.0.1]", "https://chat.local",
		"https://u@chat.example", "https://chat.example?token=anything", "https://chat.example#section"} {
		if _, err := cfg.WithModelURLs(base, key); err == nil {
			t.Errorf("accepted base %q", base)
		}
	}
	if _, err := cfg.WithModelURLs("https://chat.example", kernel.NewSecret("short")); err == nil {
		t.Error("accepted short key")
	}
	if _, err := cfg.WithModelURLs("http://localhost", kernel.Secret{}); err != nil {
		t.Fatalf("disabled configuration: %v", err)
	}
}

func TestModelEdgeConfigValidation(t *testing.T) {
	t.Parallel()
	var cfg Config
	hmacKey := kernel.NewSecret(strings.Repeat("k", 32))

	// Off mode disables edge even when other fields are invalid.
	if got, err := cfg.WithModelEdge(ModelEdgeConfig{Mode: ModelEdgeOff, Origin: "http://localhost"}); err != nil || got.edge.mode != ModelEdgeOff {
		t.Fatalf("disabled edge = (%+v, %v)", got.edge, err)
	}
	if _, err := cfg.WithModelEdge(ModelEdgeConfig{Mode: "unknown", Origin: "https://oss.example.com", KeyID: "k1"}); err == nil {
		t.Error("accepted unknown edge mode")
	}

	// Origin validation matches public HTTPS rules and rejects non-root paths.
	for _, origin := range []string{"", "/rel", "http://oss.example.com", "https://localhost", "https://127.0.0.1", "https://10.0.0.1",
		"https://u@oss.example.com", "https://oss.example.com?x=1", "https://oss.example.com#frag", "https://oss.example.com/subpath"} {
		_, err := cfg.WithModelEdge(ModelEdgeConfig{
			Mode: ModelEdgeHMAC, Origin: origin, Bucket: "b", KeyID: "k1", Secret: hmacKey,
		})
		if err == nil {
			t.Errorf("accepted invalid edge origin %q", origin)
		}
	}

	// KeyID validation.
	for _, kid := range []string{"", "has space", "bad/slash", strings.Repeat("a", 65), "kid\x00"} {
		_, err := cfg.WithModelEdge(ModelEdgeConfig{
			Mode: ModelEdgeHMAC, Origin: "https://oss.example.com", Bucket: "b", KeyID: kid, Secret: hmacKey,
		})
		if err == nil {
			t.Errorf("accepted invalid edge key ID %q", kid)
		}
	}

	// KeyPrefix validation: relative safe prefix ending with '/'.
	for _, prefix := range []string{"../escape/", `a\b/`, "a\x00b/", "/leading/", "no-trailing-slash", "/"} {
		_, err := cfg.WithModelEdge(ModelEdgeConfig{
			Mode: ModelEdgeHMAC, Origin: "https://oss.example.com", Bucket: "b", KeyPrefix: prefix, KeyID: "k1", Secret: hmacKey,
		})
		if err == nil {
			t.Errorf("accepted invalid edge prefix %q", prefix)
		}
	}
	validHMAC, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeHMAC, Origin: "https://OSS.Example.com:8443/", Bucket: "mochy-bucket", KeyPrefix: "prod/sub/", KeyID: "k_1.a-b", Secret: hmacKey,
	})
	if err != nil {
		t.Fatalf("valid HMAC config rejected: %v", err)
	}
	if validHMAC.edge.originBase != "https://OSS.Example.com:8443" || validHMAC.edge.originHost != "oss.example.com:8443" || validHMAC.edge.keyPrefix != "prod/sub/" {
		t.Fatalf("normalized HMAC edge = %+v", validHMAC.edge)
	}

	// HMAC bucket and secret validation.
	for _, bad := range []ModelEdgeConfig{
		{Mode: ModelEdgeHMAC, Origin: "https://oss.example.com", Bucket: "", KeyID: "k1", Secret: hmacKey},
		{Mode: ModelEdgeHMAC, Origin: "https://oss.example.com", Bucket: "a/b", KeyID: "k1", Secret: hmacKey},
		{Mode: ModelEdgeHMAC, Origin: "https://oss.example.com", Bucket: "a\x00b", KeyID: "k1", Secret: hmacKey},
		{Mode: ModelEdgeHMAC, Origin: "https://oss.example.com", Bucket: "b", KeyID: "k1", Secret: kernel.NewSecret("short")},
	} {
		if _, err := cfg.WithModelEdge(bad); err == nil {
			t.Errorf("accepted invalid HMAC config %+v", bad)
		}
	}

	// RSA key format, size, and time bucket validation.
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs1PEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsa2048)})
	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(rsa2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8DER})

	gotPKCS1, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret(string(pkcs1PEM)),
	})
	if err != nil || gotPKCS1.edge.timeBucket != 7*24*time.Hour {
		t.Fatalf("PKCS#1 RSA config = (%v, %v), want default 7d bucket", gotPKCS1.edge.timeBucket, err)
	}
	gotPKCS8, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret(string(pkcs8PEM)), TimeBucket: 2 * time.Hour,
	})
	if err != nil || gotPKCS8.edge.timeBucket != 2*time.Hour {
		t.Fatalf("PKCS#8 RSA config = (%v, %v), want 2h bucket", gotPKCS8.edge.timeBucket, err)
	}

	if _, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret(string(pkcs1PEM)), TimeBucket: time.Hour,
	}); err == nil {
		t.Error("accepted time bucket below 2h")
	}
	if _, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret("not-a-pem"),
	}); err == nil {
		t.Error("accepted non-PEM RSA key")
	}

	rsa1024, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	smallPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsa1024)})
	if _, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret(string(smallPEM)),
	}); err == nil {
		t.Error("accepted 1024-bit RSA key")
	}

	rsa3072, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	bigPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsa3072)})
	if _, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret(string(bigPEM)),
	}); err == nil {
		t.Error("accepted 3072-bit RSA key; want exact 2048-bit requirement")
	}

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	ecPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER})
	if _, err := cfg.WithModelEdge(ModelEdgeConfig{
		Mode: ModelEdgeCloudFrontRSA, Origin: "https://cdn.example.com", KeyID: "K123", Secret: kernel.NewSecret(string(ecPEM)),
	}); err == nil {
		t.Error("accepted non-RSA PKCS#8 key")
	}
}

func TestModelSafeHeaders(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, want string }{
		{"image/png", "image/png"},
		{"IMAGE/JPEG; charset=utf-8", "image/jpeg"},
		{"application/pdf", "application/pdf"},
		{"text/plain; charset=utf-8", "text/plain"},
		{"audio/mpeg", "audio/mpeg"},
		{"audio/x-wav", "audio/x-wav"},
		{"audio/vnd.wave+pcm", "audio/vnd.wave+pcm"},
		{"video/mp4", "video/mp4"},
		{"audio/", "application/octet-stream"},
		{"audio/-bad", "application/octet-stream"},
		{"audio/bad_under", "application/octet-stream"},
		{"video/" + strings.Repeat("a", 65), "application/octet-stream"},
		{"text/html", "application/octet-stream"},
		{"image/svg+xml", "application/octet-stream"},
		{"application/javascript", "application/octet-stream"},
		{"", "application/octet-stream"},
	} {
		if got := ModelContentType(tc.raw); got != tc.want {
			t.Errorf("ModelContentType(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	for _, tc := range []struct{ name, want string }{
		{"shot.png", `attachment; filename="shot.png"`},
		{"../dir/my report (1).pdf", `attachment; filename="my_report__1_.pdf"`},
		{"", "attachment"},
		{"...", "attachment"},
	} {
		if got := ModelContentDisposition(tc.name); got != tc.want {
			t.Errorf("ModelContentDisposition(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNewConfigPolicy(t *testing.T) {
	t.Parallel()
	lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 1, domain.UseEntry: 1}, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	with := func(f func(*ReclaimPolicy)) ReclaimPolicy {
		p := ReclaimPolicy{SignTTL: 5 * time.Minute, SignGetTTL: time.Hour, ReadDeadline: 2 * time.Hour,
			UploadGrace: time.Minute, ReadGrace: 2 * time.Hour}
		f(&p)
		return p
	}
	tests := []struct {
		name string
		p    ReclaimPolicy
		ok   bool
	}{
		{"valid", with(func(*ReclaimPolicy) {}), true},
		{"SignTTL equals PendingTTL", with(func(p *ReclaimPolicy) { p.SignTTL = 10 * time.Minute }), true},
		{"SignTTL over PendingTTL", with(func(p *ReclaimPolicy) { p.SignTTL = 11 * time.Minute }), false},
		{"SignTTL zero", with(func(p *ReclaimPolicy) { p.SignTTL = 0 }), false},
		{"ReadGrace below ReadDeadline", with(func(p *ReclaimPolicy) { p.ReadGrace = time.Hour }), false},
		{"ReadGrace below SignGetTTL", with(func(p *ReclaimPolicy) { p.SignGetTTL = 3 * time.Hour; p.ReadGrace = 2 * time.Hour }), false},
		{"ReadGrace equals max", with(func(p *ReclaimPolicy) { p.SignGetTTL = 2 * time.Hour }), true},
		{"SignGetTTL over blob max", with(func(p *ReclaimPolicy) { p.SignGetTTL = 8 * 24 * time.Hour; p.ReadGrace = 9 * 24 * time.Hour }), false},
		{"ReadDeadline zero", with(func(p *ReclaimPolicy) { p.ReadDeadline = 0 }), false},
		{"UploadGrace negative", with(func(p *ReclaimPolicy) { p.UploadGrace = -1 }), false},
	}
	for _, tt := range tests {
		_, err := NewConfig(lim, domain.GrantTable{}, tt.p)
		if tt.ok && err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		if !tt.ok && !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("%s: err = %v, want ErrInvalidPolicy", tt.name, err)
		}
	}
}

func TestSignTTLWithinBlobMax(t *testing.T) {
	t.Parallel()
	lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 1, domain.UseEntry: 1}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p := testPolicy
	p.SignTTL = 20 * time.Minute
	if _, err := NewConfig(lim, domain.GrantTable{}, p); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("SignTTL over blob.MaxPutTTL: err = %v, want ErrInvalidPolicy", err)
	}
}

// The deployment's storage.presign_expiry is the life of a signed download
// and, up to the 15 minutes a pending upload waits, of a signed upload; a
// replaced object outlives both a signed download and a server-side read;
// storage.max_file_size bounds both uses (old file handler and cloud
// space).
func TestDeploymentConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		size           int64
		expiry         time.Duration
		put, get, read time.Duration
	}{
		{"old defaults", 100 << 20, time.Hour, 15 * time.Minute, time.Hour, time.Hour},
		{"short expiry", 1 << 10, 2 * time.Minute, 2 * time.Minute, 2 * time.Minute, 10 * time.Minute},
		{"week", 5 << 30, 7 * 24 * time.Hour, 15 * time.Minute, 7 * 24 * time.Hour, 7 * 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := DeploymentConfig(tt.size, tt.expiry)
			if err != nil {
				t.Fatal(err)
			}
			if c.limits.MaxSize(domain.UseAttachment) != tt.size || c.limits.MaxSize(domain.UseEntry) != tt.size {
				t.Fatalf("sizes = %d, %d, want %d for both uses", c.limits.MaxSize(domain.UseAttachment),
					c.limits.MaxSize(domain.UseEntry), tt.size)
			}
			p := c.policy
			if c.limits.PendingTTL() != 15*time.Minute || p.SignTTL != tt.put || p.SignGetTTL != tt.get || p.ReadGrace != tt.read ||
				p.ReadDeadline != 10*time.Minute || p.UploadGrace != time.Minute {
				t.Fatalf("pending %v, policy %+v, want put %v get %v read grace %v", c.limits.PendingTTL(), p, tt.put, tt.get, tt.read)
			}
		})
	}
	if _, err := DeploymentConfig(0, time.Hour); err == nil {
		t.Error("a zero file size was accepted")
	}
}
