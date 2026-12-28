package domain

import (
	"errors"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
)

func compatChannel(t *testing.T) *Channel {
	t.Helper()
	c, err := NewChannel("p", alice, "n", "https://h", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSupportedFormatsMatchOldList(t *testing.T) {
	want := []Format{"openai", "openairesponses", "anthropic", "google", "ollama", "newapi", "openrouter"}
	if got := SupportedFormats(); !slices.Equal(got, want) {
		t.Fatalf("SupportedFormats = %v", got)
	}
	for _, f := range want {
		if _, err := ParseStoredFormat(string(f)); err != nil {
			t.Fatalf("%s not storable: %v", f, err)
		}
	}
}

func TestSetFormats(t *testing.T) {
	cases := []struct {
		name    string
		fs      []Format
		err     error
		primary Format
	}{
		{"keeps primary", []Format{FormatAnthropic, FormatOpenAI}, nil, FormatOpenAI},
		{"responses first", []Format{FormatOpenAIResponses, FormatAnthropic}, nil, FormatOpenAIResponses},
		{"responses alone", []Format{FormatOpenAIResponses}, nil, FormatOpenAIResponses},
		{"empty", []Format{}, ErrInvalidFormats, FormatOpenAI},
		{"duplicate", []Format{FormatOpenAI, FormatOpenAI}, ErrInvalidFormats, FormatOpenAI},
		{"unknown", []Format{"soap"}, ErrInvalidFormat, FormatOpenAI},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch := compatChannel(t)
			if err := ch.SetFormats(c.fs); !errors.Is(err, c.err) || ch.Format() != c.primary {
				t.Fatalf("SetFormats = %v, primary %s", err, ch.Format())
			}
		})
	}
}

// A binding calls through the first servable channel format in its subset;
// a subset sharing none falls back to the channel's formats, as the old
// format cascade did.
func TestBindingFormat(t *testing.T) {
	ch := compatChannel(t)
	if err := ch.SetFormats([]Format{FormatOpenAIResponses, FormatAnthropic, FormatOpenAI}); err != nil {
		t.Fatal(err)
	}
	ready := map[Location]Readiness{server: {Ready: true}}
	set := func(fs ...Format) FormatSet {
		s, err := NewFormatSet(fs)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, c := range []struct {
		subset FormatSet
		want   Format
	}{{0, FormatOpenAIResponses}, {set(FormatOpenAI), FormatOpenAI}, {set(FormatOllama), FormatOpenAIResponses},
		{set(FormatAnthropic, FormatOpenAI), FormatAnthropic}, {set(FormatOpenAIResponses, FormatOpenAI), FormatOpenAIResponses}} {
		m := boundModel(t)
		if err := m.Bind(ModelBinding{Channel: "p", Upstream: "u", Formats: c.subset}, alice); err != nil {
			t.Fatal(err)
		}
		r, err := resolveCandidates(m, map[ChannelID]*Channel{"p": ch}, ready, "alice", "")
		if err != nil || r.Candidates[0].Format != c.want {
			t.Fatalf("subset %v: %+v %v", c.subset.Formats(), r.Candidates, err)
		}
	}
}

// Model row 71 in the domain: a cleared key skips the channel; preview
// hops carry the readiness reason app supplied.
func TestHopReasons(t *testing.T) {
	keyless := compatChannel(t)
	if err := keyless.ClearKey(); err != nil || keyless.HasKey() {
		t.Fatalf("ClearKey: %v", err)
	}
	mach := Location{Kind: egressdomain.LocationMachine, Machine: "m1"}
	machine := RestoreChannel(ChannelSnapshot{ID: "q", Scope: alice, Format: FormatOpenAI, Location: mach,
		Cred: sealed, State: StateEnabled})
	chans := map[ChannelID]*Channel{"p": keyless, "q": machine}
	m := boundModel(t, BindingRef{"p", "u"}, BindingRef{"q", "u"})
	ready := map[Location]Readiness{server: {Ready: true}, mach: {Skip: SkipMachineUnavailable}}
	_, err := resolveCandidates(m, chans, ready, "alice", "")
	var nr *NoReadyError
	if !errors.As(err, &nr) {
		t.Fatalf("err = %v", err)
	}
	got := []SkipReason{nr.Hops[0].Reason, nr.Hops[1].Reason}
	if !slices.Equal(got, []SkipReason{SkipNoKey, SkipMachineUnavailable}) || nr.Hops[1].Available {
		t.Fatalf("hops = %+v", nr.Hops)
	}
}
