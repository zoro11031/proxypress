// SPDX-License-Identifier: GPL-3.0-or-later

package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"proxypress/internal/config"
)

var allowedMPCPaths = map[string]bool{
	"2/editorSearch/": true,
	"2/cards/":        true,
	"2/sources/":      true,
	"2/cardbacks/":    true,
	"2/languages/":    true,
	"2/DFCPairs/":     true,
}

type mpcResult struct {
	status int
	data   []byte
}

// IsAllowedMPCPath reports whether pathWithQuery targets an allowed mpcfill.com endpoint.
func IsAllowedMPCPath(pathWithQuery string) bool {
	route := strings.SplitN(pathWithQuery, "?", 2)[0]
	return allowedMPCPaths[route]
}

// MPC relays GET/POST requests to allowed mpcfill.com endpoints with caching and singleflight.
func (c *Client) MPC(ctx context.Context, method, pathWithQuery string, body []byte) (int, []byte, error) {
	if !IsAllowedMPCPath(pathWithQuery) {
		return http.StatusNotFound, []byte(`{"name":"Not found","message":"Endpoint not relayed"}`), nil
	}

	sum := sha256.Sum256(body)
	key := "mpc:" + method + ":" + pathWithQuery + ":" + hex.EncodeToString(sum[:])

	if hit, ok := c.cache.GetString(key, config.MPCTTL); ok {
		return http.StatusOK, []byte(hit), nil
	}

	val, err := c.cache.Do(key, func() (any, error) {
		if hit, ok := c.cache.GetString(key, config.MPCTTL); ok {
			return mpcResult{status: http.StatusOK, data: []byte(hit)}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()

		var bodyReader *bytes.Reader
		if body != nil {
			bodyReader = bytes.NewReader(body)
		} else {
			bodyReader = bytes.NewReader(nil)
		}
		var req *http.Request
		var err error
		if method == http.MethodPost {
			req, err = http.NewRequestWithContext(reqCtx, method, c.mpcBase+pathWithQuery, bodyReader)
		} else {
			req, err = http.NewRequestWithContext(reqCtx, method, c.mpcBase+pathWithQuery, nil)
		}
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 400 {
			errBody, _ := ReadUpstream(resp.Body, 64*1024)
			if !json.Valid(errBody) {
				errBody, _ = json.Marshal(map[string]string{
					"name":    "Relay error",
					"message": fmt.Sprintf("mpcfill.com returned HTTP %d", resp.StatusCode),
				})
			}
			return mpcResult{status: resp.StatusCode, data: errBody}, nil
		}

		data, err := ReadUpstream(resp.Body, config.MaxUpstream)
		if err != nil {
			return mpcResult{
				status: http.StatusBadGateway,
				data:   []byte(`{"name":"Relay error","message":"Response too large"}`),
			}, nil
		}
		if resp.StatusCode == http.StatusOK {
			c.cache.PutString(key, string(data))
		}
		return mpcResult{status: resp.StatusCode, data: data}, nil
	})
	if err != nil {
		return http.StatusBadGateway, []byte(`{"name":"Relay error","message":"Could not reach mpcfill.com"}`), nil
	}
	res := val.(mpcResult)
	return res.status, res.data, nil
}
