package pihole

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A redirect is never followed: a 307/308 to another host would re-send the login body (the
// password) and the session header there, and a 301/302 would turn the login POST into a GET.
func TestLogin_RedirectIsRefused(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var target atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				target.Add(1)
				writeJSON(w, 200, `{"session":{"valid":true,"sid":"`+testSID+`"}}`)
			}))
			defer other.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+"/api/auth?token=query-secret", status)
			}))
			defer srv.Close()
			c := newTestClient(t, Options{BaseURL: srv.URL, Password: testPassword, Retries: 2})

			err := c.Login(context.Background())

			if err == nil {
				t.Fatal("want an error for a redirect")
			}
			for _, want := range []string{other.URL + "/api/auth", "set the instance URL to the final location"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
			for _, secret := range []string{"query-secret", testPassword} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q leaks %q", err, secret)
				}
			}
			if n := target.Load(); n != 0 {
				t.Errorf("redirect target received %d request(s), want 0", n)
			}
		})
	}
}

// A redirect with no Location header is still an error, not a success with an empty body.
func TestDo_RedirectWithoutLocation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{BaseURL: srv.URL})
	err := c.do(context.Background(), http.MethodGet, "/groups", nil, nil, nil, retryNone)
	ae := asAPIError(err)
	if ae == nil || ae.Status != http.StatusMovedPermanently || !strings.Contains(err.Error(), "set the instance URL to the final location") {
		t.Fatalf("err = %v, want a 301 APIError with the hint", err)
	}
}

func TestNewHTTPClient_TLS(t *testing.T) {
	for _, skip := range []bool{false, true} {
		tr, ok := newHTTPClient(skip).Transport.(*http.Transport)
		if !ok {
			t.Fatalf("transport is %T, want *http.Transport", newHTTPClient(skip).Transport)
		}
		if tr.TLSClientConfig.InsecureSkipVerify != skip || tr.TLSClientConfig.MinVersion == 0 {
			t.Errorf("skip=%v: TLS config %+v", skip, tr.TLSClientConfig)
		}
		if tr.Proxy == nil {
			t.Errorf("skip=%v: proxy from the environment is not honoured", skip)
		}
	}
}
