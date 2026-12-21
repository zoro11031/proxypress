// SPDX-License-Identifier: GPL-3.0-or-later

// Package relay implements cached, singleflight-coalesced upstream HTTP relays
// for MPC Autofill, Scryfall, Moxfield, Archidekt, and EDHREC.
package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"proxypress/internal/cache"
	"proxypress/internal/config"
)

const userAgent = "ProxyPress/1.0"

// Options customizes upstream URLs, HTTP transport, and Scryfall pacing (useful in tests).
type Options struct {
	Transport       http.RoundTripper
	ScryfallBase    string
	ScryfallSVGBase string
	MPCBase         string
	MoxfieldBase    string
	ArchidektBase   string
	EDHRECBase      string
	ScryfallDelay   time.Duration // 0 defaults to 100ms; negative disables delay
}

// Client relays upstream API requests through Cache + Singleflight with no-redirect SSRF protection.
type Client struct {
	httpClient      *http.Client
	cache           *cache.Cache
	scryfallBase    string
	scryfallSVGBase string
	mpcBase         string
	moxfieldBase    string
	archidektBase   string
	edhrecBase      string

	sfMu    sync.Mutex
	sfLast  time.Time
	sfDelay time.Duration
}

// New constructs a Client using default upstream endpoints and 100ms Scryfall spacing.
func New(c *cache.Cache, opts ...Options) *Client {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	delay := 100 * time.Millisecond
	if opt.ScryfallDelay > 0 {
		delay = opt.ScryfallDelay
	} else if opt.ScryfallDelay < 0 {
		delay = 0
	}
	return &Client{
		httpClient: &http.Client{
			Transport: opt.Transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects are not allowed")
			},
		},
		cache:           c,
		scryfallBase:    defaultOr(opt.ScryfallBase, "https://api.scryfall.com"),
		scryfallSVGBase: defaultOr(opt.ScryfallSVGBase, "https://svgs.scryfall.io"),
		mpcBase:         strings.TrimRight(defaultOr(opt.MPCBase, "https://mpcfill.com"), "/") + "/",
		moxfieldBase:    defaultOr(opt.MoxfieldBase, "https://api2.moxfield.com"),
		archidektBase:   defaultOr(opt.ArchidektBase, "https://archidekt.com"),
		edhrecBase:      defaultOr(opt.EDHRECBase, "https://json.edhrec.com"),
		sfDelay:         delay,
	}
}

func defaultOr(v, fallback string) string {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if v != "" {
		return v
	}
	return fallback
}

func (c *Client) waitSFSlot(ctx context.Context) error {
	if c.sfDelay <= 0 {
		return nil
	}
	c.sfMu.Lock()
	defer c.sfMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.sfLast.IsZero() {
		if wait := c.sfDelay - time.Since(c.sfLast); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	c.sfLast = time.Now()
	return nil
}

// ReadUpstream reads at most limit bytes from r, returning an error if exceeded.
func ReadUpstream(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = config.MaxUpstream
	}
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response too large (> %d bytes)", limit)
	}
	return data, nil
}
