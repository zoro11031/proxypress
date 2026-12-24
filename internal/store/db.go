// SPDX-License-Identifier: GPL-3.0-or-later

// Package store manages SQLite persistence for shares, instance artwork, and
// user accounts/sessions/state with full schema and behavior parity to
// proxy-press-server.py.
package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"

	"proxypress/internal/config"
	"proxypress/internal/ratelimit"
)

// HTTPError maps storage validation, conflict, or quota errors to HTTP responses.
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string {
	return e.Message
}

func httpErr(status int, msg string) error {
	return &HTTPError{Status: status, Message: msg}
}

// Store owns lazy SQLite database handles and write serialization locks.
type Store struct {
	cfg           config.Config
	registrations *ratelimit.FailureTracker

	shareInitMu sync.Mutex
	shareDB     *sql.DB
	shareMu     sync.Mutex

	acctInitMu sync.Mutex
	acctDB     *sql.DB
	acctMu     sync.Mutex
}

// New creates a Store configured from cfg without opening SQLite files eagerly.
func New(cfg config.Config) *Store {
	return &Store{
		cfg:           cfg,
		registrations: ratelimit.NewFailureTracker(3600_000_000_000, 10, 100, ratelimit.MaxFailureIPs), // 3600s
	}
}

// Close closes any opened SQLite databases.
func (s *Store) Close() error {
	var firstErr error
	s.shareInitMu.Lock()
	if s.shareDB != nil {
		if err := s.shareDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.shareDB = nil
	}
	s.shareInitMu.Unlock()

	s.acctInitMu.Lock()
	if s.acctDB != nil {
		if err := s.acctDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.acctDB = nil
	}
	s.acctInitMu.Unlock()
	return firstErr
}

func (s *Store) getShareDB() (*sql.DB, error) {
	s.shareInitMu.Lock()
	defer s.shareInitMu.Unlock()
	if s.shareDB != nil {
		return s.shareDB, nil
	}
	if err := os.MkdirAll(s.cfg.CacheDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(s.cfg.CacheDir, "shares.sqlite3")
	isNew := fileMissingOrEmpty(dbPath)

	db, err := openSQLite(dbPath, isNew, 0o600)
	if err != nil {
		return nil, err
	}
	if err := migrateShareDB(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.shareDB = db
	return db, nil
}

func (s *Store) getAccountDB() (*sql.DB, error) {
	s.acctInitMu.Lock()
	defer s.acctInitMu.Unlock()
	if s.acctDB != nil {
		return s.acctDB, nil
	}
	if err := os.MkdirAll(s.cfg.CacheDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(s.cfg.CacheDir, "accounts.sqlite3")
	isNew := fileMissingOrEmpty(dbPath)

	db, err := openSQLite(dbPath, isNew, 0o600)
	if err != nil {
		return nil, err
	}
	if err := migrateAccountDB(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.acctDB = db
	return db, nil
}

func fileMissingOrEmpty(path string) bool {
	info, err := os.Stat(path)
	return err != nil || info.Size() == 0
}

func openSQLite(dbPath string, isNew bool, mode os.FileMode) (*sql.DB, error) {
	if isNew {
		f, err := os.OpenFile(dbPath, os.O_RDWR|os.O_CREATE, mode)
		if err == nil {
			_ = f.Close()
		}
	}
	// Tighten files left readable by earlier versions as well.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(dbPath+suffix, mode)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	// Single open connection in pool avoids intra-process SQLITE_BUSY and keeps PRAGMAs sticky.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	for _, p := range []string{
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
		"PRAGMA temp_store=MEMORY",
	} {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	if isNew {
		_, _ = db.Exec("PRAGMA auto_vacuum=INCREMENTAL")
	}
	_, _ = db.Exec("PRAGMA journal_mode=WAL")
	return db, nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func migrateShareDB(db *sql.DB) error {
	stmts := []string{
		"CREATE TABLE IF NOT EXISTS shares (id TEXT PRIMARY KEY, created INTEGER NOT NULL, document TEXT, name TEXT)",
		"CREATE TABLE IF NOT EXISTS share_images (hash TEXT PRIMARY KEY, mime TEXT NOT NULL, data BLOB NOT NULL, size INTEGER NOT NULL DEFAULT 0)",
		"CREATE TABLE IF NOT EXISTS share_refs (share TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE, image TEXT NOT NULL REFERENCES share_images(hash), PRIMARY KEY(share,image))",
		"CREATE TABLE IF NOT EXISTS instance_art (id INTEGER PRIMARY KEY, image TEXT NOT NULL REFERENCES share_images(hash), thumb TEXT REFERENCES share_images(hash), card TEXT NOT NULL, oracle TEXT NOT NULL, name TEXT NOT NULL, face TEXT NOT NULL, kind TEXT NOT NULL, search TEXT NOT NULL, bleed REAL NOT NULL, created INTEGER NOT NULL, UNIQUE(image,oracle,face))",
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}

	imgCols, err := tableColumns(db, "share_images")
	if err != nil {
		return err
	}
	if !imgCols["size"] {
		if _, err := db.Exec("ALTER TABLE share_images ADD COLUMN size INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		if _, err := db.Exec("UPDATE share_images SET size=length(data) WHERE size=0 AND length(data)>0"); err != nil {
			return err
		}
	}

	shareCols, err := tableColumns(db, "shares")
	if err != nil {
		return err
	}
	if !shareCols["name"] {
		if _, err := db.Exec("ALTER TABLE shares ADD COLUMN name TEXT"); err != nil {
			return err
		}
	}

	indexes := []string{
		"CREATE INDEX IF NOT EXISTS idx_share_refs_image ON share_refs(image)",
		"CREATE INDEX IF NOT EXISTS idx_instance_art_thumb ON instance_art(thumb) WHERE thumb IS NOT NULL",
		"CREATE INDEX IF NOT EXISTS idx_instance_art_kind_created ON instance_art(kind, created DESC, id DESC)",
		"CREATE INDEX IF NOT EXISTS idx_shares_draft_created ON shares(created) WHERE document IS NULL",
	}
	for _, idx := range indexes {
		if _, err := db.Exec(idx); err != nil {
			return err
		}
	}
	return nil
}

func migrateAccountDB(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE COLLATE NOCASE,
			password_hash TEXT NOT NULL,
			created INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_sessions (
			token_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			remember INTEGER NOT NULL DEFAULT 0,
			created INTEGER NOT NULL,
			expires INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_state (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			revision INTEGER NOT NULL DEFAULT 0,
			updated INTEGER NOT NULL,
			data TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_images (
			hash TEXT PRIMARY KEY,
			mime TEXT NOT NULL,
			data BLOB NOT NULL,
			size INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_image_refs (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			image TEXT NOT NULL REFERENCES account_images(hash),
			created INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (user_id, image)
		)`,
		"CREATE INDEX IF NOT EXISTS idx_account_sessions_user ON account_sessions(user_id)",
		"CREATE INDEX IF NOT EXISTS idx_account_sessions_expires ON account_sessions(expires)",
		"CREATE INDEX IF NOT EXISTS idx_account_image_refs_image ON account_image_refs(image)",
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}
