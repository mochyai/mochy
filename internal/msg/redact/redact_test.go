package redact_test

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/msg/redact"
)

// Credentials are redacted wherever they appear: a provider key as a whole,
// to its last character, and a value after a credential-looking name. The
// key fixtures are assembled so the repository holds no key-shaped literal.
func TestSecretsRedactsCommonCredentials(t *testing.T) {
	body := "Ab3dEf6hIj9kLm2nOp5qRs8tUv1wXy4z"
	for _, key := range []string{
		"sk-" + "1234567890abcdefghij",
		"sk-" + "proj-" + body + "_-x",
		"AKIA" + "IOSFODNN7EXAMPLE",
		"ghp_" + "1234567890abcdefghij",
		"github_" + "pat_" + body[:22] + "_" + body,
		"xo" + "xb-" + "1234-5678-" + body,
		"AI" + "za" + body + "a_-", // exactly 35 characters after the prefix
	} {
		if got := redact.Secrets("key " + key + " end"); got != "key [REDACTED_SECRET] end" {
			t.Errorf("%s…: %q", key[:6], got)
		}
	}
	in := strings.Join([]string{
		"Authorization: Bearer " + "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"key=" + "sk-" + "1234567890abcdefghij",
		"aws=" + "AKIA" + "IOSFODNN7EXAMPLE",
		`password="supersecretvalue"`,
		`{"api_key":"jsonsecret123456","token": "jsontoken98765432"}`,
		"gh=" + "ghp_" + "1234567890abcdefghij",
		"plain=hello",
	}, "\n")
	out := redact.Secrets(in)
	for _, leak := range []string{"eyJhbGci", "1234567890abcdefghij", "IOSFODNN7EXAMPLE", "supersecretvalue", "jsonsecret123456", "jsontoken98765432"} {
		if strings.Contains(out, leak) {
			t.Fatalf("leaked %q in %q", leak, out)
		}
	}
	if !strings.Contains(out, `"api_key":"[REDACTED_SECRET]"`) || !strings.Contains(out, `"token": "[REDACTED_SECRET]"`) {
		t.Fatalf("JSON-quoted keys not redacted cleanly: %q", out)
	}
	if !strings.Contains(out, "plain=hello") || !strings.Contains(out, "[REDACTED_SECRET]") {
		t.Fatalf("unexpected redacted output: %q", out)
	}
	if !redact.IsSensitiveKey("api_key") || !redact.IsSensitiveKey("authToken_token") || redact.IsSensitiveKey("session_id") {
		t.Fatal("IsSensitiveKey classification mismatch")
	}
}

func TestTruncatedPreviewRedactsTailPrefixes(t *testing.T) {
	cases := []struct {
		in   string
		leak string
	}{
		{in: "please check " + "sk-" + "Ab3dEf6h", leak: "Ab3dEf6h"},
		{in: "sk-" + "123456789012...", leak: "123456789012"},
		{in: "Authorization: Bearer eyJhbG", leak: "eyJhbG"},
		{in: "Bearer eyJhbGci...", leak: "eyJhbGci"},
		{in: "password=甲乙丙丁", leak: "甲乙丙丁"},
		{in: "password=甲乙丙丁…", leak: "甲乙丙丁"},
		{in: "ghp_123456", leak: "123456"},
	}
	for _, tc := range cases {
		out := redact.TruncatedPreview(tc.in)
		if strings.Contains(out, tc.leak) || !strings.Contains(out, "[REDACTED_SECRET]") {
			t.Fatalf("TruncatedPreview(%q) = %q, leaked %q", tc.in, out, tc.leak)
		}
	}
	for _, benign := range []string{"ordinary preview text", "hello world foo..."} {
		if got := redact.TruncatedPreview(benign); got != benign {
			t.Fatalf("ordinary text %q modified: %q", benign, got)
		}
	}
}

func TestEndsWithPotentialSecret(t *testing.T) {
	longJWT := "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9." + strings.Repeat("aB3dEf6hIj9kLm2n", 12) + "." + strings.Repeat("xY9z", 20)
	veryLongJWT := "eyJhbGciOiJSUzI1NiJ9." + strings.Repeat("aB3dEf6h", 1500)
	longAPIKey := "sk-proj-" + strings.Repeat("Ab3dEf6h", 25)
	for _, yes := range []string{
		"prefix " + "sk-" + "Ab3dEf",
		"prefix " + "sk-",
		"Authorization: Bearer ",
		"Authorization: Bearer " + longJWT,
		"Authorization: Bearer " + veryLongJWT,
		"prefix " + longAPIKey,
		"password=" + strings.Repeat("s", 200),
		"password=甲乙丙丁",
		`password="`,
	} {
		if !redact.EndsWithPotentialSecret(yes) {
			t.Errorf("EndsWithPotentialSecret(len=%d) = false, want true", len(yes))
		}
	}
	for _, no := range []string{
		"",
		"你好世界",
		"hello world",
		"prefix " + "sk-" + "Ab3dEf\n",
		`password="done" trailing`,
		"Authorization: Bearer " + longJWT + " done",
		"Authorization: Bearer " + veryLongJWT + " done",
	} {
		if redact.EndsWithPotentialSecret(no) {
			t.Errorf("EndsWithPotentialSecret(len=%d) = true, want false", len(no))
		}
	}
}

func TestURLTokensRedactsSignedQueryParameters(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		leak string
	}{
		{
			name: "edge hmac token",
			in:   "GET https://oss.example.com/model?token=abc123.sig456&other=1",
			want: "GET https://oss.example.com/model?token=[REDACTED]&other=1",
			leak: "abc123.sig456",
		},
		{
			name: "edge rsa signature",
			in:   "https://cdn.example.com/u/o/1?response-content-type=image%2Fpng&Expires=1700000000&Signature=AbC-123_~&Key-Pair-Id=K123&Hash-Algorithm=SHA256",
			want: "https://cdn.example.com/u/o/1?response-content-type=image%2Fpng&Expires=1700000000&Signature=[REDACTED]&Key-Pair-Id=K123&Hash-Algorithm=SHA256",
			leak: "AbC-123_~",
		},
		{
			name: "presigned object storage signature",
			in:   "https://s3.example.com/bucket/key?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef0123456789&X-Amz-Expires=3600",
			want: "https://s3.example.com/bucket/key?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=[REDACTED]&X-Amz-Expires=3600",
			leak: "deadbeef0123456789",
		},
		{
			name: "lowercase signature first param",
			in:   "https://cdn.example.com/a?signature=lowerVal999",
			want: "https://cdn.example.com/a?signature=[REDACTED]",
			leak: "lowerVal999",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redact.URLTokens(tc.in)
			if got != tc.want {
				t.Fatalf("URLTokens() = %q, want %q", got, tc.want)
			}
			if strings.Contains(got, tc.leak) {
				t.Fatalf("URLTokens() leaked %q in %q", tc.leak, got)
			}
			sec := redact.Secrets(tc.in)
			if strings.Contains(sec, tc.leak) {
				t.Fatalf("Secrets() leaked %q in %q", tc.leak, sec)
			}
		})
	}
}
