package pihole

import (
	"errors"
	"net/url"
	"strings"
)

// RedactAddress is an adlist address as logs, errors and reports show it: user info becomes ***
// and a query string …, because either may carry a token. An @ counts as user info only before
// the end of the host. Only display uses it; Pi-hole always gets, and Doppler compares, the exact
// address.
func RedactAddress(addr string) string {
	if i := strings.IndexByte(addr, '?'); i >= 0 {
		addr = addr[:i] + "?…"
	}
	scheme, rest := "", addr
	if i := strings.Index(addr, "://"); i >= 0 {
		scheme, rest = addr[:i+len("://")], addr[i+len("://"):]
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		return scheme + "***" + rest[at:]
	}
	return addr
}

// shownPath is target's escaped path as errors and logs show it, with the adlist address of a
// /lists/{address} path redacted (see RedactAddress).
func shownPath(target *url.URL) string {
	path := target.EscapedPath()
	i := strings.LastIndexByte(path, '/')
	if i < 0 || !strings.HasSuffix(path[:i], "/api/lists") {
		return path
	}
	addr, err := url.PathUnescape(path[i+1:])
	if err != nil {
		return path[:i+1] + "…"
	}
	return path[:i+1] + escapeItem(RedactAddress(addr))
}

// shownTransportError is a transport error with the request URL it quotes shown as shownPath
// shows the path.
func shownTransportError(err error, target *url.URL) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		ue.URL = strings.Replace(ue.URL, target.EscapedPath(), shownPath(target), 1)
	}
	return err
}
