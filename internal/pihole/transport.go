package pihole

import (
	"crypto/tls"
	"net/http"
)

// newHTTPClient is the client used when Options.HTTPClient is nil: the default transport's
// settings (proxy from the environment, timeouts, keep-alives) with a TLS 1.2 floor, and no
// redirects. A 307/308 to another host would re-send the login body, which holds the password,
// and the X-FTL-SID header there; a 301/302 would turn the login POST into a GET. The 3xx answer
// comes back as it is, and the request code turns it into an error naming the new location.
func newHTTPClient(skipVerify bool) *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if def, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = def.Clone()
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	// User opt-in (tls_skip_verify) for self-signed Pi-holes; off by default.
	cfg.InsecureSkipVerify = skipVerify
	tr.TLSClientConfig = cfg
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
