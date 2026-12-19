package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakePihole is a minimal empty Pi-hole v6: auth works, every read returns an empty or default
// answer, and failing makes everything except auth answer 500.
type fakePihole struct {
	*httptest.Server
	failing atomic.Bool
}

func newFakePihole(t *testing.T) *fakePihole {
	t.Helper()
	f := &fakePihole{}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakePihole) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	path := strings.TrimPrefix(r.URL.Path, "/api")
	if path == "/auth" {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"session":{"valid":true,"sid":"sid","validity":1800}}`))
		return
	}
	if f.failing.Load() {
		http.Error(w, `{"error":{"key":"boom"}}`, http.StatusInternalServerError)
		return
	}
	bodies := map[string]string{
		"/info/version":            `{"version":{"ftl":{"local":{"version":"v6.9"}}}}`,
		"/info/ftl":                `{"ftl":{"uptime":1000.0}}`,
		"/groups":                  `{"groups":[{"id":0,"name":"Default","comment":null,"enabled":true}]}`,
		"/domains":                 `{"domains":[]}`,
		"/config/dns/hosts":        `{"config":{"dns":{"hosts":{"value":[],"flags":{"restart_dnsmasq":false,"env_var":false}}}}}`,
		"/config/dns/cnameRecords": `{"config":{"dns":{"cnameRecords":{"value":[],"flags":{"restart_dnsmasq":true,"env_var":false}}}}}`,
		"/config/misc/readOnly":    `{"config":{"misc":{"readOnly":false}}}`,
		"/lists":                   `{"lists":[]}`,
		"/clients":                 `{"clients":[]}`,
	}
	body, ok := bodies[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}
