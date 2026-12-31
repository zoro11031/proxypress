// SPDX-License-Identifier: GPL-3.0-or-later

// Package config loads and validates runtime configuration from environment
// variables and CLI arguments.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPort = 8642
	DefaultHost = "127.0.0.1"

	MaxBody            = 256 * 1024
	MaxUpstream        = 20 * 1024 * 1024
	MaxURILen          = 4096
	MaxHeaders         = 64
	MaxRequestsPerConn = 100

	SessionDays               = 30
	AccountRememberDays       = 30
	AccountSessionHours       = 24
	AccountMaxSessionsPerUser = 32
	AccountMaxUsers           = 10000
	AccountPBKDF2Iters        = 310000
	AccountMaxStateBytes      = 16 * 1024 * 1024

	ShareTokenPattern = `[A-Za-z0-9_-]{32}`

	CardTTL   = 14 * 86400 * time.Second
	SearchTTL = 3 * 86400 * time.Second
	MPCTTL    = 2 * 86400 * time.Second
	SymbolTTL = 14 * 86400 * time.Second
	DeckTTL   = 1800 * time.Second

	MemCacheBytes  = 48 * 1024 * 1024
	DiskCacheFiles = 60000
)

var (
	publicHostRe = regexp.MustCompile(`^[A-Za-z0-9.:-]+$`)
	privateNets  = mustParsePrefixes(
		"127.0.0.0/8",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"::1/128",
		"fc00::/7",
	)
)

func mustParsePrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// ProxyTrust configures which reverse-proxy headers are trusted for client IP
// and HTTPS detection.
type ProxyTrust struct {
	Raw          string
	TrustPrivate bool
	TrustCF      bool
	Networks     []netip.Prefix
}

// ParseProxyTrust parses TRUST_PROXY values ("", "1"/"private", "cloudflare"/"cf",
// or comma-separated IPs/CIDRs).
func ParseProxyTrust(raw string) ProxyTrust {
	var pt ProxyTrust
	pt.Raw = strings.TrimSpace(raw)
	for _, part := range strings.Split(pt.Raw, ",") {
		tok := strings.ToLower(strings.TrimSpace(part))
		if tok == "" {
			continue
		}
		switch tok {
		case "1", "true", "yes", "private":
			pt.TrustPrivate = true
		case "cloudflare", "cf":
			pt.TrustPrivate = true
			pt.TrustCF = true
		default:
			if prefix, err := netip.ParsePrefix(tok); err == nil {
				pt.Networks = append(pt.Networks, prefix)
			} else if addr, err := netip.ParseAddr(tok); err == nil {
				addr = addr.Unmap()
				pt.Networks = append(pt.Networks, netip.PrefixFrom(addr, addr.BitLen()))
			}
		}
	}
	return pt
}

