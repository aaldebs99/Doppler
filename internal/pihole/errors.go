// Package pihole is a stdlib HTTP client for the Pi-hole v6 REST API.
package pihole

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// APIError is any non-2xx answer from Pi-hole.
type APIError struct {
	Method  string
	Path    string
	Status  int
	Key     string
	Message string
	Hint    string
}

// Error describes the failure without ever including request bodies or credentials.
func (e *APIError) Error() string {
	detail := e.Message
	if detail == "" {
		detail = e.Key
	}
	if e.Hint != "" {
		if detail != "" {
			detail += " ("
			detail += e.Hint + ")"
		} else {
			detail = e.Hint
		}
	}
	if detail == "" {
		detail = http.StatusText(e.Status)
	}
	return fmt.Sprintf("pihole: %s %s: status %d: %s", e.Method, e.Path, e.Status, detail)
}

func asAPIError(err error) *APIError {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}

// IsAlreadyPresent reports a duplicate-item answer. Pi-hole words it two ways: the database
// hint "The item is already present" (groups, domains) and the message "Item already present"
// (config array items).
func IsAlreadyPresent(err error) bool {
	ae := asAPIError(err)
	if ae == nil || ae.Status != http.StatusBadRequest {
		return false
	}
	return ae.Hint == "The item is already present" || ae.Message == "Item already present"
}

// IsNotFound reports a 404.
func IsNotFound(err error) bool {
	ae := asAPIError(err)
	return ae != nil && ae.Status == http.StatusNotFound
}

// IsUnauthorized reports a 401: the session is missing, expired or was dropped.
func IsUnauthorized(err error) bool {
	ae := asAPIError(err)
	return ae != nil && ae.Status == http.StatusUnauthorized
}

// IsForbidden reports a 403.
func IsForbidden(err error) bool {
	ae := asAPIError(err)
	return ae != nil && ae.Status == http.StatusForbidden
}

// IsEnvPinned reports an attempt to change a config item that is set via environment variables.
func IsEnvPinned(err error) bool {
	ae := asAPIError(err)
	return ae != nil && ae.Status == http.StatusBadRequest &&
		strings.Contains(ae.Message, "set via environment variables")
}

// IsDefinitive reports a refusal: a 4xx answer, which proves the server did not apply the
// request. Any other failure (a network error, a timeout, a 5xx once the retries ran out) leaves
// the outcome unknown, because the server may have applied the request before the answer was lost.
func IsDefinitive(err error) bool {
	ae := asAPIError(err)
	return ae != nil && ae.Status >= 400 && ae.Status < 500
}
