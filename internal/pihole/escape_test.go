package pihole

import "testing"

func TestEscapeItem(t *testing.T) {
	tests := []struct{ in, want string }{
		{`(\.|^)ads/x\.com$`, `%28%5C.%7C%5E%29ads%2Fx%5C.com%24`},
		{"10.0.0.5 nas.lan", "10.0.0.5%20nas.lan"},
		{"a.lan,b.lan", "a.lan%2Cb.lan"},
		{"AZaz09-._~", "AZaz09-._~"},
		{"bücher.de", "b%C3%BCcher.de"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := escapeItem(tt.in); got != tt.want {
			t.Errorf("escapeItem(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