// IsTrustedProxyIP reports whether ipStr belongs to a configured trusted proxy.
func (pt ProxyTrust) IsTrustedProxyIP(ipStr string) bool {
	if !pt.TrustPrivate && len(pt.Networks) == 0 {
		return false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if pt.TrustPrivate {
		for _, netw := range privateNets {
			if netw.Contains(addr) {
				return true
			}
		}
	}
	for _, netw := range pt.Networks {
		if netw.Contains(addr) {
			return true
		}
	}
	return false
}

// BehindProxy reports whether remoteAddr's IP is a trusted reverse proxy.
func (pt ProxyTrust) BehindProxy(remoteAddr string) bool {
	return pt.IsTrustedProxyIP(ExtractPeerIP(remoteAddr))
}

// ClientIP resolves the effective client IP from remoteAddr and proxy headers.
func (pt ProxyTrust) ClientIP(remoteAddr string, headers http.Header) string {
	peer := ExtractPeerIP(remoteAddr)
	if !pt.IsTrustedProxyIP(peer) {
		return peer
	}
	if pt.TrustCF && headers != nil {
		cf := strings.TrimSpace(headers.Get("CF-Connecting-IP"))
		if cf != "" {
			if addr, err := netip.ParseAddr(cf); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	if headers != nil {
		if xff := strings.Join(headers.Values("X-Forwarded-For"), ","); xff != "" {
			var validHops []string
			for _, part := range strings.Split(xff, ",") {
				hop := strings.TrimSpace(part)
				if hop == "" {
					continue
				}
				if addr, err := netip.ParseAddr(hop); err == nil {
					validHops = append(validHops, addr.Unmap().String())
				}
			}
			for i := len(validHops) - 1; i >= 0; i-- {
				if !pt.IsTrustedProxyIP(validHops[i]) {
					return validHops[i]
				}
			}
			if len(validHops) > 0 {
				return validHops[0]
			}
		}
	}
	return peer
}

// IsHTTPS reports whether the request arrived over HTTPS via a trusted proxy.
func (pt ProxyTrust) IsHTTPS(remoteAddr string, headers http.Header) bool {
	if headers == nil || !pt.BehindProxy(remoteAddr) {
		return false
	}
	return headers.Get("X-Forwarded-Proto") == "https"
}

// ExtractPeerIP strips any port from remoteAddr and unmaps IPv4-mapped IPv6 addresses.
func ExtractPeerIP(remoteAddr string) string {
	s := strings.TrimSpace(remoteAddr)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().String()
	}
	return s
}

// FailureKey groups public IPv6 addresses by /64, the smallest block normally
// given to one network, so a client cannot reset its sign-in limit by changing
// address. IPv4, private and link-local addresses are returned unchanged.
func FailureKey(ipStr string) string {
	addr, err := netip.ParseAddr(ipStr)
	if err != nil {
		return ipStr
	}
	addr = addr.Unmap()
	if addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return ipStr
	}
	return netip.PrefixFrom(addr.WithZone(""), 64).Masked().String()
}

// IsLoopback reports whether ipStr is a loopback address.
func IsLoopback(ipStr string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

// Config holds all server configuration options.
type Config struct {
	AppDir              string
	Host                string
	Port                int
	NoBrowser           bool
	Desktop             bool
	ExitOnStdinEOF      bool
	Password            string
	BasicAuth           string
	AssetsDir           string
	CacheDir            string
	PublicURL           string
	UpscalerURL         string // Optional service from upscaler/. Empty turns card enhancement off.
	TrustProxy          ProxyTrust
	ShareStorageBytes   int64
	ShareDeckBytes      int64
	AccountStorageBytes int64
	MaxConnections      int
	MaxConnsPerIP       int
	SocketTimeout       time.Duration
	BodyReadTimeout     time.Duration
	RateLimitEnabled    bool
	RateLimitRPM        int
	RateLimitAPIRPM     int
	RateLimitAuthRPM    int
	RateLimitGlobalRPM  int
	DDoSBanSeconds      int
	DDoSBanStrikes      int
}

// Default returns a Config populated with default settings.
func Default() Config {
	appDir := detectAppDir()
	return Config{
		AppDir:              appDir,
		Host:                DefaultHost,
		Port:                DefaultPort,
		AssetsDir:           resolveRealOrAbs(filepath.Join(appDir, "assets")),
		CacheDir:            filepath.Join(appDir, "cache"),
		ShareStorageBytes:   20480 * 1048576,
		ShareDeckBytes:      1024 * 1048576,
		AccountStorageBytes: 2048 * 1048576,
		MaxConnections:      64,
		MaxConnsPerIP:       16,
		SocketTimeout:       15 * time.Second,
		BodyReadTimeout:     30 * time.Second,
		RateLimitEnabled:    true,
		RateLimitRPM:        600,
		RateLimitAPIRPM:     180,
		RateLimitAuthRPM:    40,
		RateLimitGlobalRPM:  3000,
		DDoSBanSeconds:      300,
		DDoSBanStrikes:      10,
	}
}

// Load reads configuration from getenv and CLI args (supporting positional [port],
// --port, --no-browser, --desktop, --exit-on-stdin-eof, --host, --app-dir,
// --assets-dir, and --cache-dir).
func Load(args []string, getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := Default()
	if envApp := strings.TrimSpace(getenv("PROXYPRESS_APP_DIR")); envApp != "" {
		cfg.AppDir = resolveRealOrAbs(envApp)
		cfg.AssetsDir = resolveRealOrAbs(filepath.Join(cfg.AppDir, "assets"))
		cfg.CacheDir = filepath.Join(cfg.AppDir, "cache")
	}

	if v := getenv("HOST"); v != "" {
		cfg.Host = v
	}
	if v := getenv("PORT"); v != "" {
		p, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || p < 0 || p > 65535 {
			return cfg, fmt.Errorf("invalid PORT %q", v)
		}
		cfg.Port = p
	}
	if getenv("NO_BROWSER") != "" {
		cfg.NoBrowser = true
	}
	if v := strings.ToLower(strings.TrimSpace(getenv("DESKTOP"))); v != "" {
		switch v {
		case "0", "false", "no", "off":
		default:
			cfg.Desktop = true
		}
	}
	cfg.Password = getenv("PASSWORD")
	cfg.BasicAuth = getenv("BASIC_AUTH")
	assetsDirSet := false
	cacheDirSet := false
	if v := getenv("ASSETS"); v != "" {
		cfg.AssetsDir = resolveRealOrAbs(v)
		assetsDirSet = true
	}
	if v := getenv("CACHE"); v != "" {
		cfg.CacheDir = v
		cacheDirSet = true
	}
	if v := getenv("PUBLIC_URL"); v != "" {
		cfg.PublicURL = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	cfg.UpscalerURL = strings.TrimSpace(getenv("UPSCALER_URL"))
	if v := getenv("TRUST_PROXY"); v != "" {
		cfg.TrustProxy = ParseProxyTrust(v)
	}

	cfg.ShareStorageBytes = int64(envInt(getenv, "SHARE_STORAGE_MB", 20480, 1)) * 1048576
	cfg.ShareDeckBytes = int64(envInt(getenv, "SHARE_DECK_MB", 1024, 1)) * 1048576
	cfg.AccountStorageBytes = int64(envInt(getenv, "ACCOUNT_STORAGE_MB", 2048, 1)) * 1048576

	cfg.MaxConnections = envInt(getenv, "MAX_CONNECTIONS", 64, 8)
	cfg.MaxConnsPerIP = envInt(getenv, "RATE_LIMIT_MAX_CONNS", 16, 1)
	cfg.SocketTimeout = time.Duration(envInt(getenv, "SOCKET_TIMEOUT", 15, 2)) * time.Second
	cfg.BodyReadTimeout = time.Duration(envInt(getenv, "BODY_READ_TIMEOUT", 30, 2)) * time.Second

	if v := strings.ToLower(strings.TrimSpace(getenv("RATE_LIMIT_ENABLED"))); v != "" {
		switch v {
		case "0", "false", "no", "off":
			cfg.RateLimitEnabled = false
		default:
			cfg.RateLimitEnabled = true
		}
	}
	cfg.RateLimitRPM = envInt(getenv, "RATE_LIMIT_RPM", 600, 1)
	cfg.RateLimitAPIRPM = envInt(getenv, "RATE_LIMIT_API_RPM", 180, 1)
	cfg.RateLimitAuthRPM = envInt(getenv, "RATE_LIMIT_AUTH_RPM", 40, 1)
	cfg.RateLimitGlobalRPM = envInt(getenv, "RATE_LIMIT_GLOBAL_RPM", 3000, 1)
	cfg.DDoSBanSeconds = envInt(getenv, "DDOS_BAN_SECONDS", 300, 0)
	cfg.DDoSBanStrikes = envInt(getenv, "DDOS_BAN_STRIKES", 10, 1)

	cliHostSet, err := cfg.parseArgs(args, assetsDirSet, cacheDirSet)
	if err != nil {
		return cfg, err
	}
	if cfg.Desktop {
		if !cliHostSet {
			cfg.Host = DefaultHost
		}
		cfg.NoBrowser = true
		cfg.RateLimitEnabled = false
		cfg.Password = ""
		cfg.BasicAuth = ""
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) parseArgs(args []string, assetsDirSet, cacheDirSet bool) (cliHostSet bool, err error) {
	takeValue := func(flagName string, i *int) (string, error) {
		if *i+1 >= len(args) {
			return "", fmt.Errorf("%s requires a value", flagName)
		}
		*i++
		return args[*i], nil
	}
	setPort := func(val string) error {
		p, perr := strconv.Atoi(val)
		if perr != nil || p < 0 || p > 65535 {
			return fmt.Errorf("invalid --port %q", val)
		}
		c.Port = p
		return nil
	}
	setAppDir := func(val string) error {
		if strings.TrimSpace(val) == "" {
			return errors.New("--app-dir requires a value")
		}
		c.AppDir = resolveRealOrAbs(val)
		if !assetsDirSet {
			c.AssetsDir = resolveRealOrAbs(filepath.Join(c.AppDir, "assets"))
		}
		if !cacheDirSet {
			c.CacheDir = filepath.Join(c.AppDir, "cache")
		}
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--no-browser":
			c.NoBrowser = true
		case arg == "--desktop":
			c.Desktop = true
		case arg == "--exit-on-stdin-eof":
			c.ExitOnStdinEOF = true
		case arg == "--port":
			val, verr := takeValue("--port", &i)
			if verr != nil {
				return cliHostSet, verr
			}
			if perr := setPort(val); perr != nil {
				return cliHostSet, perr
			}
		case strings.HasPrefix(arg, "--port="):
			if perr := setPort(strings.TrimPrefix(arg, "--port=")); perr != nil {
				return cliHostSet, perr
			}
		case arg == "--host":
			val, verr := takeValue("--host", &i)
			if verr != nil {
				return cliHostSet, verr
			}
			if strings.TrimSpace(val) == "" {
				return cliHostSet, errors.New("--host requires a value")
			}
			c.Host = val
			cliHostSet = true
		case strings.HasPrefix(arg, "--host="):
			val := strings.TrimPrefix(arg, "--host=")
			if strings.TrimSpace(val) == "" {
				return cliHostSet, errors.New("--host requires a value")
			}
			c.Host = val
			cliHostSet = true
		case arg == "--app-dir":
			val, verr := takeValue("--app-dir", &i)
			if verr != nil {
				return cliHostSet, verr
			}
			if aerr := setAppDir(val); aerr != nil {
				return cliHostSet, aerr
			}
		case strings.HasPrefix(arg, "--app-dir="):
			if aerr := setAppDir(strings.TrimPrefix(arg, "--app-dir=")); aerr != nil {
				return cliHostSet, aerr
			}
		case arg == "--assets-dir":
			val, verr := takeValue("--assets-dir", &i)
			if verr != nil {
				return cliHostSet, verr
			}
			if strings.TrimSpace(val) == "" {
				return cliHostSet, errors.New("--assets-dir requires a value")
			}
			c.AssetsDir = resolveRealOrAbs(val)
			assetsDirSet = true
		case strings.HasPrefix(arg, "--assets-dir="):
			val := strings.TrimPrefix(arg, "--assets-dir=")
			if strings.TrimSpace(val) == "" {
				return cliHostSet, errors.New("--assets-dir requires a value")
			}
			c.AssetsDir = resolveRealOrAbs(val)
			assetsDirSet = true
		case arg == "--cache-dir":
			val, verr := takeValue("--cache-dir", &i)
			if verr != nil {
				return cliHostSet, verr
			}
			if strings.TrimSpace(val) == "" {
				return cliHostSet, errors.New("--cache-dir requires a value")
			}
			c.CacheDir = val
			cacheDirSet = true
		case strings.HasPrefix(arg, "--cache-dir="):
			val := strings.TrimPrefix(arg, "--cache-dir=")
			if strings.TrimSpace(val) == "" {
				return cliHostSet, errors.New("--cache-dir requires a value")
			}
			c.CacheDir = val
			cacheDirSet = true
		case strings.HasPrefix(arg, "-"):
			return cliHostSet, fmt.Errorf("unknown flag %q", arg)
		default:
			p, perr := strconv.Atoi(arg)
			if perr != nil || p < 0 || p > 65535 {
				return cliHostSet, fmt.Errorf("invalid port argument %q", arg)
			}
			c.Port = p
		}
	}
	return cliHostSet, nil
}

// Validate checks configuration invariants.
func (c Config) Validate() error {
	if err := ValidatePublicURL(c.PublicURL); err != nil {
		return err
	}
	if c.BasicAuth != "" && !strings.Contains(c.BasicAuth, ":") {
		return errors.New("BASIC_AUTH must look like user:password")
	}
	return nil
}

// ValidatePublicURL validates PUBLIC_URL, requiring a bare http(s) origin.
func ValidatePublicURL(raw string) error {
	if raw == "" {
		return nil
	}
	if strings.ContainsAny(raw, "?#") {
		return errors.New("PUBLIC_URL must be an http(s) origin, such as https://proxy.example.com")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("PUBLIC_URL must be an http(s) origin, such as https://proxy.example.com")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("PUBLIC_URL must be an http(s) origin, such as https://proxy.example.com")
	}
	if !publicHostRe.MatchString(u.Hostname()) {
		return errors.New("PUBLIC_URL must have a valid domain or IP address")
	}
	if portStr := u.Port(); portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 0 || p > 65535 {
			return errors.New("PUBLIC_URL must have a valid port")
		}
	}
	return nil
}

// IsLocalHost reports whether host is a loopback bind target.
func IsLocalHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func envInt(getenv func(string) string, name string, fallback, minVal int) int {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if v < minVal {
		return minVal
	}
	return v
}

func detectAppDir() string {
	if cwd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(cwd, "proxy-press.html")); err == nil {
			return cwd
		}
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if _, err := os.Stat(filepath.Join(dir, "proxy-press.html")); err == nil {
			return dir
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "."
}

func resolveRealOrAbs(path string) string {
	if realPath, err := filepath.EvalSymlinks(path); err == nil {
		return realPath
	}
	if absPath, err := filepath.Abs(path); err == nil {
		return absPath
	}
	return path
}
