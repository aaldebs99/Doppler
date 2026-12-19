package syncer_test

import (
	"testing"

	"github.com/aaldebs99/doppler/internal/syncer"
)

func TestHostKey(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, raw, want string }{
		{"canonical", "10.0.0.5 nas.lan", "10.0.0.5 nas.lan"},
		{"double space", "10.0.0.5  nas.lan", "10.0.0.5 nas.lan"},
		{"tabs and edges", "\t10.0.0.5\t nas.lan  \n", "10.0.0.5 nas.lan"},
		{"case", "10.0.0.5 NAS.Lan", "10.0.0.5 nas.lan"},
		{"several names", "10.0.0.5   NAS.lan  nas", "10.0.0.5 nas.lan nas"},
		{"ipv6 hex", "FD00::1 Router.LAN", "fd00::1 router.lan"},
		{"empty", "", ""},
		{"blank", " \t ", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := syncer.HostKey(tt.raw); got != tt.want {
				t.Errorf("HostKey(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestCNAMEKey(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, raw, want string }{
		{"canonical", "www.lan,nas.lan", "www.lan,nas.lan"},
		{"space after comma", "www.lan, nas.lan", "www.lan,nas.lan"},
		{"spaces everywhere", "  www.lan ,  nas.lan  ", "www.lan,nas.lan"},
		{"case", "WWW.lan,Nas.LAN", "www.lan,nas.lan"},
		{"ttl kept", "www.lan, nas.lan, 300", "www.lan,nas.lan,300"},
		{"ttl case and space", "WWW.lan ,nas.lan , 300 ", "www.lan,nas.lan,300"},
		{"empty", "", ""},
		{"blank", "   ", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := syncer.CNAMEKey(tt.raw); got != tt.want {
				t.Errorf("CNAMEKey(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestCNAMEKey_TTLIsDistinct(t *testing.T) {
	t.Parallel()
	if a, b := syncer.CNAMEKey("a,b,300"), syncer.CNAMEKey("a,b"); a == b {
		t.Errorf("CNAMEKey(%q) == CNAMEKey(%q) == %q; a TTL must keep entries distinct", "a,b,300", "a,b", a)
	}
}
