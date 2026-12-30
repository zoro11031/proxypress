// SPDX-License-Identifier: GPL-3.0-or-later

// Package httpserver implements the HTTP transport, static asset serving,
// CSP/HTML injection, and route handlers for Proxy Press.
package httpserver

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"proxypress/internal/auth"
	"proxypress/internal/config"
)

const (
	OGDescription = "Turn a decklist into print-ready Magic proxies. Print at home with bleed and cut guides, or order from MakePlayingCards."
	LoginCSP      = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	JSPDFAsset    = "vendor/jspdf.umd.min.js"
)

const loginPageTemplate = `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>Proxy Press · Sign in</title>
<meta name="theme-color" content="#1d1e20"><!--head--><style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#1d1e20;color:#ecedef;font:14px/1.4 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
form{background:#232427;border:1px solid #3c3e43;border-radius:6px;padding:24px;width:min(340px,calc(100vw - 32px));box-sizing:border-box}
h1{font-size:18px;font-weight:600;margin:0 0 4px;display:flex;align-items:center;gap:8px}h1 span{color:#3daee9}p{color:#a8abb2;font-size:13px;margin:0 0 16px}
label{display:block;margin-bottom:6px;font-size:13px}input:focus-visible,button:focus-visible{outline:2px solid #7bcbf6;outline-offset:2px}input{width:100%;box-sizing:border-box;background:#17181a;border:1px solid #74777f;border-radius:3px;padding:9px 10px;color:inherit;font:inherit}
button{margin-top:12px;width:100%;background:#3daee9;color:#0c1a24;border:1px solid #3daee9;border-radius:3px;padding:9px;font:inherit;font-weight:700;cursor:pointer}
button:hover{background:#5bc0f2;border-color:#5bc0f2}
.rem{display:flex;align-items:center;gap:8px;margin:10px 0 0;font-size:13px;color:#a8abb2;cursor:pointer}
.rem input{width:auto;margin:0;accent-color:#3daee9}
.err{color:#ff9c95;font-size:13px;margin:10px 0 0}</style></head><body>
<form method="post" action="/login"><h1><img src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'%3E%3Cg transform='rotate%28-15 24 35%29'%3E%3Crect x='9' y='10' width='28' height='40' rx='3' fill='%235a5c61' stroke='%230F1115' stroke-width='1.2'/%3E%3C/g%3E%3Cg transform='rotate%28-6 29 34%29'%3E%3Crect x='15' y='10' width='28' height='40' rx='3' fill='%233c3e43' stroke='%230F1115' stroke-width='1.2'/%3E%3C/g%3E%3Cg transform='rotate%285 36 33%29'%3E%3Crect x='23' y='11' width='28' height='41' rx='3' fill='%231d1e20' stroke='%230F1115' stroke-width='1.2'/%3E%3Crect x='25.5' y='13.5' width='23' height='36' rx='2' fill='none' stroke='%233daee9' stroke-width='1.8'/%3E%3Cpath d='M 32 21 H 38 C 42.5 21 44.5 23 44.5 26.5 C 44.5 30 42.5 31.8 38 31.8 H 35 V 38.5 H 37 V 40 H 30.5 V 38.5 H 32 V 22.5 H 30.5 V 21 Z M 35 23 V 29.8 H 37.8 C 40.5 29.8 41.8 28.5 41.8 26.5 C 41.8 24.5 40.5 23 37.8 23 Z' fill='%23EDF7F8'/%3E%3C/g%3E%3C/svg%3E" alt="" width="24" height="24">Proxy<span>Press</span></h1><p>Enter the password to continue.</p>
<input type="text" name="username" value="user" autocomplete="username" style="display:none" aria-hidden="true" tabindex="-1">
<input type="hidden" name="remember_present" value="1"><!--share-->
<label for="password">Password</label>
<input id="password" type="password" name="password" autocomplete="current-password" aria-label="Password" autofocus required>
<label class="rem"><input type="checkbox" name="remember" value="1" checked> Remember me</label>
<button type="submit">Sign in</button><!--err--></form></body></html>`

var (
	bundledAssetRe = regexp.MustCompile(`^(?:studio3/(?:borderless/)?[^/]+\.(?:json|studio3)|vendor/fonts/[^/]+\.woff2)$`)
	scriptTagRe    = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	faviconLinkRe  = regexp.MustCompile(`<link rel="icon"[^>]*>`)

	assetTypes = map[string]string{
		".ttf":     "font/ttf",
		".otf":     "font/otf",
		".woff":    "font/woff",
		".woff2":   "font/woff2",
		".png":     "image/png",
		".jpg":     "image/jpeg",
		".jpeg":    "image/jpeg",
		".svg":     "image/svg+xml",
		".studio3": "application/octet-stream",
		".json":    "application/json",
		".js":      "application/javascript; charset=utf-8",
		"":         "text/plain; charset=utf-8",
	}
)

