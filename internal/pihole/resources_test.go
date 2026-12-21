package pihole

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type seen struct {
	method, path, query, body string
}

// resourceClient returns a client against a fake answering every request with status and body,
// recording the last request.
func resourceClient(t *testing.T, status int, body string) (*Client, *seen) {
	t.Helper()
	got := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = seen{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(b)}
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, body)
	}))
	t.Cleanup(srv.Close)
	return newTestClient(t, Options{BaseURL: srv.URL}), got
}

func expect(t *testing.T, got *seen, method, path, query, body string) {
	t.Helper()
	if got.method != method || got.path != path || got.query != query {
		t.Errorf("request = %s %s ?%s, want %s %s ?%s", got.method, got.path, got.query, method, path, query)
	}
	if body == "" {
		if got.body != "" {
			t.Errorf("body = %s, want none", got.body)
		}
		return
	}
	var a, b any
	if err := json.Unmarshal([]byte(got.body), &a); err != nil {
		t.Fatalf("body %q: %v", got.body, err)
	}
	_ = json.Unmarshal([]byte(body), &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("body = %s, want %s", got.body, body)
	}
}

func TestGroups_List(t *testing.T) {
	c, got := resourceClient(t, 200, `{"groups":[{"id":0,"name":"Default","comment":"The default group","enabled":true},{"id":1,"name":"kids","comment":null,"enabled":false}]}`)
	gs, err := c.Groups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, got, "GET", "/api/groups", "", "")
	want := []Group{{0, "Default", "The default group", true}, {1, "kids", "", false}}
	if !reflect.DeepEqual(gs, want) {
		t.Errorf("groups = %+v", gs)
	}
}

func TestGroups_AddUpdateDelete(t *testing.T) {
	ctx := context.Background()
	c, got := resourceClient(t, 201, `{"groups":[],"processed":{"errors":[],"success":[{"item":"a b"}]}}`)
	if err := c.AddGroup(ctx, GroupInput{Name: "a b", Comment: "c", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "POST", "/api/groups", "", `{"name":"a b","comment":"c","enabled":true}`)

	if err := c.UpdateGroup(ctx, "a b/x", GroupInput{Name: "a b/x", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "PUT", "/api/groups/a%20b%2Fx", "", `{"name":"a b/x","comment":"","enabled":false}`)

	c, got = resourceClient(t, 204, "")
	if err := c.DeleteGroup(ctx, "a b"); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "DELETE", "/api/groups/a%20b", "", "")
}

func TestGroups_AddDuplicateIsAlreadyPresent(t *testing.T) {
	c, _ := resourceClient(t, 400, `{"error":{"key":"database_error","message":"Failed","hint":"The item is already present"}}`)
	err := c.AddGroup(context.Background(), GroupInput{Name: "x"})
	if !IsAlreadyPresent(err) {
		t.Errorf("err = %v", err)
	}
}

func TestDomains_List(t *testing.T) {
	c, got := resourceClient(t, 200, `{"domains":[{"id":1,"domain":"ads.example","unicode":"ads.example","type":"deny","kind":"exact","comment":null,"groups":[0,2],"enabled":true},{"id":2,"domain":"(\\.|^)ads\\.com$","unicode":"x","type":"allow","kind":"regex","comment":"r","groups":[0],"enabled":false}]}`)
	ds, err := c.Domains(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, got, "GET", "/api/domains", "", "")
	want := []Domain{
		{1, "ads.example", ListDeny, MatchExact, "", []int{0, 2}, true},
		{2, `(\.|^)ads\.com$`, ListAllow, MatchRegex, "r", []int{0}, false},
	}
	if !reflect.DeepEqual(ds, want) {
		t.Errorf("domains = %+v", ds)
	}
}

func TestDomains_AddUpdateDeleteEscapesRegex(t *testing.T) {
	ctx := context.Background()
	const re = `(\.|^)ads/x\.com$`
	const esc = "%28%5C.%7C%5E%29ads%2Fx%5C.com%24"
	d := DomainInput{Domain: re, Type: ListDeny, Kind: MatchRegex, Comment: "c", Groups: []int{0, 3}, Enabled: true}

	c, got := resourceClient(t, 201, `{"processed":{"errors":[],"success":[]}}`)
	if err := c.AddDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "POST", "/api/domains/deny/regex", "", `{"domain":"(\\.|^)ads/x\\.com$","comment":"c","groups":[0,3],"enabled":true}`)

	if err := c.UpdateDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "PUT", "/api/domains/deny/regex/"+esc, "", `{"type":"deny","kind":"regex","comment":"c","groups":[0,3],"enabled":true}`)

	c, got = resourceClient(t, 204, "")
	if err := c.DeleteDomain(ctx, ListDeny, MatchRegex, re); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "DELETE", "/api/domains/deny/regex/"+esc, "", "")
}

