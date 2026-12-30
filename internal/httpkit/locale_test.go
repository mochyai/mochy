package httpkit

import "testing"

func TestResolveAcceptLanguage(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"", ""},
		{"   ", ""},
		{"*", ""},
		{"123", ""},
		{"zh", "zh-CN"},
		{"zh-CN", "zh-CN"},
		{"zh_CN", "zh-CN"},
		{"zh-Hans-CN, en-US;q=0.8", "zh-CN"},
		{"zh-TW;q=0.9, en-US;q=0.5", "zh-CN"},
		{"en-US;q=0.1, zh-CN;q=0.9", "zh-CN"},
		{"zh-CN;q=0, en-US;q=1", "en"},
		{"zh-CN;q=0", ""},
		{"zh;q=oops, en;q=0.8", "en"},
		{"zh;q=1.2, en", "en"},
		{"zh;q=, en;q=0.5", "en"},
		{"en;q=0.4, zh;q=0.4", "en"},
		{"zh;q=0.001, en;q=0", "zh-CN"},
		{"en-US, zh-CN;q=0.9", "en"},
		{"fr-FR;q=0.8, zh-CN;q=0.5", "en"},
		{"ja-JP", "en"},
		{"*;q=0.5, zh_HK;q=0.7", "zh-CN"},
	}
	for _, tc := range cases {
		if got := ResolveAcceptLanguage(tc.header); got != tc.want {
			t.Errorf("ResolveAcceptLanguage(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}
