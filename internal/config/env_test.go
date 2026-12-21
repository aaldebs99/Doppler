package config

import "testing"

func TestEnvName(t *testing.T) {
	tests := []struct {
		path []string
		want string
	}{
		{[]string{"sync", "cnames", "onChange"}, "DOPPLER_SYNC_CNAMES_ON_CHANGE"},
		{[]string{"sync", "dnsHosts"}, "DOPPLER_SYNC_DNS_HOSTS"},
		{[]string{"http", "tlsSkipVerify"}, "DOPPLER_HTTP_TLS_SKIP_VERIFY"},
		{[]string{"prune", "allowEmptyPrimary"}, "DOPPLER_PRUNE_ALLOW_EMPTY_PRIMARY"},
		{[]string{"primary", "passwordFile"}, "DOPPLER_PRIMARY_PASSWORD_FILE"},
		{[]string{"replicas", "1", "passwordFile"}, "DOPPLER_REPLICAS_1_PASSWORD_FILE"},
		{[]string{"sync", "adlists", "gravity"}, "DOPPLER_SYNC_ADLISTS_GRAVITY"},
		{[]string{"sync", "clients"}, "DOPPLER_SYNC_CLIENTS"},
		{[]string{"dryRun"}, "DOPPLER_DRY_RUN"},
		{[]string{"httpServer"}, "DOPPLER_HTTP_SERVER"},
		{[]string{"HTTPServer"}, "DOPPLER_HTTP_SERVER"},
	}
	for _, tt := range tests {
		if got := EnvName(tt.path); got != tt.want {
			t.Errorf("EnvName(%v) = %q, want %q", tt.path, got, tt.want)
		}
	}
}