func TestDomains_EmptyGroupsSerializeAsArray(t *testing.T) {
	ctx := context.Background()
	c, got := resourceClient(t, 201, `{}`)
	d := DomainInput{Domain: "a.example", Type: ListAllow, Kind: MatchExact}
	if err := c.AddDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.body, `"groups":[]`) {
		t.Errorf("add body = %s", got.body)
	}
	if err := c.UpdateDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.body, `"groups":[]`) {
		t.Errorf("update body = %s", got.body)
	}
}

func TestWrite_ProcessedErrorsOn2xxIsAPIError(t *testing.T) {
	c, _ := resourceClient(t, 201, `{"processed":{"errors":[{"item":"x","error":"UNIQUE constraint failed"}],"success":[]}}`)
	err := c.AddGroup(context.Background(), GroupInput{Name: "x"})
	ae := asAPIError(err)
	if ae == nil || ae.Status != 201 || ae.Message != "UNIQUE constraint failed" {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigArray_ReadsValuesAndEnvFlag(t *testing.T) {
	ctx := context.Background()
	c, got := resourceClient(t, 200, `{"config":{"dns":{"hosts":{"value":["1.2.3.4 a.lan","5.6.7.8 b.lan"],"flags":{"restart_dnsmasq":false,"env_var":true}}}},"took":0.1}`)
	a, err := c.ConfigArray(ctx, PathDNSHosts)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, got, "GET", "/api/config/dns/hosts", "detailed=true", "")
	if !reflect.DeepEqual(a, ConfigArray{Values: []string{"1.2.3.4 a.lan", "5.6.7.8 b.lan"}, EnvVar: true}) {
		t.Errorf("a = %+v", a)
	}

	c, got = resourceClient(t, 200, `{"config":{"dns":{"cnameRecords":{"value":[],"flags":{"restart_dnsmasq":true,"env_var":false}}}}}`)
	a, err = c.ConfigArray(ctx, PathCNAMERecords)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, got, "GET", "/api/config/dns/cnameRecords", "detailed=true", "")
	if a.EnvVar || a.Values == nil || len(a.Values) != 0 {
		t.Errorf("a = %+v", a)
	}
}

func TestConfigArray_UnexpectedShape(t *testing.T) {
	wrap := func(node string) string { return `{"config":{"dns":{"hosts":` + node + `}}}` }
	cases := []struct {
		name, body string
		wantErr    bool
	}{
		{"missing parent", `{"config":{"dns":{}}}`, true},
		{"missing value", wrap(`{"flags":{"env_var":false}}`), true},
		{"null value", wrap(`{"value":null,"flags":{"env_var":false}}`), true},
		{"missing flags", wrap(`{"value":[]}`), true},
		{"flags without env_var", wrap(`{"value":[],"flags":{"restart_dnsmasq":false}}`), true},
		{"empty value ok", wrap(`{"value":[],"flags":{"env_var":false}}`), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := resourceClient(t, 200, tc.body)
			a, err := c.ConfigArray(context.Background(), PathDNSHosts)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && (a.Values == nil || len(a.Values) != 0) {
				t.Errorf("a = %+v", a)
			}
		})
	}
}

func TestConfigReadOnly_MissingKey(t *testing.T) {
	for _, body := range []string{`{"config":{"misc":{}}}`, `{"config":{"misc":{"readOnly":null}}}`} {
		c, _ := resourceClient(t, 200, body)
		if _, err := c.ConfigReadOnly(context.Background()); err == nil {
			t.Errorf("body %s: want error", body)
		}
	}
}

