package pihole

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in      string
		want    Version
		wantErr bool
	}{
		{in: "v6.9", want: Version{6, 9, 0, "v6.9"}},
		{in: "v6.3.0", want: Version{6, 3, 0, "v6.3.0"}},
		{in: "v6.10.1", want: Version{6, 10, 1, "v6.10.1"}},
		{in: "6.4", want: Version{6, 4, 0, "6.4"}},
		{in: "garbage", wantErr: true},
		{in: "v6", wantErr: true},
		{in: "v6.x", wantErr: true},
		{in: "v6.1.2.3", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseVersion(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseVersion(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && got != tt.want {
			t.Errorf("ParseVersion(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestVersion_AtLeast(t *testing.T) {
	v := Version{Major: 6, Minor: 3}
	for _, tt := range []struct {
		major, minor int
		want         bool
	}{{6, 3, true}, {6, 2, true}, {6, 4, false}, {5, 9, true}, {7, 0, false}} {
		if got := v.AtLeast(tt.major, tt.minor); got != tt.want {
			t.Errorf("AtLeast(%d,%d) = %v, want %v", tt.major, tt.minor, got, tt.want)
		}
	}
}

func TestClient_Version(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/info/version" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"version":{"ftl":{"local":{"version":"v6.9"}}}}`))
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL})
	v, err := c.Version(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Major != 6 || v.Minor != 9 {
		t.Errorf("version = %+v", v)
	}
}

func TestClient_VersionUnparsableKeepsRaw(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":{"ftl":{"local":{"version":"vDev-1a2b3c4"}}}}`))
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL})
	v, err := c.Version(context.Background())
	if !errors.Is(err, ErrUnparsableVersion) {
		t.Fatalf("err = %v, want ErrUnparsableVersion", err)
	}
	if v.Raw != "vDev-1a2b3c4" {
		t.Errorf("Raw = %q, want the server's string", v.Raw)
	}
}
