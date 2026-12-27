package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/push/domain"
)

func TestParseDeviceID(t *testing.T) {
	for _, good := range []string{"a", "iphone-17-pro_1.2", strings.Repeat("A", 128)} {
		got, err := domain.ParseDeviceID(good)
		if err != nil || string(got) != good {
			t.Errorf("ParseDeviceID(%q) = %q, %v", good, got, err)
		}
	}
	for _, bad := range []string{"", "has space", "bad/slash", "bad:colon", strings.Repeat("a", 129)} {
		if _, err := domain.ParseDeviceID(bad); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("ParseDeviceID(%q) err = %v, want ErrInvalidInput", bad, err)
		}
	}
}

func TestParsePlatformAndEnvironment(t *testing.T) {
	if p, err := domain.ParsePlatform("iOS"); err != nil || p != domain.PlatformIOS {
		t.Fatalf("ParsePlatform(iOS) = %q, %v", p, err)
	}
	if p, err := domain.ParsePlatform("Android"); err != nil || p != domain.PlatformAndroid {
		t.Fatalf("ParsePlatform(Android) = %q, %v", p, err)
	}
	if _, err := domain.ParsePlatform("web"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("ParsePlatform(web) err = %v", err)
	}
	for _, env := range []struct {
		in   string
		want domain.Environment
	}{
		{"sandbox", domain.EnvSandbox},
		{"PRODUCTION", domain.EnvProduction},
	} {
		if got, err := domain.ParseEnvironment(env.in); err != nil || got != env.want {
			t.Errorf("ParseEnvironment(%q) = %q, %v", env.in, got, err)
		}
	}
	if _, err := domain.ParseEnvironment("staging"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("ParseEnvironment(staging) err = %v", err)
	}
}

func TestParseDeviceToken(t *testing.T) {
	upper := strings.Repeat("AB12", 16)
	got, err := domain.ParseDeviceToken(upper)
	if err != nil || string(got) != strings.ToLower(upper) {
		t.Fatalf("ParseDeviceToken = %q, %v", got, err)
	}
	for _, bad := range []string{"", "abcd", strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("g", 64), strings.Repeat("a", 258)} {
		if _, err := domain.ParseDeviceToken(bad); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("ParseDeviceToken(%q) err = %v, want ErrInvalidInput", bad, err)
		}
	}
}

func TestParseDeviceTokenForPlatform(t *testing.T) {
	androidTok := "fcm_App1:APA91bHun4MxP5egoKMwt2KZFBaFUH-1RYqx.v8_Z09"
	got, err := domain.ParseDeviceTokenForPlatform(domain.PlatformAndroid, androidTok)
	if err != nil || string(got) != androidTok {
		t.Fatalf("ParseDeviceTokenForPlatform(android) = %q, %v", got, err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 513), strings.Repeat("a", 31) + " bad"} {
		if _, err := domain.ParseDeviceTokenForPlatform(domain.PlatformAndroid, bad); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("ParseDeviceTokenForPlatform(android, %q) err = %v, want ErrInvalidInput", bad, err)
		}
	}
}

func TestShouldNotifyRun(t *testing.T) {
	cases := []struct {
		name       string
		isSubagent bool
		status     domain.RunOutcome
		wantKind   domain.NotificationKind
		wantOK     bool
	}{
		{"top-level succeeded", false, domain.OutcomeSucceeded, domain.KindRunSucceeded, true},
		{"top-level failed", false, domain.OutcomeFailed, domain.KindRunFailed, true},
		{"top-level cancelled", false, domain.OutcomeCancelled, "", false},
		{"top-level interrupted", false, domain.OutcomeInterrupted, "", false},
		{"subagent succeeded", true, domain.OutcomeSucceeded, "", false},
		{"subagent failed", true, domain.OutcomeFailed, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := domain.ShouldNotifyRun(tc.isSubagent, tc.status)
			if ok != tc.wantOK || kind != tc.wantKind {
				t.Fatalf("ShouldNotifyRun(%v, %q) = (%q, %v), want (%q, %v)",
					tc.isSubagent, tc.status, kind, ok, tc.wantKind, tc.wantOK)
			}
		})
	}
}
