// SPDX-License-Identifier: GPL-3.0-or-later

package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"proxypress/internal/auth"
	"proxypress/internal/config"
)

const (
	upscalerTimeout   = 30 * time.Second
	maxEnhancedBytes  = 40 * 1024 * 1024
	upscalerDownReply = "The upscaler is not available. Try again."
)

var (
	enhanceJobRe = regexp.MustCompile(`^/enhance/([a-f0-9]{64})$`)
	enhanceDPIRe = regexp.MustCompile(`^[0-9]{2,4}$`)
	enhanceModes = map[string]bool{"all": true, "text": true}
)

// handleEnhance passes card images to the optional upscaler service. A card can
// take minutes, so the page queues an image and then asks for the result.
//
//	GET  /enhance                  whether an upscaler is running, and its
//	                               average seconds per image in each mode
//	POST /enhance?dpi=N&mode=M     queue an image; mode is all or text
//	GET  /enhance/<id>             the finished JPEG, or 202 while it is being made
func (h *Handler) handleEnhance(w http.ResponseWriter, r *http.Request, route string) {
	if r.Method == http.MethodPost {
		dpi, mode := r.URL.Query().Get("dpi"), r.URL.Query().Get("mode")
		if h.cfg.UpscalerURL == "" || route != "/enhance" || !enhanceDPIRe.MatchString(dpi) || !enhanceModes[mode] {
			h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Not found"})
			return
		}
		if !auth.SameOrigin(r) {
			h.sendJSON(w, r, http.StatusForbidden, map[string]string{"message": "Cross-origin request rejected"})
			return
		}
		body, berr := readBody(w, r, h.cfg, config.MaxUpstream, "Artwork must be 20 MB or smaller.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		h.relayUpscaler(w, r, http.MethodPost, "/jobs?dpi="+dpi+"&mode="+mode, body)
		return
	}
	if route == "/enhance" {
		var reply struct {
			Available bool               `json:"available"`
			Seconds   map[string]float64 `json:"seconds,omitempty"`
		}
		if h.cfg.UpscalerURL != "" {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			status, _, data, err := h.callUpscaler(ctx, http.MethodGet, "/healthz", nil)
			reply.Available = err == nil && status == http.StatusOK
			if reply.Available {
				_ = json.Unmarshal(data, &reply) // Without times, the page uses its own.
				reply.Available = true
			}
		}
		h.sendJSON(w, r, http.StatusOK, reply)
		return
	}
	m := enhanceJobRe.FindStringSubmatch(route)
	if m == nil || h.cfg.UpscalerURL == "" {
		h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Not found"})
		return
	}
	h.relayUpscaler(w, r, http.MethodGet, "/jobs/"+m[1], nil)
}

func (h *Handler) relayUpscaler(w http.ResponseWriter, r *http.Request, method, path string, body []byte) {
	ctx, cancel := context.WithTimeout(r.Context(), upscalerTimeout)
	defer cancel()
	status, ctype, data, err := h.callUpscaler(ctx, method, path, body)
	if err != nil {
		h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": upscalerDownReply})
		return
	}
	if ctype != "image/jpeg" {
		ctype = "application/json"
	}
	h.send(w, r, status, data, ctype)
}

func (h *Handler) callUpscaler(ctx context.Context, method, path string, body []byte) (int, string, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(h.cfg.UpscalerURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, "", nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxEnhancedBytes))
	return resp.StatusCode, resp.Header.Get("Content-Type"), data, err
}