type pageCacheKey struct {
	mtimeNS   int64
	host      string
	https     bool
	publicURL string
}

type pageCacheEntry struct {
	key  pageCacheKey
	body []byte
	csp  string
	etag string
}

type ogCacheKey struct {
	mtimeNS int64
	size    int64
}

type frameManifestItem struct {
	Name  string   `json:"name"`
	Files []string `json:"files"`
	Style string   `json:"style,omitempty"`
}

type assetManifestPayload struct {
	Fonts  []string            `json:"fonts"`
	Frames []frameManifestItem `json:"frames"`
}

// AssetManager serves proxy-press.html, og.png, asset manifests, and static assets
// with mtime-based cache invalidation and path-traversal protection.
type AssetManager struct {
	appDir    string
	assetsDir string
	publicURL string
	pagePath  string
	ogPath    string

	pageMu    sync.Mutex
	pageCache []pageCacheEntry

	ogMu    sync.Mutex
	ogKey   ogCacheKey
	ogBody  []byte
	ogETag  string
	ogValid bool

	manifestMu   sync.Mutex
	manifestSig  string
	manifestBody []byte
	manifestETag string

	gzipMu sync.Mutex
	gzips  map[string]gzipEntry
}

type gzipEntry struct {
	sum  [sha256.Size]byte
	body []byte
}

