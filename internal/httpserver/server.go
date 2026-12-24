// SPDX-License-Identifier: GPL-3.0-or-later

package httpserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"proxypress/internal/config"
	"proxypress/internal/ratelimit"
)

type connCountKey struct{}

// BodyReadError classifies request body read failures to HTTP status codes.
type BodyReadError struct {
	Status  int
	Message string
}

// Server wraps Go's http.Server with connection caps, Slowloris/Slow-POST
// protections, URI/header limits, and keep-alive request caps.
type Server struct {
	cfg      config.Config
	rl       *ratelimit.RateLimiter
	httpSrv  *http.Server
	listener net.Listener
}

// NewServer builds a configured Server wrapping handler with connection and
// protocol safeguards.
func NewServer(cfg config.Config, rl *ratelimit.RateLimiter, handler http.Handler) *Server {
	s := &Server{
		cfg: cfg,
		rl:  rl,
	}
	s.httpSrv = &http.Server{
		Handler:           s.wrapHandler(handler),
		ReadHeaderTimeout: cfg.SocketTimeout,
		IdleTimeout:       cfg.SocketTimeout,
		MaxHeaderBytes:    1 << 20,
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			return context.WithValue(ctx, connCountKey{}, &atomic.Int64{})
		},
	}
	return s
}

// ListenAndServe binds cfg.Host:cfg.Port with ratelimit.ConnListener and serves HTTP.
func (s *Server) ListenAndServe() error {
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	rawLn, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(rawLn)
}

// Serve wraps rawLn with ratelimit.NewConnListener and serves HTTP until closed.
func (s *Server) Serve(rawLn net.Listener) error {
	ln := ratelimit.NewConnListener(rawLn, s.cfg, s.rl)
	s.listener = ln
	err := s.httpSrv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown gracefully stops accepting new connections and drains active requests.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpSrv.Shutdown(ctx)
}

// Close immediately closes the underlying server and listener.
func (s *Server) Close() error {
	return s.httpSrv.Close()
}

func (s *Server) wrapHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "ProxyPress")

		if cnt, ok := r.Context().Value(connCountKey{}).(*atomic.Int64); ok {
			if cnt.Add(1) >= config.MaxRequestsPerConn {
				w.Header().Set("Connection", "close")
			}
		}

		rc := http.NewResponseController(w)
		// Clear the previous response's deadline on a kept-alive connection.
		_ = rc.SetWriteDeadline(time.Time{})
		if r.ContentLength != 0 {
			// net/http drains unread bodies after the handler returns. Without a
			// deadline, a stalled sender would hold its connection slot forever.
			// Handlers that read the body set their own deadline.
			_ = rc.SetReadDeadline(time.Now().Add(s.cfg.BodyReadTimeout))
		}

		rawURI := r.RequestURI
		if rawURI == "" && r.URL != nil {
			rawURI = r.URL.RequestURI()
		}
		if len(rawURI) > config.MaxURILen {
			w.Header().Set("Connection", "close")
			http.Error(w, "Request-URI Too Long", http.StatusRequestURITooLong)
			return
		}

		hdrCount := 0
		if r.Host != "" {
			hdrCount++
		}
		for _, vals := range r.Header {
			hdrCount += len(vals)
		}
		if hdrCount > config.MaxHeaders {
			w.Header().Set("Connection", "close")
			http.Error(w, "Request Header Fields Too Large", http.StatusRequestHeaderFieldsTooLarge)
			return
		}

		next.ServeHTTP(w, r)
	})
}

const (
	responseWriteGrace  = 30 * time.Second
	minResponseBytesSec = 32 * 1024
)

// setResponseDeadline bounds how long a client may take to receive size bytes,
// so slow readers cannot hold connection slots indefinitely.
func setResponseDeadline(w http.ResponseWriter, size int) {
	allowed := responseWriteGrace + time.Duration(size)*time.Second/minResponseBytesSec
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(allowed))
}

