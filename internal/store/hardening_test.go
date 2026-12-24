// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"proxypress/internal/config"
)

func TestShareDBIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not report Unix permission bits")
	}
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	path := filepath.Join(cfg.CacheDir, "shares.sqlite3")
	check := func(when string) {
		t.Helper()
		st := New(cfg)
		defer st.Close()
		if _, err := st.CreateDraftShare(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, suffix := range []string{"", "-wal", "-shm"} {
			info, err := os.Stat(path + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("%s: shares.sqlite3%s is %v, want 0600", when, suffix, info.Mode().Perm())
			}
		}
	}
	check("new database")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	check("existing 0644 database")
}

// Sign-ins that verify the old password while it is being changed must not
// leave a usable session behind.
func TestPasswordChangeRevokesInFlightSignIns(t *testing.T) {
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	st := New(cfg)
	defer st.Close()
	ctx := context.Background()
	_, tok, err := st.RegisterAccount(ctx, "Alice", "old-password", false, "")
	if err != nil {
		t.Fatal(err)
	}
	acct, _, err := st.CurrentAccount(ctx, tok)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var tokens []string
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, tk, err := st.LoginAccount(ctx, "Alice", "old-password", false, ""); err == nil {
					mu.Lock()
					tokens = append(tokens, tk)
					mu.Unlock()
				}
			}
		})
	}
	time.Sleep(200 * time.Millisecond)
	err = st.ChangePassword(ctx, acct, "old-password", "new-password")
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tokens {
		if a, _, err := st.CurrentAccount(ctx, tk); err != nil || a != nil {
			t.Fatalf("session created with the old password survived the change (err=%v)", err)
		}
	}
}