// Gzipped returns body compressed, keeping the result for name until its
// content changes. Only the page, the manifest and files under assets reach this.
func (am *AssetManager) Gzipped(name string, body []byte) []byte {
	sum := sha256.Sum256(body)
	am.gzipMu.Lock()
	entry, ok := am.gzips[name]
	am.gzipMu.Unlock()
	if ok && entry.sum == sum {
		return entry.body
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(body)
	_ = zw.Close()

	am.gzipMu.Lock()
	defer am.gzipMu.Unlock()
	if am.gzips == nil || len(am.gzips) >= 64 {
		am.gzips = map[string]gzipEntry{}
	}
	am.gzips[name] = gzipEntry{sum: sum, body: buf.Bytes()}
	return buf.Bytes()
}

// NewAssetManager constructs an AssetManager from cfg.
func NewAssetManager(cfg config.Config) *AssetManager {
	appDir := resolvePathOrAbs(cfg.AppDir)
	assetsDir := resolvePathOrAbs(cfg.AssetsDir)
	return &AssetManager{
		appDir:    appDir,
		assetsDir: assetsDir,
		publicURL: cfg.PublicURL,
		pagePath:  filepath.Join(appDir, "proxy-press.html"),
		ogPath:    filepath.Join(appDir, "og.png"),
	}
}

func resolvePathOrAbs(p string) string {
	if realPath, err := filepath.EvalSymlinks(p); err == nil {
		return realPath
	}
	if absPath, err := filepath.Abs(p); err == nil {
		return absPath
	}
	return p
}

// IsBundledAsset reports whether rel identifies a runtime-bundled asset path
// that may be served publicly and falls back from runtime-assets/ to assets/.
func IsBundledAsset(rel string) bool {
	if slices.Contains(strings.Split(rel, "/"), "..") {
		return false
	}
	return rel == JSPDFAsset || bundledAssetRe.MatchString(rel)
}

// PageCSP computes the Content-Security-Policy header for proxy-press.html
// using SHA-256 hashes of every inline <script> block.
func (am *AssetManager) PageCSP(pageBytes []byte) string {
	matches := scriptTagRe.FindAllSubmatch(pageBytes, -1)
	hashes := make([]string, 0, len(matches))
	for _, m := range matches {
		sum := sha256.Sum256(m[1])
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	connectSrc := "connect-src 'self' data: blob: https://api.scryfall.com https://cards.scryfall.io https://img.mpcautofill.com https://cdn.mpcautofill.com"
	if am.publicURL != "" {
		connectSrc += " " + am.publicURL
	}
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self' " + strings.Join(hashes, " "),
		// PDF export builds its image workers from functions in the page.
		"worker-src blob:",
		"style-src 'self' 'unsafe-inline'",
		"font-src 'self'",
		"img-src 'self' data: blob: https://cards.scryfall.io https://svgs.scryfall.io https://img.mpcautofill.com https://cdn.mpcautofill.com",
		connectSrc,
		"object-src 'none'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

// PreviewTags renders Open Graph and Twitter card meta tags for the given Host and scheme.
func (am *AssetManager) PreviewTags(host string, isHTTPS bool) string {
	safeHost := auth.ValidHost(host)
	base := ""
	if safeHost != "" {
		scheme := "http"
		if isHTTPS {
			scheme = "https"
		}
		base = scheme + "://" + safeHost
	}
	tags := [][2]string{
		{"og:type", "website"},
		{"og:site_name", "Proxy Press"},
		{"og:title", "Proxy Press"},
		{"og:description", OGDescription},
		{"og:image", base + "/og.png"},
		{"og:image:width", "1200"},
		{"og:image:height", "630"},
		{"og:url", base + "/"},
	}
	var b strings.Builder
	for i, t := range tags {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, `<meta property="%s" content="%s">`, t[0], t[1])
	}
	fmt.Fprintf(&b, "\n<meta name=\"description\" content=\"%s\">\n<meta name=\"twitter:card\" content=\"summary_large_image\">", OGDescription)
	return b.String()
}

// PageResponse returns the rendered proxy-press.html body, CSP header, and ETag,
// caching up to 8 variants keyed on file mtime, sanitized Host, HTTPS flag, and PUBLIC_URL.
func (am *AssetManager) PageResponse(host string, isHTTPS bool) ([]byte, string, string, error) {
	safeHost := auth.ValidHost(host)
	st, err := os.Stat(am.pagePath)
	if err != nil {
		return nil, "", "", err
	}
	key := pageCacheKey{
		mtimeNS:   st.ModTime().UnixNano(),
		host:      safeHost,
		https:     isHTTPS,
		publicURL: am.publicURL,
	}

	am.pageMu.Lock()
	for _, entry := range am.pageCache {
		if entry.key == key {
			am.pageMu.Unlock()
			return entry.body, entry.csp, entry.etag, nil
		}
	}
	am.pageMu.Unlock()

	raw, err := os.ReadFile(am.pagePath)
	if err != nil {
		return nil, "", "", err
	}
	csp := am.PageCSP(raw)
	preview := am.PreviewTags(safeHost, isHTTPS)
	body := bytes.Replace(raw, []byte("</title>"), []byte("</title>\n"+preview), 1)
	metaTag := `<meta name="public-url" content="` + html.EscapeString(am.publicURL) + `"></head>`
	body = bytes.Replace(body, []byte("</head>"), []byte(metaTag), 1)
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	am.pageMu.Lock()
	defer am.pageMu.Unlock()
	for _, entry := range am.pageCache {
		if entry.key == key {
			return entry.body, entry.csp, entry.etag, nil
		}
	}
	if len(am.pageCache) >= 8 {
		am.pageCache = am.pageCache[1:]
	}
	am.pageCache = append(am.pageCache, pageCacheEntry{
		key:  key,
		body: body,
		csp:  csp,
		etag: etag,
	})
	return body, csp, etag, nil
}

// ClearPageCache resets the in-memory proxy-press.html response cache.
func (am *AssetManager) ClearPageCache() {
	am.pageMu.Lock()
	am.pageCache = nil
	am.pageMu.Unlock()
}

// OGImageData returns og.png bytes and ETag, invalidating when mtime or size changes.
func (am *AssetManager) OGImageData() ([]byte, string, bool) {
	st, err := os.Stat(am.ogPath)
	if err != nil {
		return nil, "", false
	}
	sig := ogCacheKey{mtimeNS: st.ModTime().UnixNano(), size: st.Size()}

	am.ogMu.Lock()
	if am.ogValid && am.ogKey == sig {
		body, etag := am.ogBody, am.ogETag
		am.ogMu.Unlock()
		return body, etag, true
	}
	am.ogMu.Unlock()

	body, err := os.ReadFile(am.ogPath)
	if err != nil {
		return nil, "", false
	}
	etag := fmt.Sprintf(`"%x-%x"`, st.ModTime().Unix(), st.Size())

	am.ogMu.Lock()
	am.ogKey = sig
	am.ogBody = body
	am.ogETag = etag
	am.ogValid = true
	am.ogMu.Unlock()
	return body, etag, true
}

// LoginPage renders the site password prompt HTML with Open Graph tags and favicon.
// A valid shareToken is carried through the form so signing in returns to that deck.
func (am *AssetManager) LoginPage(host string, isHTTPS bool, errHTML, shareToken string) []byte {
	icon := ""
	if f, err := os.Open(am.pagePath); err == nil {
		buf := make([]byte, 8192)
		n, _ := f.Read(buf)
		_ = f.Close()
		if n > 0 {
			icon = faviconLinkRe.FindString(string(buf[:n]))
		}
	}
	page := strings.Replace(loginPageTemplate, "<!--err-->", errHTML, 1)
	if shareTokenRe.MatchString(shareToken) {
		page = strings.Replace(page, "<!--share-->", `<input type="hidden" name="share" value="`+shareToken+`">`, 1)
	}
	page = strings.Replace(page, "<!--head-->", am.PreviewTags(host, isHTTPS)+icon, 1)
	return []byte(page)
}

func manifestSignature(fontDir, frameDir string) string {
	var b strings.Builder
	for _, d := range []string{fontDir, frameDir} {
		var mtime int64
		if st, err := os.Stat(d); err == nil {
			mtime = st.ModTime().UnixNano()
		}
		fmt.Fprintf(&b, "%s:%d|", d, mtime)
	}
	if entries, err := os.ReadDir(frameDir); err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			d := filepath.Join(frameDir, name)
			st, err := os.Stat(d)
			if err != nil || !st.IsDir() {
				continue
			}
			var styleMtime int64
			if sst, err := os.Stat(filepath.Join(d, "style")); err == nil {
				styleMtime = sst.ModTime().UnixNano()
			}
			fmt.Fprintf(&b, "%s:%d:%d|", name, st.ModTime().UnixNano(), styleMtime)
		}
	}
	return b.String()
}