type bodyReadKind int

const (
	bodyReadOK bodyReadKind = iota
	bodyReadTimeout
	bodyReadIncomplete
	bodyReadTooLarge
)

// startBodyDeadline limits how long the request body may take to arrive. Call the
// returned function only once the whole body has been read: after a failed read,
// net/http still drains the rest, and the deadline has to cover that too.
func startBodyDeadline(w http.ResponseWriter, timeout time.Duration) func() {
	rc := http.NewResponseController(w)
	if rc.SetReadDeadline(time.Now().Add(timeout)) != nil {
		return func() {}
	}
	return func() { _ = rc.SetReadDeadline(time.Time{}) }
}

func readLimitDeadline(w http.ResponseWriter, r *http.Request, limit int64, timeout time.Duration) ([]byte, bodyReadKind) {
	clearDeadline := startBodyDeadline(w, timeout)

	buf, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, bodyReadTimeout
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, bodyReadTimeout
		}
		return nil, bodyReadIncomplete
	}
	if int64(len(buf)) > limit {
		return nil, bodyReadTooLarge
	}
	clearDeadline()
	return buf, bodyReadOK
}

func readExactDeadline(w http.ResponseWriter, r *http.Request, length int64, timeout time.Duration) ([]byte, bodyReadKind) {
	if length == 0 {
		return []byte{}, bodyReadOK
	}
	clearDeadline := startBodyDeadline(w, timeout)

	buf := make([]byte, length)
	n, err := io.ReadFull(r.Body, buf)
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, bodyReadTimeout
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, bodyReadTimeout
		}
		return nil, bodyReadIncomplete
	}
	if int64(n) != length {
		return nil, bodyReadIncomplete
	}
	clearDeadline()
	return buf, bodyReadOK
}

// discardBody reads and drops a body that will be refused, so the client gets
// the response instead of a connection reset.
func discardBody(w http.ResponseWriter, r *http.Request, limit int64, timeout time.Duration) {
	clearDeadline := startBodyDeadline(w, timeout)
	n, err := io.Copy(io.Discard, io.LimitReader(r.Body, limit+1))
	if err != nil || n > limit {
		w.Header().Set("Connection", "close")
		return
	}
	clearDeadline()
}

func readBody(w http.ResponseWriter, r *http.Request, cfg config.Config, limit int64, tooLargeMsg string) ([]byte, *BodyReadError) {
	rawLen := strings.TrimSpace(r.Header.Get("Content-Length"))
	if rawLen == "" || len(r.TransferEncoding) > 0 {
		w.Header().Set("Connection", "close")
		return nil, &BodyReadError{
			Status:  http.StatusLengthRequired,
			Message: "Content-Length header is required.",
		}
	}
	length, err := strconv.ParseInt(rawLen, 10, 64)
	if err != nil || length < 0 {
		w.Header().Set("Connection", "close")
		return nil, &BodyReadError{
			Status:  http.StatusBadRequest,
			Message: "Invalid Content-Length header.",
		}
	}
	if length > limit {
		w.Header().Set("Connection", "close")
		return nil, &BodyReadError{
			Status:  http.StatusRequestEntityTooLarge,
			Message: tooLargeMsg,
		}
	}
	timeout := cfg.BodyReadTimeout
	if limit > config.MaxBody*4 {
		timeout *= 2
	}
	body, kind := readExactDeadline(w, r, length, timeout)
	switch kind {
	case bodyReadTimeout:
		w.Header().Set("Connection", "close")
		return nil, &BodyReadError{
			Status:  http.StatusRequestTimeout,
			Message: "Request body timed out. Try again.",
		}
	case bodyReadIncomplete:
		w.Header().Set("Connection", "close")
		return nil, &BodyReadError{
			Status:  http.StatusBadRequest,
			Message: "The upload was interrupted. Try again.",
		}
	}
	return body, nil
}
