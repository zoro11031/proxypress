// SPDX-License-Identifier: GPL-3.0-or-later

package httpserver

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"proxypress/internal/auth"
	"proxypress/internal/config"
	"proxypress/internal/ratelimit"
	"proxypress/internal/relay"
	"proxypress/internal/store"
)

var (
	shareRouteRe      = regexp.MustCompile(`^/share/(` + config.ShareTokenPattern + `)(?:/(.*))?$`)
	shareTokenRe      = regexp.MustCompile(`^` + config.ShareTokenPattern + `$`)
	sharePostRouteRe  = regexp.MustCompile(`^/share/` + config.ShareTokenPattern + `/(mpc|sf)/.*$`)
	sharesManageRe    = regexp.MustCompile(`^/shares/(` + config.ShareTokenPattern + `)(/images|/delete)?$`)
	artIDRouteRe      = regexp.MustCompile(`^/art/([1-9][0-9]{0,12})/(image|thumb|delete)$`)
	accountImgRouteRe = regexp.MustCompile(`^/account/images/([a-f0-9]{64})$`)
	cardUUIDRe        = regexp.MustCompile(`^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
	sha256HexRe       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// Handler routes HTTP requests for Proxy Press.
type Handler struct {
	cfg    config.Config
	rl     *ratelimit.RateLimiter
	auth   *auth.Manager
	assets *AssetManager
	store  *store.Store
	relay  *relay.Client

	// stateSlot admits one account state decode at a time: a 16 MB JSON body can
	// expand to several hundred MB once parsed.
	stateSlot chan struct{}
}

// NewHandler constructs a Handler wired to all backend subsystems.
func NewHandler(cfg config.Config, rl *ratelimit.RateLimiter, authMgr *auth.Manager, assets *AssetManager, st *store.Store, rel *relay.Client) *Handler {
	return &Handler{
		cfg:    cfg,
		rl:     rl,
		auth:   authMgr,
		assets: assets,
		store:  st,
		relay:  rel,

		stateSlot: make(chan struct{}, 1),
	}
}

func (h *Handler) clientIP(r *http.Request) string {
	return h.cfg.TrustProxy.ClientIP(r.RemoteAddr, r.Header)
}

// failureKey identifies a client for sign-in and registration limits.
func (h *Handler) failureKey(r *http.Request) string {
	return config.FailureKey(h.clientIP(r))
}

func (h *Handler) isHTTPS(r *http.Request) bool {
	return h.cfg.TrustProxy.IsHTTPS(r.RemoteAddr, r.Header)
}

// ServeHTTP dispatches GET, HEAD, and POST requests with rate-limiting and auth gates.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.handleGetOrHead(w, r)
	case http.MethodPost:
		h.handlePost(w, r)
	default:
		h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain", [2]string{"Allow", "GET, HEAD, POST"})
	}
}

func (h *Handler) enforceRateLimit(w http.ResponseWriter, r *http.Request, route, method string) bool {
	if !h.cfg.RateLimitEnabled || h.rl == nil {
		return true
	}
	peer := config.ExtractPeerIP(r.RemoteAddr)
	if peer == "" {
		return true
	}
	if route == "/healthz" && config.IsLoopback(peer) {
		return true
	}
	ip := h.clientIP(r)
	tier := ratelimit.TierForRoute(route, method)
	allowed, retryAfter, banned := h.rl.Check(ip, tier)
	if allowed {
		return true
	}
	w.Header().Set("Connection", "close")
	msg := "Too many requests. Please slow down and try again."
	if banned {
		msg = "Temporarily blocked due to excessive requests. Try again later."
	}
	extra := [2]string{"Retry-After", strconv.Itoa(retryAfter)}
	if ratelimit.IsAPIRoute(route) {
		h.sendJSON(w, r, http.StatusTooManyRequests, map[string]string{
			"name":    "Rate limited",
			"message": msg,
		}, extra)
	} else {
		h.send(w, r, http.StatusTooManyRequests, []byte(msg), "text/plain", extra)
	}
	return false
}

func (h *Handler) send304(w http.ResponseWriter, extra ...[2]string) {
	for _, kv := range extra {
		switch kv[0] {
		case "ETag", "Cache-Control", "Vary":
			w.Header().Set(kv[0], kv[1])
		}
	}
	w.WriteHeader(http.StatusNotModified)
}

func (h *Handler) send(w http.ResponseWriter, r *http.Request, status int, body []byte, ctype string, extra ...[2]string) {
	etag := ""
	hasCacheControl := false
	hasCORP := false
	for _, kv := range extra {
		switch kv[0] {
		case "ETag":
			etag = kv[1]
		case "Cache-Control":
			hasCacheControl = true
		case "Cross-Origin-Resource-Policy":
			hasCORP = true
		}
	}
	if status == http.StatusOK && auth.ETagMatches(r.Header.Get("If-None-Match"), etag) {
		h.send304(w, extra...)
		return
	}

	hdr := w.Header()
	hdr.Set("Content-Type", ctype)
	hdr.Set("Content-Length", strconv.Itoa(len(body)))
	if !hasCacheControl {
		hdr.Set("Cache-Control", "no-store")
	}
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Referrer-Policy", "same-origin")
	hdr.Set("X-Frame-Options", "DENY")
	if h.isHTTPS(r) {
		hdr.Set("Cross-Origin-Opener-Policy", "same-origin")
	}
	if !hasCORP {
		hdr.Set("Cross-Origin-Resource-Policy", "same-origin")
	}
	hdr.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	for _, kv := range extra {
		if strings.EqualFold(kv[0], "Set-Cookie") {
			hdr.Add(kv[0], kv[1])
		} else {
			hdr.Set(kv[0], kv[1])
		}
	}
	setResponseDeadline(w, len(body))
	w.WriteHeader(status)
	if r.Method != http.MethodHead && len(body) > 0 {
		_, _ = w.Write(body)
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		coding, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		name, q, ok := strings.Cut(strings.TrimSpace(params), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "q") {
			return true
		}
		weight, err := strconv.ParseFloat(strings.TrimSpace(q), 64)
		return err == nil && weight > 0
	}
	return false
}

func compressible(ctype string) bool {
	base, _, _ := strings.Cut(ctype, ";")
	switch base {
	case "text/html", "text/plain", "application/javascript", "application/json", "image/svg+xml", "font/ttf", "font/otf":
		return true
	}
	return false
}

// sendAppFile sends the page or an asset, gzipped when the browser accepts it.
// The gzipped copy has a weak ETag because its bytes differ from the plain one.
// Never use it for responses that hold account data.
func (h *Handler) sendAppFile(w http.ResponseWriter, r *http.Request, name, etag string, body []byte, ctype string, extra ...[2]string) {
	if compressible(ctype) {
		extra = append(extra, [2]string{"Vary", "Accept-Encoding"})
		if acceptsGzip(r) {
			if !auth.ETagMatches(r.Header.Get("If-None-Match"), etag) {
				body = h.assets.Gzipped(name, body)
				extra = append(extra, [2]string{"Content-Encoding", "gzip"})
			}
			etag = "W/" + etag
		}
	}
	h.send(w, r, http.StatusOK, body, ctype, append(extra, [2]string{"ETag", etag})...)
}

func (h *Handler) sendJSON(w http.ResponseWriter, r *http.Request, status int, data any, extra ...[2]string) {
	encoded, err := json.Marshal(data)
	if err != nil {
		h.send(w, r, http.StatusInternalServerError, []byte(`{"message":"Internal error"}`), "application/json")
		return
	}
	h.send(w, r, status, encoded, "application/json", extra...)
}

func (h *Handler) sendBodyReadErr(w http.ResponseWriter, r *http.Request, berr *BodyReadError) {
	h.sendJSON(w, r, berr.Status, map[string]string{"message": berr.Message})
}

func (h *Handler) sendStoreErr(w http.ResponseWriter, r *http.Request, err error, fallbackStatus int, fallbackMsg string) {
	var herr *store.HTTPError
	if errors.As(err, &herr) {
		h.sendJSON(w, r, herr.Status, map[string]string{"message": herr.Message})
		return
	}
	h.sendJSON(w, r, fallbackStatus, map[string]string{"message": fallbackMsg})
}

func (h *Handler) refuse(w http.ResponseWriter, r *http.Request, rateLimited bool) {
	if h.auth.HasBasicAuth() && rateLimited {
		h.send(w, r, http.StatusTooManyRequests, []byte("Too many failed login attempts. Try again in 15 minutes."), "text/plain")
		return
	}
	path := r.URL.Path
	for _, p := range []string{"/mpc/", "/assets/", "/deck", "/sym/", "/sf/", "/shares", "/art", "/account", "/suggest/", "/enhance"} {
		if strings.HasPrefix(path, p) {
			h.send(w, r, http.StatusUnauthorized, []byte(`{"name":"Signed out","message":"Sign in again"}`), "application/json")
			return
		}
	}
	if h.auth.HasPassword() {
		body := h.assets.LoginPage(r.Host, h.isHTTPS(r), "", r.URL.Query().Get("share"))
		h.send(w, r, http.StatusOK, body, "text/html; charset=utf-8", [2]string{"Content-Security-Policy", LoginCSP})
		return
	}
	h.send(w, r, http.StatusUnauthorized, []byte("Login required"), "text/plain", [2]string{"WWW-Authenticate", `Basic realm="Proxy Press", charset="UTF-8"`})
}

func (h *Handler) publicShare(w http.ResponseWriter, r *http.Request, route string) (newRoute string, newPathWithQuery string, isPublic bool, handled bool) {
	if strings.HasPrefix(route, "/share/assets/") {
		rel, err := url.PathUnescape(route[len("/share/assets/"):])
		if err == nil && IsBundledAsset(rel) {
			rewritten := route[len("/share"):]
			pq := rewritten
			if r.URL.RawQuery != "" {
				pq += "?" + r.URL.RawQuery
			}
			return rewritten, pq, true, false
		}
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return "", "", false, true
	}

	m := shareRouteRe.FindStringSubmatch(route)
	if m == nil {
		return "", "", false, false
	}
	token, subPath := m[1], m[2]
	doc, found, err := h.store.GetSharedDocument(r.Context(), token)
	if err != nil {
		h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Shared decks are temporarily unavailable. Try again."})
		return "", "", false, true
	}
	if !found {
		h.send(w, r, http.StatusNotFound, []byte("This share link was removed or is not ready."), "text/plain")
		return "", "", false, true
	}
	// Share pages are served without site access, so accounts are unavailable there.
	// Visitors who do have access open the deck in the full app instead.
	if subPath == "" {
		if ok, _ := h.auth.SignedIn(r, h.failureKey(r)); ok {
			h.send(w, r, http.StatusSeeOther, nil, "text/plain",
				[2]string{"Location", "/?share=" + token},
				[2]string{"Cache-Control", "no-store"},
			)
			return "", "", false, true
		}
	}
	if subPath == "deck.json" {
		sum := sha256.Sum256([]byte(doc))
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		h.send(w, r, http.StatusOK, []byte(doc), "application/json",
			[2]string{"ETag", etag},
			[2]string{"Cache-Control", "public, max-age=60"},
			[2]string{"Access-Control-Allow-Origin", "*"},
		)
		return "", "", false, true
	}
	if strings.HasPrefix(subPath, "images/") && len(subPath) == len("images/")+64 && sha256HexRe.MatchString(subPath[7:]) {
		digest := subPath[7:]
		mime, data, ok, err := h.store.GetSharedImage(r.Context(), token, digest)
		if err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Shared decks are temporarily unavailable. Try again."})
			return "", "", false, true
		}
		if ok {
			etag := `"` + digest + `"`
			h.send(w, r, http.StatusOK, data, mime,
				[2]string{"ETag", etag},
				[2]string{"Cache-Control", "public, max-age=31536000, immutable"},
				[2]string{"Content-Security-Policy", "default-src 'none'; sandbox"},
				[2]string{"Access-Control-Allow-Origin", "*"},
				[2]string{"Cross-Origin-Resource-Policy", "cross-origin"},
			)
		} else {
			h.send(w, r, http.StatusNotFound, []byte("Image not found"), "text/plain")
		}
		return "", "", false, true
	}

	allowed := subPath == "" || subPath == "deck" ||
		strings.HasPrefix(subPath, "assets/") ||
		strings.HasPrefix(subPath, "mpc/") ||
		strings.HasPrefix(subPath, "sf/") ||
		strings.HasPrefix(subPath, "sym/") ||
		strings.HasPrefix(subPath, "suggest/")
	if !allowed {
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return "", "", false, true
	}
	rewritten := "/" + subPath
	pq := rewritten
	if r.URL.RawQuery != "" {
		pq += "?" + r.URL.RawQuery
	}
	return rewritten, pq, true, false
}

func requestPathWithQuery(r *http.Request) (route string, pathWithQuery string) {
	route = r.URL.Path
	pathWithQuery = route
	if r.URL.RawQuery != "" {
		pathWithQuery += "?" + r.URL.RawQuery
	}
	return route, pathWithQuery
}

func isServerOnlyRoute(route string) bool {
	switch route {
	case "/shares", "/share", "/account", "/art", "/login", "/logout":
		return true
	}
	return strings.HasPrefix(route, "/shares/") ||
		strings.HasPrefix(route, "/share/") ||
		strings.HasPrefix(route, "/account/") ||
		strings.HasPrefix(route, "/art/")
}

func (h *Handler) handleGetOrHead(w http.ResponseWriter, r *http.Request) {
	route, pathWithQuery := requestPathWithQuery(r)
	if !h.enforceRateLimit(w, r, route, r.Method) {
		return
	}
	if h.cfg.Desktop && isServerOnlyRoute(route) {
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return
	}
	if route == "/healthz" {
		h.send(w, r, http.StatusOK, []byte("ok"), "text/plain")
		return
	}
	if route == "/og.png" {
		if body, etag, ok := h.assets.OGImageData(); ok {
			h.send(w, r, http.StatusOK, body, "image/png",
				[2]string{"ETag", etag},
				[2]string{"Cache-Control", "public, max-age=86400"},
				[2]string{"Cross-Origin-Resource-Policy", "cross-origin"},
			)
			return
		}
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return
	}
	if strings.HasPrefix(route, "/assets/") {
		if rel, err := url.PathUnescape(route[len("/assets/"):]); err == nil && IsBundledAsset(rel) {
			h.serveAsset(w, r, route)
			return
		}
	}
	if route == "/logout" {
		h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain", [2]string{"Allow", "POST"})
		return
	}

	public := false
	if strings.HasPrefix(route, "/share/") {
		newRoute, newPQ, isPub, handled := h.publicShare(w, r, route)
		if handled {
			return
		}
		if isPub {
			public = true
			route = newRoute
			pathWithQuery = newPQ
		}
	}

	if !public {
		if ok, rateLimited := h.auth.SignedIn(r, h.failureKey(r)); !ok {
			h.refuse(w, r, rateLimited)
			return
		}
	}

	switch {
	case route == "/art" || strings.HasPrefix(route, "/art/"):
		h.handleArt(w, r, route)
	case route == "/enhance" || strings.HasPrefix(route, "/enhance/"):
		h.handleEnhance(w, r, route)
	case route == "/shares":
		h.handleShares(w, r, route)
	case route == "/account" || strings.HasPrefix(route, "/account/"):
		h.handleAccount(w, r, route)
	case strings.HasPrefix(route, "/mpc/"):
		if r.Method == http.MethodHead {
			h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain", [2]string{"Allow", "GET, POST"})
			return
		}
		h.handleMPC(w, r, pathWithQuery)
	case route == "/deck":
		if r.Method == http.MethodHead {
			h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain", [2]string{"Allow", "GET"})
			return
		}
		h.handleDeck(w, r)
	case strings.HasPrefix(route, "/sf/"):
		if r.Method == http.MethodHead {
			h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain", [2]string{"Allow", "GET, POST"})
			return
		}
		h.handleSF(w, r, pathWithQuery)
	case strings.HasPrefix(route, "/suggest/"):
		if r.Method == http.MethodHead {
			h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain", [2]string{"Allow", "GET"})
			return
		}
		h.handleSuggest(w, r, route[len("/suggest/"):])
	case strings.HasPrefix(route, "/sym/"):
		h.handleSym(w, r, route[len("/sym/"):])
	case route == "/assets/manifest.json" || strings.HasPrefix(route, "/assets/"):
		h.serveAsset(w, r, route)
	case route == "/" || route == "/proxy-press.html":
		body, csp, etag, err := h.assets.PageResponse(r.Host, h.isHTTPS(r))
		if err != nil {
			h.send(w, r, http.StatusInternalServerError, []byte("Error loading proxy-press.html"), "text/plain")
			return
		}
		h.sendAppFile(w, r, "/", etag, body, "text/html; charset=utf-8",
			[2]string{"Content-Security-Policy", csp},
			[2]string{"Cache-Control", "no-cache"},
		)
	default:
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
	}
}

func (h *Handler) handlePost(w http.ResponseWriter, r *http.Request) {
	route, pathWithQuery := requestPathWithQuery(r)
	if !h.enforceRateLimit(w, r, route, http.MethodPost) {
		return
	}
	if h.cfg.Desktop && isServerOnlyRoute(route) {
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return
	}
	if route == "/login" && h.auth.HasPassword() {
		h.handleLogin(w, r)
		return
	}
	if route == "/logout" {
		h.handleLogout(w, r)
		return
	}

	public := false
	if sharePostRouteRe.MatchString(route) {
		newRoute, newPQ, isPub, handled := h.publicShare(w, r, route)
		if handled {
			return
		}
		if isPub {
			public = true
			route = newRoute
			pathWithQuery = newPQ
		}
	}

	if !public {
		if ok, rateLimited := h.auth.SignedIn(r, h.failureKey(r)); !ok {
			h.refuse(w, r, rateLimited)
			return
		}
	}

	switch {
	case route == "/art" || strings.HasPrefix(route, "/art/"):
		h.handleArt(w, r, route)
	case route == "/enhance" || strings.HasPrefix(route, "/enhance/"):
		h.handleEnhance(w, r, route)
	case route == "/shares" || strings.HasPrefix(route, "/shares/"):
		h.handleShares(w, r, route)
	case route == "/account" || strings.HasPrefix(route, "/account/"):
		h.handleAccount(w, r, route)
	case strings.HasPrefix(route, "/mpc/"):
		h.handleMPC(w, r, pathWithQuery)
	case strings.HasPrefix(route, "/sf/"):
		h.handleSF(w, r, pathWithQuery)
	default:
		h.send(w, r, http.StatusMethodNotAllowed, []byte("Method not allowed"), "text/plain")
	}
}

func (h *Handler) serveAsset(w http.ResponseWriter, r *http.Request, route string) {
	if route == "/assets/manifest.json" {
		body, etag := h.assets.AssetManifestData()
		h.sendAppFile(w, r, route, etag, body, "application/json",
			[2]string{"Cache-Control", "private, max-age=3600"},
		)
		return
	}
	if strings.HasPrefix(route, "/assets/") {
		full, ctype, ok := h.assets.AssetPath(route)
		if !ok {
			h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
			return
		}
		st, err := os.Stat(full)
		if err != nil {
			h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
			return
		}
		etag := fmt.Sprintf(`"%x-%x"`, st.ModTime().Unix(), st.Size())
		headers := [][2]string{{"Cache-Control", "private, max-age=86400"}}
		if auth.ETagMatches(r.Header.Get("If-None-Match"), etag) {
			h.send304(w, append(headers, [2]string{"ETag", etag}, [2]string{"Vary", "Accept-Encoding"})...)
			return
		}
		if !strings.HasPrefix(ctype, "application/javascript") {
			headers = append(headers, [2]string{"Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'"})
		}
		data, err := os.ReadFile(full)
		if err != nil {
			h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
			return
		}
		h.sendAppFile(w, r, full, etag, data, ctype, headers...)
		return
	}
	h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !auth.SameOrigin(r) {
		h.send(w, r, http.StatusForbidden, []byte("Cross-origin login rejected"), "text/plain")
		return
	}
	ip := h.failureKey(r)
	if h.auth.Failures.TooMany(ip) {
		body := h.assets.LoginPage(r.Host, h.isHTTPS(r), `<p class="err" role="alert">Too many wrong passwords. Try again in 15 minutes.</p>`, "")
		h.send(w, r, http.StatusTooManyRequests, body, "text/html; charset=utf-8", [2]string{"Content-Security-Policy", LoginCSP})
		return
	}
	rawLen := strings.TrimSpace(r.Header.Get("Content-Length"))
	if len(r.TransferEncoding) > 0 || rawLen == "" {
		h.sendLengthRequired(w, r)
		return
	}
	var length int64
	if rawLen != "" {
		parsed, err := strconv.ParseInt(rawLen, 10, 64)
		if err != nil {
			length = -1
		} else {
			length = parsed
		}
	}
	if length < 0 || length > 4096 {
		w.Header().Set("Connection", "close")
		h.send(w, r, http.StatusRequestEntityTooLarge, []byte("Too large"), "text/plain")
		return
	}
	raw, kind := readExactDeadline(w, r, length, h.cfg.BodyReadTimeout)
	if kind == bodyReadTimeout {
		w.Header().Set("Connection", "close")
		h.send(w, r, http.StatusRequestTimeout, []byte("Request timed out"), "text/plain")
		return
	}
	if kind == bodyReadIncomplete {
		w.Header().Set("Connection", "close")
		h.send(w, r, http.StatusBadRequest, []byte("Incomplete request"), "text/plain")
		return
	}
	form, _ := url.ParseQuery(string(raw))
	given := form.Get("password")
	if len(given) == len(h.cfg.Password) && subtle.ConstantTimeCompare([]byte(given), []byte(h.cfg.Password)) == 1 {
		_, hasRemPresent := form["remember_present"]
		remember := !hasRemPresent || form.Get("remember") == "1"
		var token, cookie string
		var err error
		if remember {
			token, err = h.auth.MakeSession(time.Duration(config.SessionDays) * 86400 * time.Second)
			cookie = auth.SessionCookieHeader(token, config.SessionDays*86400, true, h.isHTTPS(r))
		} else {
			token, err = h.auth.MakeSession(time.Duration(config.AccountSessionHours) * 3600 * time.Second)
			cookie = auth.SessionCookieHeader(token, 0, false, h.isHTTPS(r))
		}
		if err != nil {
			h.send(w, r, http.StatusInternalServerError, []byte("Session error"), "text/plain")
			return
		}
		location := "/"
		if token := form.Get("share"); shareTokenRe.MatchString(token) {
			location = "/?share=" + token
		}
		h.send(w, r, http.StatusSeeOther, nil, "text/plain", [2]string{"Location", location}, [2]string{"Set-Cookie", cookie})
		return
	}
	h.auth.Failures.Record(ip)
	body := h.assets.LoginPage(r.Host, h.isHTTPS(r), `<p class="err" role="alert">Wrong password.</p>`, form.Get("share"))
	h.send(w, r, http.StatusUnauthorized, body, "text/html; charset=utf-8", [2]string{"Content-Security-Policy", LoginCSP})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !auth.SameOrigin(r) {
		h.send(w, r, http.StatusForbidden, []byte("Cross-origin logout rejected"), "text/plain")
		return
	}
	cookie := auth.SessionCookieHeader("", 0, false, h.isHTTPS(r))
	h.send(w, r, http.StatusSeeOther, nil, "text/plain", [2]string{"Location", "/"}, [2]string{"Set-Cookie", cookie})
}

func contentMIMEType(r *http.Request) string {
	return strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
}

func (h *Handler) clearAccountCookieIfStale(r *http.Request, stale bool) [][2]string {
	if !stale {
		return nil
	}
	return [][2]string{{"Set-Cookie", auth.AccountCookieHeader("", false, h.isHTTPS(r))}}
}

func (h *Handler) handleAccount(w http.ResponseWriter, r *http.Request, route string) {
	ctx := r.Context()
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if route == "/account/me" {
			acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
				return
			}
			if acct == nil {
				h.sendJSON(w, r, http.StatusOK, map[string]any{
					"accountsEnabled": true,
					"authenticated":   false,
				}, h.clearAccountCookieIfStale(r, stale)...)
				return
			}
			payload, err := h.store.GetAccountMe(ctx, acct)
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
				return
			}
			h.sendJSON(w, r, http.StatusOK, payload)
			return
		}
		if route == "/account/state" {
			acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
				return
			}
			if acct == nil {
				h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{
					"message": "Sign in to access your saved decks and settings.",
				}, h.clearAccountCookieIfStale(r, stale)...)
				return
			}
			resp, err := h.store.GetAccountState(ctx, acct.ID)
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
				return
			}
			h.sendJSON(w, r, http.StatusOK, resp)
			return
		}
		if m := accountImgRouteRe.FindStringSubmatch(route); m != nil {
			digest := m[1]
			acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
				return
			}
			if acct == nil {
				h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{
					"message": "Sign in to access account artwork.",
				}, h.clearAccountCookieIfStale(r, stale)...)
				return
			}
			mime, data, found, err := h.store.GetAccountImage(ctx, acct.ID, digest)
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
				return
			}
			if !found {
				h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Asset not found."})
				return
			}
			h.send(w, r, http.StatusOK, data, mime,
				[2]string{"ETag", `"` + digest + `"`},
				[2]string{"Cache-Control", "private, max-age=31536000, immutable"},
				[2]string{"Content-Security-Policy", "default-src 'none'; sandbox"},
			)
			return
		}
		h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Account endpoint not found."})
		return
	}

	if !auth.SameOrigin(r) {
		h.sendJSON(w, r, http.StatusForbidden, map[string]string{"message": "Open Proxy Press on this server to use accounts."})
		return
	}

	switch route {
	case "/account/register":
		ip := h.failureKey(r)
		if h.auth.Failures.TooMany(ip) || h.store.TooManyRegistrations(ip) {
			h.sendJSON(w, r, http.StatusTooManyRequests, map[string]string{"message": "Too many attempts. Try again later."})
			return
		}
		body, berr := readBody(w, r, h.cfg, 16*1024, "Request body too large.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid registration request."})
			return
		}
		username := ""
		if u, ok := payload["username"].(string); ok {
			username = strings.TrimSpace(u)
		}
		password, pwOK := payload["password"].(string)
		if !pwOK {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Password must be 8–128 characters long."})
			return
		}
		remember, _ := payload["remember"].(bool)
		resp, rawToken, err := h.store.RegisterAccount(ctx, username, password, remember, auth.CookieValue(r, auth.AccountCookie))
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not access account storage. Try again.")
			return
		}
		h.store.RecordRegistration(ip)
		cookie := auth.AccountCookieHeader(rawToken, remember, h.isHTTPS(r))
		h.sendJSON(w, r, http.StatusCreated, resp, [2]string{"Set-Cookie", cookie})

	case "/account/login":
		ip := h.failureKey(r)
		if h.auth.Failures.TooMany(ip) {
			h.sendJSON(w, r, http.StatusTooManyRequests, map[string]string{"message": "Too many failed sign-in attempts. Try again in 15 minutes."})
			return
		}
		body, berr := readBody(w, r, h.cfg, 16*1024, "Request body too large.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid sign-in request."})
			return
		}
		username := ""
		if u, ok := payload["username"].(string); ok {
			username = strings.TrimSpace(u)
		}
		password, pwOK := payload["password"].(string)
		remember, _ := payload["remember"].(bool)
		if !pwOK {
			h.auth.Failures.Record(ip)
			h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{"message": "Wrong username or password."})
			return
		}
		resp, rawToken, err := h.store.LoginAccount(ctx, username, password, remember, auth.CookieValue(r, auth.AccountCookie))
		if err != nil {
			var herr *store.HTTPError
			if errors.As(err, &herr) && herr.Status == http.StatusUnauthorized {
				h.auth.Failures.Record(ip)
			}
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not access account storage. Try again.")
			return
		}
		cookie := auth.AccountCookieHeader(rawToken, remember, h.isHTTPS(r))
		h.sendJSON(w, r, http.StatusOK, resp, [2]string{"Set-Cookie", cookie})

	case "/account/logout":
		body, berr := readBody(w, r, h.cfg, 4096, "Request body too large.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		revokeAll := false
		if len(body) > 0 {
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err == nil && payload != nil {
				revokeAll, _ = payload["all"].(bool)
			}
		}
		if err := h.store.LogoutAccount(ctx, auth.CookieValue(r, auth.AccountCookie), revokeAll); err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
			return
		}
		cookie := auth.AccountCookieHeader("", false, h.isHTTPS(r))
		h.sendJSON(w, r, http.StatusOK, map[string]bool{"authenticated": false}, [2]string{"Set-Cookie", cookie})

	case "/account/password":
		ip := h.failureKey(r)
		if h.auth.Failures.TooMany(ip) {
			h.sendJSON(w, r, http.StatusTooManyRequests, map[string]string{"message": "Too many failed attempts. Try again in 15 minutes."})
			return
		}
		body, berr := readBody(w, r, h.cfg, 16*1024, "Request body too large.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid password change request."})
			return
		}
		newPW, newOK := payload["newPassword"].(string)
		if !newOK || !auth.ValidPassword(newPW) {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "New password must be 8–128 characters long."})
			return
		}
		acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
		if err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
			return
		}
		if acct == nil {
			h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{
				"message": "Sign in to change your password.",
			}, h.clearAccountCookieIfStale(r, stale)...)
			return
		}
		currentPW, curOK := payload["currentPassword"].(string)
		if !curOK {
			h.auth.Failures.Record(ip)
			h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{"message": "Current password is incorrect."})
			return
		}
		if err := h.store.ChangePassword(ctx, acct, currentPW, newPW); err != nil {
			var herr *store.HTTPError
			if errors.As(err, &herr) && herr.Status == http.StatusUnauthorized {
				h.auth.Failures.Record(ip)
			}
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not access account storage. Try again.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]bool{"updated": true})

	case "/account/images":
		mime := contentMIMEType(r)
		if !store.ValidAccountAssetMIME(mime) {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Unsupported image or font format."})
			return
		}
		acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
		if err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
			return
		}
		if acct == nil {
			h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{
				"message": "Sign in to sync artwork.",
			}, h.clearAccountCookieIfStale(r, stale)...)
			return
		}
		body, berr := readBody(w, r, h.cfg, config.MaxUpstream, "Artwork must be 20 MB or smaller.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		digest, err := h.store.UploadAccountImage(ctx, acct.ID, mime, body)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not access account storage. Try again.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]string{"hash": digest})

	case "/account/images/check":
		body, berr := readBody(w, r, h.cfg, 2*1024*1024, "Request body too large.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid image hash list."})
			return
		}
		rawHashes, ok := payload["hashes"].([]any)
		if !ok || len(rawHashes) > 10000 {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid image hash list."})
			return
		}
		hashes := make([]string, len(rawHashes))
		for i, rh := range rawHashes {
			s, ok := rh.(string)
			if !ok || !sha256HexRe.MatchString(s) {
				h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid image hash list."})
				return
			}
			hashes[i] = s
		}
		acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
		if err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
			return
		}
		if acct == nil {
			h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{
				"message": "Sign in to sync artwork.",
			}, h.clearAccountCookieIfStale(r, stale)...)
			return
		}
		present, missing, err := h.store.CheckAccountImages(ctx, acct.ID, hashes)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not access account storage. Try again.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string][]string{"present": present, "missing": missing})

	case "/account/state":
		acct, stale, err := h.store.CurrentAccount(ctx, auth.CookieValue(r, auth.AccountCookie))
		if err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not access account storage. Try again."})
			return
		}
		if acct == nil {
			discardBody(w, r, config.AccountMaxStateBytes, h.cfg.BodyReadTimeout)
			h.sendJSON(w, r, http.StatusUnauthorized, map[string]string{
				"message": "Sign in to save your decks and settings.",
			}, h.clearAccountCookieIfStale(r, stale)...)
			return
		}
		body, berr := readBody(w, r, h.cfg, config.AccountMaxStateBytes, "Account data exceeds the 16 MB metadata limit.")
		if berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		select {
		case h.stateSlot <- struct{}{}:
			defer func() { <-h.stateSlot }()
		case <-ctx.Done():
			return
		}
		rawState, baseRev, force, err := store.DecodeStateRequest(body)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusBadRequest, "Invalid account data payload.")
			return
		}
		if _, ok := store.ParseAndValidateAccountState(rawState); !ok {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Invalid account data payload."})
			return
		}
		rev, upd, deckCount, conflict, err := h.store.SaveAccountState(ctx, acct.ID, rawState, baseRev, force)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not access account storage. Try again.")
			return
		}
		if conflict != nil {
			h.sendJSON(w, r, http.StatusConflict, conflict)
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]any{
			"revision":  rev,
			"updated":   upd,
			"deckCount": deckCount,
		})

	default:
		h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Account endpoint not found."})
	}
}

func (h *Handler) handleShares(w http.ResponseWriter, r *http.Request, route string) {
	ctx := r.Context()
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && route == "/shares" {
		items, err := h.store.ListShares(ctx)
		if err != nil {
			h.sendJSON(w, r, http.StatusInsufficientStorage, map[string]string{"message": "Could not save this share. Check the server's storage and try again."})
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]any{
			"shares":    items,
			"publicUrl": h.cfg.PublicURL,
		})
		return
	}

	if !auth.SameOrigin(r) {
		h.sendJSON(w, r, http.StatusForbidden, map[string]string{"message": "Open Proxy Press on this server to create or remove links."})
		return
	}

	var token, action string
	if route != "/shares" {
		m := sharesManageRe.FindStringSubmatch(route)
		if m == nil {
			h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Share link not found."})
			return
		}
		token, action = m[1], m[2]
	}

	upload := action == "/images"
	mime := ""
	if upload {
		mime = contentMIMEType(r)
		if !store.ValidShareImageMIME(mime) {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Please choose valid card artwork."})
			return
		}
	}

	if token != "" {
		if err := h.store.CheckShareStatus(ctx, token, action == "/delete"); err != nil {
			h.sendStoreErr(w, r, err, http.StatusInsufficientStorage, "Could not save this share. Check the server's storage and try again.")
			return
		}
	}

	limit := int64(config.MaxBody * 4)
	if upload {
		limit = config.MaxUpstream
	}
	body, berr := readBody(w, r, h.cfg, limit, "This image or deck is too large to share.")
	if berr != nil {
		h.sendBodyReadErr(w, r, berr)
		return
	}

	if route == "/shares" && r.Method == http.MethodPost {
		newToken, err := h.store.CreateDraftShare(ctx)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusInsufficientStorage, "Could not save this share. Check the server's storage and try again.")
			return
		}
		h.sendJSON(w, r, http.StatusCreated, map[string]string{"id": newToken})
		return
	}

	switch action {
	case "/delete":
		if err := h.store.DeleteShare(ctx, token); err != nil {
			h.sendStoreErr(w, r, err, http.StatusInsufficientStorage, "Could not save this share. Check the server's storage and try again.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]bool{"removed": true})
	case "/images":
		digest, err := h.store.UploadShareImage(ctx, token, mime, body)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusInsufficientStorage, "Could not save this share. Check the server's storage and try again.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]string{"hash": digest})
	default:
		if err := h.store.PublishShare(ctx, token, body); err != nil {
			h.sendStoreErr(w, r, err, http.StatusInsufficientStorage, "Could not save this share. Check the server's storage and try again.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]string{
			"id":        token,
			"path":      "/share/" + token,
			"publicUrl": h.cfg.PublicURL,
		})
	}
}

func (h *Handler) handleArt(w http.ResponseWriter, r *http.Request, route string) {
	ctx := r.Context()
	m := artIDRouteRe.FindStringSubmatch(route)

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if route == "/art" {
			q := r.URL.Query().Get("q")
			kind := r.URL.Query().Get("kind")
			items, err := h.store.SearchArt(ctx, q, kind)
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not save or search shared artwork."})
				return
			}
			h.sendJSON(w, r, http.StatusOK, map[string]any{"art": items})
			return
		}
		if m != nil && (m[2] == "image" || m[2] == "thumb") {
			artID, _ := strconv.ParseInt(m[1], 10, 64)
			isThumb := m[2] == "thumb"
			hash, mime, data, hasThumb, found, err := h.store.GetArtImage(ctx, artID, isThumb)
			if err != nil {
				h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not save or search shared artwork."})
				return
			}
			if found {
				etag := `"` + hash + `"`
				cacheCtl := "private, max-age=2592000, immutable"
				if isThumb && !hasThumb {
					cacheCtl = "private, no-cache"
				}
				h.send(w, r, http.StatusOK, data, mime,
					[2]string{"ETag", etag},
					[2]string{"Cache-Control", cacheCtl},
					[2]string{"Content-Security-Policy", "default-src 'none'; sandbox"},
				)
				return
			}
		}
		h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Artwork not found."})
		return
	}

	if !auth.SameOrigin(r) {
		h.sendJSON(w, r, http.StatusForbidden, map[string]string{"message": "Open Proxy Press on this server to share artwork."})
		return
	}

	if m != nil && m[2] == "delete" {
		if _, berr := readBody(w, r, h.cfg, config.MaxBody, "Request body too large."); berr != nil {
			h.sendBodyReadErr(w, r, berr)
			return
		}
		artID, _ := strconv.ParseInt(m[1], 10, 64)
		if err := h.store.DeleteArt(ctx, artID); err != nil {
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not save or search shared artwork.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]bool{"removed": true})
		return
	}

	isThumb := m != nil && m[2] == "thumb"
	if route != "/art" && !isThumb {
		h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Artwork not found."})
		return
	}

	mime := contentMIMEType(r)
	if !store.ValidShareImageMIME(mime) {
		h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Choose valid card artwork."})
		return
	}

	var cardMeta *store.CardMeta
	var faceName string
	var bleed float64

	if route == "/art" {
		q := r.URL.Query()
		cardID := q.Get("card")
		if !cardUUIDRe.MatchString(cardID) {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Choose a card match before sharing this artwork."})
			return
		}
		faceStr := "0"
		if q.Has("face") {
			faceStr = q.Get("face")
		}
		bleedStr := "0"
		if q.Has("bleed") {
			bleedStr = q.Get("bleed")
		}
		faceIdx, fErr := strconv.Atoi(faceStr)
		parsedBleed, bErr := strconv.ParseFloat(bleedStr, 64)
		if fErr != nil || bErr != nil || faceIdx < 0 || math.IsNaN(parsedBleed) || math.IsInf(parsedBleed, 0) || parsedBleed < 0 || parsedBleed > 20 {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Choose a valid card face and bleed."})
			return
		}
		bleed = parsedBleed

		st, meta, err := h.relay.FetchCardByID(ctx, cardID)
		if st >= 500 || err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not reach Scryfall to verify this card."})
			return
		}
		if st != http.StatusOK || meta == nil {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "This card match could not be verified. Try another printing."})
			return
		}
		resolvedFace, ok := store.ResolveCardFace(*meta, faceIdx)
		if !ok {
			h.sendJSON(w, r, http.StatusBadRequest, map[string]string{"message": "Choose a valid card face and bleed."})
			return
		}
		cardMeta = meta
		faceName = resolvedFace
	} else {
		artID, _ := strconv.ParseInt(m[1], 10, 64)
		exists, err := h.store.ArtExists(ctx, artID)
		if err != nil {
			h.sendJSON(w, r, http.StatusServiceUnavailable, map[string]string{"message": "Could not save or search shared artwork."})
			return
		}
		if !exists {
			h.sendJSON(w, r, http.StatusNotFound, map[string]string{"message": "Artwork not found."})
			return
		}
	}

	limit := int64(config.MaxUpstream)
	limitMsg := "Artwork must be 20 MB or smaller."
	if isThumb {
		limit = config.MaxBody
		limitMsg = "Thumbnail must be 256 KB or smaller."
	}
	body, berr := readBody(w, r, h.cfg, limit, limitMsg)
	if berr != nil {
		h.sendBodyReadErr(w, r, berr)
		return
	}

	if cardMeta != nil {
		artID, err := h.store.UploadArt(ctx, *cardMeta, faceName, bleed, mime, body)
		if err != nil {
			h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not save or search shared artwork.")
			return
		}
		h.sendJSON(w, r, http.StatusOK, map[string]int64{"id": artID})
		return
	}

	artID, _ := strconv.ParseInt(m[1], 10, 64)
	if err := h.store.UploadArtThumb(ctx, artID, mime, body); err != nil {
		h.sendStoreErr(w, r, err, http.StatusServiceUnavailable, "Could not save or search shared artwork.")
		return
	}
	h.sendJSON(w, r, http.StatusOK, map[string]int64{"id": artID})
}

func (h *Handler) sendLengthRequired(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Connection", "close")
	h.send(w, r, http.StatusLengthRequired, []byte("Content-Length header is required."), "text/plain")
}

func (h *Handler) handleMPC(w http.ResponseWriter, r *http.Request, pathWithQuery string) {
	subPath := pathWithQuery[len("/mpc/"):]
	// Check route allowlist before reading body or touching upstream.
	if !relay.IsAllowedMPCPath(subPath) {
		h.send(w, r, http.StatusNotFound, []byte(`{"name":"Not found","message":"Endpoint not relayed"}`), "application/json")
		return
	}
	var body []byte
	if r.Method == http.MethodPost {
		rawLen := strings.TrimSpace(r.Header.Get("Content-Length"))
		var kind bodyReadKind
		if !h.cfg.Desktop && (len(r.TransferEncoding) > 0 || rawLen == "") {
			h.sendLengthRequired(w, r)
			return
		}
		if h.cfg.Desktop && (len(r.TransferEncoding) > 0 || (rawLen == "" && r.ContentLength < 0)) {
			body, kind = readLimitDeadline(w, r, config.MaxBody, h.cfg.BodyReadTimeout)
		} else {
			var length int64
			if rawLen != "" {
				parsed, err := strconv.ParseInt(rawLen, 10, 64)
				if err != nil {
					length = -1
				} else {
					length = parsed
				}
			}
			if length < 0 || length > config.MaxBody {
				w.Header().Set("Connection", "close")
				h.send(w, r, http.StatusRequestEntityTooLarge, []byte(`{"name":"Too large","message":"Request body too large"}`), "application/json")
				return
			}
			body, kind = readExactDeadline(w, r, length, h.cfg.BodyReadTimeout)
		}
		if kind == bodyReadTooLarge {
			w.Header().Set("Connection", "close")
			h.send(w, r, http.StatusRequestEntityTooLarge, []byte(`{"name":"Too large","message":"Request body too large"}`), "application/json")
			return
		}
		if kind == bodyReadTimeout {
			w.Header().Set("Connection", "close")
			h.send(w, r, http.StatusRequestTimeout, []byte(`{"name":"Timeout","message":"Request body timed out"}`), "application/json")
			return
		}
		if kind == bodyReadIncomplete {
			w.Header().Set("Connection", "close")
			h.send(w, r, http.StatusBadRequest, []byte(`{"name":"Bad request","message":"Incomplete request body"}`), "application/json")
			return
		}
	}
	status, data, _ := h.relay.MPC(r.Context(), r.Method, subPath, body)
	var extra [][2]string
	if r.Method == http.MethodGet && status == http.StatusOK {
		sum := sha256.Sum256(data)
		extra = [][2]string{
			{"Cache-Control", "private, max-age=86400"},
			{"ETag", `"` + hex.EncodeToString(sum[:8]) + `"`},
		}
	}
	h.send(w, r, status, data, "application/json", extra...)
}

func (h *Handler) handleSF(w http.ResponseWriter, r *http.Request, pathWithQuery string) {
	subPath := pathWithQuery[len("/sf"):]
	if r.Method == http.MethodPost {
		route := strings.SplitN(subPath, "?", 2)[0]
		if route != "/cards/collection" {
			h.send(w, r, http.StatusNotFound, []byte(`{"object":"error","details":"Not relayed"}`), "application/json")
			return
		}
		rawLen := strings.TrimSpace(r.Header.Get("Content-Length"))
		var raw []byte
		var kind bodyReadKind
		if h.cfg.Desktop && (len(r.TransferEncoding) > 0 || (rawLen == "" && r.ContentLength < 0)) {
			raw, kind = readLimitDeadline(w, r, config.MaxBody, h.cfg.BodyReadTimeout)
			if kind == bodyReadTooLarge {
				w.Header().Set("Connection", "close")
				h.send(w, r, http.StatusRequestEntityTooLarge, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
				return
			}
			if kind == bodyReadOK && len(raw) == 0 {
				w.Header().Set("Connection", "close")
				h.send(w, r, http.StatusBadRequest, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
				return
			}
		} else {
			var length int64
			if rawLen != "" {
				parsed, err := strconv.ParseInt(rawLen, 10, 64)
				if err != nil {
					length = -1
				} else {
					length = parsed
				}
			}
			if length <= 0 || length > config.MaxBody {
				w.Header().Set("Connection", "close")
				status := http.StatusBadRequest
				if length > config.MaxBody {
					status = http.StatusRequestEntityTooLarge
				}
				h.send(w, r, status, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
				return
			}
			raw, kind = readExactDeadline(w, r, length, h.cfg.BodyReadTimeout)
		}
		if kind == bodyReadTimeout {
			w.Header().Set("Connection", "close")
			h.send(w, r, http.StatusRequestTimeout, []byte(`{"object":"error","details":"Request body timed out"}`), "application/json")
			return
		}
		if kind == bodyReadIncomplete {
			w.Header().Set("Connection", "close")
			h.send(w, r, http.StatusBadRequest, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
			return
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var payload map[string]any
		if err := dec.Decode(&payload); err != nil || payload == nil {
			h.send(w, r, http.StatusBadRequest, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
			return
		}
		rawIDs, ok := payload["identifiers"].([]any)
		if !ok || len(rawIDs) == 0 || len(rawIDs) > 75 {
			h.send(w, r, http.StatusBadRequest, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
			return
		}
		ids := make([]map[string]any, len(rawIDs))
		for i, item := range rawIDs {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				h.send(w, r, http.StatusBadRequest, []byte(`{"object":"error","details":"Bad identifiers"}`), "application/json")
				return
			}
			ids[i] = m
		}
		status, data, err := h.relay.ScryfallCollection(r.Context(), ids)
		if err != nil && status == http.StatusBadGateway {
			h.send(w, r, http.StatusBadGateway, []byte("Could not reach Scryfall"), "text/plain")
			return
		}
		h.send(w, r, status, data, "application/json")
		return
	}

	status, data, sfRoute, isErrObj, err := h.relay.ScryfallGet(r.Context(), subPath)
	if err != nil {
		h.send(w, r, http.StatusBadGateway, []byte("Could not reach Scryfall"), "text/plain")
		return
	}
	var extra [][2]string
	if status == http.StatusOK && !isErrObj {
		maxAge := "86400"
		if sfRoute == "/cards/search" || sfRoute == "/cards/autocomplete" {
			maxAge = "3600"
		}
		sum := sha256.Sum256(data)
		extra = [][2]string{
			{"Cache-Control", "private, max-age=" + maxAge},
			{"ETag", `"` + hex.EncodeToString(sum[:8]) + `"`},
		}
	}
	h.send(w, r, status, data, "application/json", extra...)
}

func (h *Handler) handleSym(w http.ResponseWriter, r *http.Request, name string) {
	body, validName, err := h.relay.Symbol(r.Context(), name)
	if !validName {
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return
	}
	if err != nil {
		h.send(w, r, http.StatusBadGateway, []byte("Could not reach Scryfall"), "text/plain")
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	if name == "index.json" {
		h.send(w, r, http.StatusOK, body, "application/json",
			[2]string{"ETag", etag},
			[2]string{"Cache-Control", "private, max-age=86400"},
		)
		return
	}
	h.send(w, r, http.StatusOK, body, "image/svg+xml",
		[2]string{"ETag", etag},
		[2]string{"Cache-Control", "private, max-age=2592000, immutable"},
		[2]string{"Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'"},
	)
}

func (h *Handler) handleDeck(w http.ResponseWriter, r *http.Request) {
	rawURL := r.URL.Query().Get("u")
	status, body, _ := h.relay.Deck(r.Context(), rawURL)
	var extra [][2]string
	if status == http.StatusOK {
		extra = [][2]string{{"Cache-Control", "private, max-age=300"}}
	}
	h.send(w, r, status, body, "application/json", extra...)
}

func (h *Handler) handleSuggest(w http.ResponseWriter, r *http.Request, slug string) {
	status, body, _ := h.relay.Suggestions(r.Context(), slug)
	if status == http.StatusNotFound {
		h.send(w, r, http.StatusNotFound, []byte("Not found"), "text/plain")
		return
	}
	var extra [][2]string
	if status == http.StatusOK {
		sum := sha256.Sum256(body)
		extra = [][2]string{
			{"Cache-Control", "private, max-age=86400"},
			{"ETag", `"` + hex.EncodeToString(sum[:8]) + `"`},
		}
	}
	h.send(w, r, status, body, "application/json", extra...)
}