func TestConfigItem_RestartQuery(t *testing.T) {
	ctx := context.Background()
	c, got := resourceClient(t, 201, `{"took":0.1}`)
	if err := c.AddConfigItem(ctx, PathDNSHosts, "1.2.3.4 a b.lan", false); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "PUT", "/api/config/dns/hosts/1.2.3.4%20a%20b.lan", "restart=false", "")
	if err := c.AddConfigItem(ctx, PathCNAMERecords, "a.lan,b.lan", true); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "PUT", "/api/config/dns/cnameRecords/a.lan%2Cb.lan", "restart=true", "")

	c, got = resourceClient(t, 204, "")
	if err := c.DeleteConfigItem(ctx, PathCNAMERecords, "a.lan,b.lan", true); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "DELETE", "/api/config/dns/cnameRecords/a.lan%2Cb.lan", "restart=true", "")
	if err := c.DeleteConfigItem(ctx, PathDNSHosts, "x", false); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "DELETE", "/api/config/dns/hosts/x", "restart=false", "")
}

func TestConfigItem_EnvPinnedAndDuplicate(t *testing.T) {
	c, _ := resourceClient(t, 400, `{"error":{"key":"bad_request","message":"Config items set via environment variables cannot be changed via the API"}}`)
	if err := c.AddConfigItem(context.Background(), PathDNSHosts, "x", false); !IsEnvPinned(err) {
		t.Errorf("err = %v", err)
	}
	c, _ = resourceClient(t, 400, `{"error":{"key":"bad_request","message":"Item already present"}}`)
	if err := c.AddConfigItem(context.Background(), PathDNSHosts, "x", false); !IsAlreadyPresent(err) {
		t.Errorf("err = %v", err)
	}
}

func TestConfigReadOnly(t *testing.T) {
	c, got := resourceClient(t, 200, `{"config":{"misc":{"readOnly":true}}}`)
	ro, err := c.ConfigReadOnly(context.Background())
	if err != nil || !ro {
		t.Fatalf("ro = %v err = %v", ro, err)
	}
	expect(t, got, "GET", "/api/config/misc/readOnly", "", "")
}

func TestAdListsAndClients(t *testing.T) {
	ctx := context.Background()
	c, got := resourceClient(t, 200, `{"lists":[{"address":"https://x.example/l.txt","id":1,"groups":[0,1]}]}`)
	ls, err := c.AdLists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, got, "GET", "/api/lists", "", "")
	if !reflect.DeepEqual(ls, []AdList{{Address: "https://x.example/l.txt", Groups: []int{0, 1}}}) {
		t.Errorf("ls = %+v", ls)
	}
	c, got = resourceClient(t, 200, `{"clients":[{"client":"10.0.0.0/24","id":1,"groups":[2]}]}`)
	cs, err := c.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, got, "GET", "/api/clients", "", "")
	if !reflect.DeepEqual(cs, []ClientEntry{{Client: "10.0.0.0/24", Groups: []int{2}}}) {
		t.Errorf("cs = %+v", cs)
	}
}

func TestRestartDNS(t *testing.T) {
	c, got := resourceClient(t, 200, `{"status":"restarting"}`)
	if err := c.RestartDNS(context.Background()); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "POST", "/api/action/restartdns", "", "")
	c, _ = resourceClient(t, 403, `{"error":{"key":"forbidden","message":"Forbidden"}}`)
	if err := c.RestartDNS(context.Background()); !IsForbidden(err) {
		t.Errorf("err = %v", err)
	}
}

func TestSessions(t *testing.T) {
	c, got := resourceClient(t, 200, `{"sessions":[{"id":0},{"id":1}]}`)
	n, err := c.Sessions(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("n = %d err = %v", n, err)
	}
	expect(t, got, "GET", "/api/auth/sessions", "", "")
}

func TestNullCommentDecodesEmpty(t *testing.T) {
	c, _ := resourceClient(t, 200, `{"groups":[{"id":3,"name":"n","comment":null,"enabled":true}]}`)
	gs, err := c.Groups(context.Background())
	if err != nil || gs[0].Comment != "" {
		t.Fatalf("gs = %+v err = %v", gs, err)
	}
}

// restartdns is never retried: when the answer is lost the restart may already be under way, and a
// second request would restart FTL a second time.
func TestRestartDNS_NeverRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 3})
	if err := c.RestartDNS(context.Background()); err == nil {
		t.Fatal("want an error for a reset connection")
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("restartdns requests = %d, want exactly 1", n)
	}
}
