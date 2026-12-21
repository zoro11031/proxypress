// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"proxypress/internal/auth"
	"proxypress/internal/cache"
	"proxypress/internal/config"
	"proxypress/internal/httpserver"
	"proxypress/internal/ratelimit"
	"proxypress/internal/relay"
	"proxypress/internal/store"
)

func openBrowser(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", targetURL)
	case "darwin":
		cmd = exec.Command("open", targetURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	default:
		return
	}
	_ = cmd.Start()
}

func main() {
	cfg, err := config.Load(os.Args[1:], os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if !cfg.Desktop {
		if cfg.Password != "" && cfg.BasicAuth != "" {
			fmt.Println("Both PASSWORD and BASIC_AUTH are set; PASSWORD takes precedence.")
		}
		if !config.IsLocalHost(cfg.Host) && cfg.Password == "" && cfg.BasicAuth == "" {
			fmt.Println("No login set: anyone who can reach this address can use it. Set PASSWORD to require one.")
		}
	}

	authMgr := auth.NewManager(cfg)
	if !cfg.Desktop {
		if _, err := authMgr.GetSecret(); err != nil {
			fmt.Fprintf(os.Stderr, "failed to initialize session secret: %v\n", err)
			os.Exit(1)
		}
	}

	rl := ratelimit.NewRateLimiter(cfg)
	c := cache.New(&cfg)
	st := store.New(cfg)
	defer func() { _ = st.Close() }()

	rel := relay.New(c)
	assets := httpserver.NewAssetManager(cfg)
	handler := httpserver.NewHandler(cfg, rl, authMgr, assets, st, rel)
	srv := httpserver.NewServer(cfg, rl, handler)

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to listen on %s: %v\n", addr, err)
		os.Exit(1)
	}

	actualPort := cfg.Port
	readyHost := cfg.Host
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
		if tcpAddr.IP != nil && !tcpAddr.IP.IsUnspecified() {
			readyHost = tcpAddr.IP.String()
		}
	}
	if readyHost == "" || readyHost == "0.0.0.0" || readyHost == "::" {
		readyHost = config.DefaultHost
	}

	if cfg.Desktop {
		fmt.Fprintf(os.Stdout, "PROXYPRESS_READY http://%s\n", net.JoinHostPort(readyHost, strconv.Itoa(actualPort)))
	} else {
		displayHost := cfg.Host
		if config.IsLocalHost(cfg.Host) || cfg.Host == "0.0.0.0" || cfg.Host == "::" || cfg.Host == "" {
			displayHost = "localhost"
		}
		serverURL := "http://" + net.JoinHostPort(displayHost, strconv.Itoa(actualPort)) + "/"
		mode := ""
		if cfg.Password != "" {
			mode = " (password page)"
		} else if cfg.BasicAuth != "" {
			mode = " (login required)"
		}
		fmt.Printf("Proxy Press running at %s%s  (Ctrl+C to stop)\n", serverURL, mode)

		if !cfg.NoBrowser {
			go openBrowser(serverURL)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if cfg.ExitOnStdinEOF {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
		}
		cancel()
		if err := <-serveErr; err != nil {
			fmt.Fprintf(os.Stderr, "server shutdown error: %v\n", err)
		}
	}
}
