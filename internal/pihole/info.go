package pihole

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// FTLUptime reads how long FTL has been running. An in-place restart (restartdns, or a config
// write with ?restart=true) keeps the PID but resets the uptime, so it tells whether FTL restarted
// since a given moment.
func (c *Client) FTLUptime(ctx context.Context) (time.Duration, error) {
	var resp struct {
		FTL *struct {
			// Uptime is in milliseconds, with a fraction.
			Uptime *float64 `json:"uptime"`
		} `json:"ftl"`
	}
	if err := c.do(ctx, http.MethodGet, "/info/ftl", nil, nil, &resp, retryNone); err != nil {
		return 0, err
	}
	if resp.FTL == nil || resp.FTL.Uptime == nil {
		return 0, errors.New("pihole: GET /info/ftl: unexpected response: missing ftl.uptime")
	}
	if *resp.FTL.Uptime < 0 {
		return 0, errors.New("pihole: GET /info/ftl: unexpected response: negative ftl.uptime")
	}
	return time.Duration(*resp.FTL.Uptime * float64(time.Millisecond)), nil
}
