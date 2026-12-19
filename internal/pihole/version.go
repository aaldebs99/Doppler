package pihole

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Version is a parsed FTL version such as v6.9 or v6.10.1.
type Version struct {
	Major, Minor, Patch int
	Raw                 string
}

// ParseVersion accepts vMAJOR.MINOR and vMAJOR.MINOR.PATCH, with the leading v optional.
func ParseVersion(s string) (Version, error) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(s), "v"), ".")
	if len(parts) < 2 || len(parts) > 3 {
		return Version{}, fmt.Errorf("pihole: unparsable version %q", s)
	}
	var nums [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p != strconv.Itoa(n) {
			return Version{}, fmt.Errorf("pihole: unparsable version %q", s)
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Raw: s}, nil
}

// AtLeast reports whether v is at least major.minor.
func (v Version) AtLeast(major, minor int) bool {
	if v.Major != major {
		return v.Major > major
	}
	return v.Minor >= minor
}

// Version reads the FTL version from the server.
func (c *Client) Version(ctx context.Context) (Version, error) {
	var resp struct {
		Version struct {
			FTL struct {
				Local struct {
					Version string `json:"version"`
				} `json:"local"`
			} `json:"ftl"`
		} `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/info/version", nil, nil, &resp, retryNone); err != nil {
		return Version{}, err
	}
	raw := resp.Version.FTL.Local.Version
	if raw == "" {
		return Version{}, errors.New("pihole: server reported no FTL version")
	}
	return ParseVersion(raw)
}