// AssetManifestData builds and caches /assets/manifest.json with nested frame style mtime tracking.
func (am *AssetManager) AssetManifestData() ([]byte, string) {
	fontDir := filepath.Join(am.assetsDir, "fonts")
	frameDir := filepath.Join(am.assetsDir, "frames")
	sig := manifestSignature(fontDir, frameDir)

	am.manifestMu.Lock()
	if am.manifestBody != nil && am.manifestSig == sig {
		body, etag := am.manifestBody, am.manifestETag
		am.manifestMu.Unlock()
		return body, etag
	}
	am.manifestMu.Unlock()

	fonts := []string{}
	if entries, err := os.ReadDir(fontDir); err == nil {
		for _, e := range entries {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			switch ext {
			case ".ttf", ".otf", ".woff", ".woff2":
				fonts = append(fonts, e.Name())
			}
		}
		sort.Strings(fonts)
	}

	frames := []frameManifestItem{}
	if entries, err := os.ReadDir(frameDir); err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			d := filepath.Join(frameDir, name)
			stylePath := filepath.Join(d, "style")
			if st, err := os.Stat(stylePath); err == nil && st.Mode().IsRegular() {
				files := []string{}
				if subEntries, err := os.ReadDir(d); err == nil {
					for _, se := range subEntries {
						if fst, err := os.Stat(filepath.Join(d, se.Name())); err == nil && fst.Mode().IsRegular() {
							files = append(files, se.Name())
						}
					}
					sort.Strings(files)
				}
				item := frameManifestItem{Name: name, Files: files}
				if rawStyle, err := os.ReadFile(stylePath); err == nil {
					item.Style = strings.ToValidUTF8(string(rawStyle), "\uFFFD")
				}
				frames = append(frames, item)
			}
		}
	}

	body, _ := json.Marshal(assetManifestPayload{Fonts: fonts, Frames: frames})
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	am.manifestMu.Lock()
	am.manifestSig = sig
	am.manifestBody = body
	am.manifestETag = etag
	am.manifestMu.Unlock()
	return body, etag
}

// AssetPath safely resolves a /assets/<rel> URL path to a regular file and MIME type,
// enforcing symlink-safe containment inside runtime-assets/ or assets/.
func (am *AssetManager) AssetPath(route string) (fullPath string, contentType string, ok bool) {
	if !strings.HasPrefix(route, "/assets/") {
		return "", "", false
	}
	rel, err := url.PathUnescape(route[len("/assets/"):])
	if err != nil || rel == "" || strings.ContainsRune(rel, '\x00') || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "", "", false
	}

	var roots []string
	if IsBundledAsset(rel) {
		roots = []string{
			filepath.Join(am.appDir, "runtime-assets"),
			filepath.Join(am.appDir, "assets"),
		}
	} else {
		roots = []string{am.assetsDir}
	}

	relNative := filepath.FromSlash(rel)
	for _, root := range roots {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		joined := filepath.Join(realRoot, relNative)
		full, err := filepath.EvalSymlinks(joined)
		if err != nil {
			continue
		}
		if !strings.HasPrefix(full, realRoot+string(filepath.Separator)) {
			continue
		}
		st, err := os.Stat(full)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(full))
		ctype, exists := assetTypes[ext]
		if exists && (ext != "" || filepath.Base(full) == "style") {
			return full, ctype, true
		}
	}
	return "", "", false
}
