// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"proxypress/internal/auth"
	"proxypress/internal/config"
)

// Account represents an authenticated user and active session row.
type Account struct {
	ID        int64
	Username  string
	Created   int64
	Remember  bool
	Expires   int64
	TokenHash string
}

// AccountUser is the public user object returned by /account/* endpoints.
type AccountUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Created  int64  `json:"created"`
}

// AccountMeResponse matches GET /account/me, POST /account/register, and POST /account/login.
type AccountMeResponse struct {
	AccountsEnabled bool         `json:"accountsEnabled"`
	Authenticated   bool         `json:"authenticated"`
	User            *AccountUser `json:"user,omitempty"`
	Remember        *bool        `json:"remember,omitempty"`
	Expires         *int64       `json:"expires,omitempty"`
	HasData         *bool        `json:"hasData,omitempty"`
	Revision        *int         `json:"revision,omitempty"`
	Updated         *int64       `json:"updated,omitempty"`
	DeckCount       *int         `json:"deckCount,omitempty"`
}

// AccountStateResponse matches GET /account/state.
type AccountStateResponse struct {
	Revision int             `json:"revision"`
	Updated  *int64          `json:"updated"`
	State    json.RawMessage `json:"state"`
}

// AccountConflict carries revision metadata for 409 conflicts on POST /account/state.
type AccountConflict struct {
	Message  string `json:"message"`
	Revision int    `json:"revision"`
	Updated  *int64 `json:"updated"`
}

// TooManyRegistrations reports whether ip or global registration limits are exceeded.
func (s *Store) TooManyRegistrations(ip string) bool {
	return s.registrations.TooMany(ip)
}

// RecordRegistration records a successful account registration for ip.
func (s *Store) RecordRegistration(ip string) {
	s.registrations.Record(ip)
}

func tokenHashHex(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func pruneAccountDataTx(ctx context.Context, tx *sql.Tx, now int64, userID *int64, keepHashes map[string]bool) error {
	r1, err := tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE expires <= ?", now)
	if err != nil {
		return err
	}
	var c2Count int64
	if userID != nil && keepHashes != nil {
		cutoff := now - 300
		rows, err := tx.QueryContext(ctx, "SELECT image FROM account_image_refs WHERE user_id=? AND created < ?", *userID, cutoff)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				_ = rows.Close()
				return err
			}
			if !keepHashes[h] {
				stale = append(stale, h)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		for _, h := range stale {
			r2, err := tx.ExecContext(ctx, "DELETE FROM account_image_refs WHERE user_id=? AND image=?", *userID, h)
			if err != nil {
				return err
			}
			n, _ := r2.RowsAffected()
			c2Count += n
		}
	}
	r3, err := tx.ExecContext(ctx,
		"DELETE FROM account_images WHERE NOT EXISTS (SELECT 1 FROM account_image_refs WHERE account_image_refs.image=account_images.hash)")
	if err != nil {
		return err
	}
	n1, _ := r1.RowsAffected()
	n3, _ := r3.RowsAffected()
	if n1+c2Count+n3 > 0 {
		_, _ = tx.ExecContext(ctx, "PRAGMA incremental_vacuum(64)")
	}
	return nil
}

func createAccountSessionTx(ctx context.Context, tx *sql.Tx, userID int64, remember bool, prevToken string, now int64) (rawToken string, expires int64, err error) {
	ttl := int64(config.AccountSessionHours * 3600)
	if remember {
		ttl = int64(config.AccountRememberDays * 86400)
	}
	expires = now + ttl
	var rawBytes [32]byte
	if _, err = rand.Read(rawBytes[:]); err != nil {
		return "", 0, err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(rawBytes[:])
	tHash := tokenHashHex(rawToken)

	if prevToken != "" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE token_hash=?", tokenHashHex(prevToken)); err != nil {
			return "", 0, err
		}
	}
	remInt := 0
	if remember {
		remInt = 1
	}
	if _, err = tx.ExecContext(ctx,
		"INSERT INTO account_sessions (token_hash, user_id, remember, created, expires) VALUES (?,?,?,?,?)",
		tHash, userID, remInt, now, expires,
	); err != nil {
		return "", 0, err
	}
	if _, err = tx.ExecContext(ctx,
		"DELETE FROM account_sessions WHERE user_id=? AND token_hash NOT IN ("+
			"SELECT token_hash FROM account_sessions WHERE user_id=? ORDER BY created DESC LIMIT ?)",
		userID, userID, config.AccountMaxSessionsPerUser,
	); err != nil {
		return "", 0, err
	}
	return rawToken, expires, nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func buildAccountMePayload(ctx context.Context, q queryRower, acct *Account) (*AccountMeResponse, error) {
	var rev int
	var updated int64
	var deckCount sql.NullInt64
	err := q.QueryRowContext(ctx,
		"SELECT revision, updated, json_array_length(data, '$.decks') FROM account_state WHERE user_id=?",
		acct.ID,
	).Scan(&rev, &updated, &deckCount)

	hasData := false
	revOut := 0
	var updPtr *int64
	decks := 0
	if err == nil {
		hasData = true
		revOut = rev
		u := updated
		updPtr = &u
		if deckCount.Valid {
			decks = int(deckCount.Int64)
		}
	} else if err != sql.ErrNoRows {
		return nil, err
	}
	rem := acct.Remember
	exp := acct.Expires
	return &AccountMeResponse{
		AccountsEnabled: true,
		Authenticated:   true,
		User: &AccountUser{
			ID:       acct.ID,
			Username: acct.Username,
			Created:  acct.Created,
		},
		Remember:  &rem,
		Expires:   &exp,
		HasData:   &hasData,
		Revision:  &revOut,
		Updated:   updPtr,
		DeckCount: &decks,
	}, nil
}

// CurrentAccount resolves rawToken from pp_account cookie.
// If rawToken is non-empty and invalid/expired, stale is true.
func (s *Store) CurrentAccount(ctx context.Context, rawToken string) (*Account, bool, error) {
	if rawToken == "" {
		return nil, false, nil
	}
	db, err := s.getAccountDB()
	if err != nil {
		return nil, false, err
	}
	var acct Account
	var rememberInt int
	err = db.QueryRowContext(ctx,
		"SELECT u.id, u.username, u.created, s.remember, s.expires, s.token_hash "+
			"FROM account_sessions s JOIN users u ON u.id = s.user_id "+
			"WHERE s.token_hash=? AND s.expires > ?",
		tokenHashHex(rawToken), time.Now().Unix(),
	).Scan(&acct.ID, &acct.Username, &acct.Created, &rememberInt, &acct.Expires, &acct.TokenHash)
	if err == sql.ErrNoRows {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	acct.Remember = rememberInt != 0
	return &acct, false, nil
}

// GetAccountMe returns the /account/me payload for an authenticated account.
func (s *Store) GetAccountMe(ctx context.Context, acct *Account) (*AccountMeResponse, error) {
	db, err := s.getAccountDB()
	if err != nil {
		return nil, err
	}
	return buildAccountMePayload(ctx, db, acct)
}

// GetAccountState returns the stored JSON state and revision for userID.
func (s *Store) GetAccountState(ctx context.Context, userID int64) (*AccountStateResponse, error) {
	db, err := s.getAccountDB()
	if err != nil {
		return nil, err
	}
	var rev int
	var updated int64
	var raw string
	err = db.QueryRowContext(ctx, "SELECT revision, updated, data FROM account_state WHERE user_id=?", userID).Scan(&rev, &updated, &raw)
	if err == sql.ErrNoRows {
		return &AccountStateResponse{Revision: 0, Updated: nil, State: json.RawMessage("null")}, nil
	}
	if err != nil {
		return nil, err
	}
	stateRaw := json.RawMessage("null")
	if json.Valid([]byte(raw)) {
		stateRaw = json.RawMessage(raw)
	}
	return &AccountStateResponse{
		Revision: rev,
		Updated:  &updated,
		State:    stateRaw,
	}, nil
}

// GetAccountImage retrieves an image/font owned by userID.
func (s *Store) GetAccountImage(ctx context.Context, userID int64, digest string) (mime string, data []byte, found bool, err error) {
	db, err := s.getAccountDB()
	if err != nil {
		return "", nil, false, err
	}
	err = db.QueryRowContext(ctx,
		"SELECT i.mime, i.data FROM account_images i "+
			"JOIN account_image_refs r ON r.image = i.hash "+
			"WHERE r.user_id=? AND i.hash=?",
		userID, digest,
	).Scan(&mime, &data)
	if err == sql.ErrNoRows {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return mime, data, true, nil
}

// RegisterAccount creates a new user account and session.
func (s *Store) RegisterAccount(ctx context.Context, username, password string, remember bool, prevToken string) (*AccountMeResponse, string, error) {
	if !auth.ValidUsername(username) {
		return nil, "", httpErr(http.StatusBadRequest, "Username must be 2–32 characters using letters, numbers, dots, hyphens, or underscores.")
	}
	if !auth.ValidPassword(password) {
		return nil, "", httpErr(http.StatusBadRequest, "Password must be 8–128 characters long.")
	}
	pwHash, err := auth.HashPassword(password)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().Unix()

	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	db, err := s.getAccountDB()
	if err != nil {
		return nil, "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback() }()

	if err := pruneAccountDataTx(ctx, tx, now, nil, nil); err != nil {
		return nil, "", err
	}
	var exists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM users WHERE username=?", username).Scan(&exists)
	if err == nil {
		return nil, "", httpErr(http.StatusConflict, "That username is already taken.")
	} else if err != sql.ErrNoRows {
		return nil, "", err
	}

	var userCount int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		return nil, "", err
	}
	if userCount >= config.AccountMaxUsers {
		return nil, "", httpErr(http.StatusConflict, "Account registration limit reached on this server.")
	}

	res, err := tx.ExecContext(ctx, "INSERT INTO users (username, password_hash, created) VALUES (?,?,?)", username, pwHash, now)
	if err != nil {
		return nil, "", err
	}
	userID, err := res.LastInsertId()
	if err != nil {
		return nil, "", err
	}
	rawToken, expires, err := createAccountSessionTx(ctx, tx, userID, remember, prevToken, now)
	if err != nil {
		return nil, "", err
	}
	acct := &Account{
		ID:       userID,
		Username: username,
		Created:  now,
		Remember: remember,
		Expires:  expires,
	}
	resp, err := buildAccountMePayload(ctx, tx, acct)
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	return resp, rawToken, nil
}

// LoginAccount authenticates username/password with constant-time dummy fallback.
func (s *Store) LoginAccount(ctx context.Context, username, password string, remember bool, prevToken string) (*AccountMeResponse, string, error) {
	if len([]rune(password)) > 128 {
		return nil, "", httpErr(http.StatusUnauthorized, "Wrong username or password.")
	}

	db, err := s.getAccountDB()
	if err != nil {
		return nil, "", err
	}
	var userID, created int64
	var canonicalName, storedHash string
	err = db.QueryRowContext(ctx, "SELECT id, username, password_hash, created FROM users WHERE username=?", strings.TrimSpace(username)).
		Scan(&userID, &canonicalName, &storedHash, &created)
	found := err == nil
	if err != nil && err != sql.ErrNoRows {
		return nil, "", err
	}
	hashToCheck := auth.DummyPasswordHash
	if found {
		hashToCheck = storedHash
	}
	if !auth.VerifyPassword(password, hashToCheck) || !found {
		return nil, "", httpErr(http.StatusUnauthorized, "Wrong username or password.")
	}

	now := time.Now().Unix()
	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback() }()

	if err := pruneAccountDataTx(ctx, tx, now, nil, nil); err != nil {
		return nil, "", err
	}
	// The password may have changed while the old hash was being verified.
	var currentHash string
	err = tx.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id=?", userID).Scan(&currentHash)
	if err == sql.ErrNoRows || (err == nil && currentHash != storedHash) {
		return nil, "", httpErr(http.StatusUnauthorized, "Wrong username or password.")
	}
	if err != nil {
		return nil, "", err
	}
	rawToken, expires, err := createAccountSessionTx(ctx, tx, userID, remember, prevToken, now)
	if err != nil {
		return nil, "", err
	}
	acct := &Account{
		ID:       userID,
		Username: canonicalName,
		Created:  created,
		Remember: remember,
		Expires:  expires,
	}
	resp, err := buildAccountMePayload(ctx, tx, acct)
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	return resp, rawToken, nil
}

// LogoutAccount deletes the current session (or all sessions for the user if revokeAll).
func (s *Store) LogoutAccount(ctx context.Context, rawToken string, revokeAll bool) error {
	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	db, err := s.getAccountDB()
	if err != nil {
		return err
	}
	now := time.Now().Unix()

	var userID int64
	var tHash string
	hasSession := false
	if rawToken != "" {
		tHash = tokenHashHex(rawToken)
		err := db.QueryRowContext(ctx,
			"SELECT user_id FROM account_sessions WHERE token_hash=? AND expires > ?",
			tHash, now,
		).Scan(&userID)
		if err == nil {
			hasSession = true
		} else if err != sql.ErrNoRows {
			return err
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if hasSession {
		if revokeAll {
			if _, err := tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE user_id=?", userID); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE token_hash=?", tHash); err != nil {
				return err
			}
		}
	}
	if err := pruneAccountDataTx(ctx, tx, now, nil, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// ChangePassword verifies currentPW, updates the user's password, and revokes other sessions.
func (s *Store) ChangePassword(ctx context.Context, acct *Account, currentPW, newPW string) error {
	if !auth.ValidPassword(newPW) {
		return httpErr(http.StatusBadRequest, "New password must be 8–128 characters long.")
	}
	db, err := s.getAccountDB()
	if err != nil {
		return err
	}
	var storedHash string
	if err := db.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE id=?", acct.ID).Scan(&storedHash); err != nil {
		return err
	}
	if len([]rune(currentPW)) > 128 || !auth.VerifyPassword(currentPW, storedHash) {
		return httpErr(http.StatusUnauthorized, "Current password is incorrect.")
	}
	newHash, err := auth.HashPassword(newPW)
	if err != nil {
		return err
	}

	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, "UPDATE users SET password_hash=? WHERE id=? AND password_hash=?", newHash, acct.ID, storedHash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return httpErr(http.StatusUnauthorized, "Current password is incorrect.")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM account_sessions WHERE user_id=? AND token_hash<>?", acct.ID, acct.TokenHash); err != nil {
		return err
	}
	return tx.Commit()
}

// UploadAccountImage stores and links an image/font asset to userID within ACCOUNT_STORAGE_MB.
func (s *Store) UploadAccountImage(ctx context.Context, userID int64, mime string, body []byte) (string, error) {
	if !ValidAccountAsset(mime, body) {
		return "", httpErr(http.StatusBadRequest, "Invalid image or font data.")
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	length := int64(len(body))
	now := time.Now().Unix()

	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	db, err := s.getAccountDB()
	if err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	var linked int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM account_image_refs WHERE user_id=? AND image=?", userID, digest).Scan(&linked)
	if err == sql.ErrNoRows {
		var used int64
		if err := tx.QueryRowContext(ctx,
			"SELECT COALESCE(SUM(i.size),0) FROM account_images i JOIN account_image_refs r ON r.image = i.hash WHERE r.user_id=?",
			userID,
		).Scan(&used); err != nil {
			return "", err
		}
		if used+length > s.cfg.AccountStorageBytes {
			return "", httpErr(http.StatusInsufficientStorage, "Account storage limit reached. Remove unused decks or artwork.")
		}
	} else if err != nil {
		return "", err
	}

	var exists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM account_images WHERE hash=?", digest).Scan(&exists)
	if err == sql.ErrNoRows {
		if _, err := tx.ExecContext(ctx, "INSERT INTO account_images (hash, mime, data, size) VALUES (?,?,?,?)", digest, mime, body, length); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO account_image_refs (user_id, image, created) VALUES (?,?,?)", userID, digest, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return digest, nil
}

// CheckAccountImages reports which SHA-256 hashes are already owned by userID.
func (s *Store) CheckAccountImages(ctx context.Context, userID int64, hashes []string) (present, missing []string, err error) {
	for _, h := range hashes {
		if !sha256HexRe.MatchString(h) {
			return nil, nil, httpErr(http.StatusBadRequest, "Invalid image hash list.")
		}
	}
	now := time.Now().Unix()

	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	db, err := s.getAccountDB()
	if err != nil {
		return nil, nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, "SELECT image FROM account_image_refs WHERE user_id=?", userID)
	if err != nil {
		return nil, nil, err
	}
	owned := make(map[string]bool)
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		owned[h] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	_ = rows.Close()

	seen := make(map[string]bool, len(hashes))
	present = make([]string, 0)
	missing = make([]string, 0)
	for _, digest := range hashes {
		if seen[digest] {
			continue
		}
		seen[digest] = true
		if owned[digest] {
			if _, err := tx.ExecContext(ctx, "UPDATE account_image_refs SET created=? WHERE user_id=? AND image=?", now, userID, digest); err != nil {
				return nil, nil, err
			}
			present = append(present, digest)
		} else {
			missing = append(missing, digest)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return present, missing, nil
}

// ParsedAccountState holds validated fields from an account state JSON object.
type ParsedAccountState struct {
	Needed    map[string]bool
	DeckCount int
	Raw       string
}

// ParseAndValidateAccountState validates an account state payload matching valid_account_state.
func ParseAndValidateAccountState(state map[string]any) (*ParsedAccountState, bool) {
	if state == nil {
		return nil, false
	}
	ver, ok := exactInt(state["version"])
	if !ok || ver != 1 {
		return nil, false
	}
	decks, ok := state["decks"].([]any)
	if !ok || len(decks) > 500 {
		return nil, false
	}
	if _, ok := state["settings"].(map[string]any); !ok {
		return nil, false
	}
	images, ok := state["images"].(map[string]any)
	if !ok || len(images) > 10000 {
		return nil, false
	}
	needed := make(map[string]bool, len(images))
	for k, rawV := range images {
		v, ok := rawV.(string)
		if !ok || !imageKeyRe.MatchString(k) || !sha256HexRe.MatchString(v) {
			return nil, false
		}
		needed[v] = true
	}
	for _, listField := range []string{"presets", "calibrationProfiles", "frameSets"} {
		if rawVal, exists := state[listField]; exists && rawVal != nil {
			arr, ok := rawVal.([]any)
			if !ok || len(arr) > 500 {
				return nil, false
			}
		}
	}
	for _, rawDeck := range decks {
		d, ok := rawDeck.(map[string]any)
		if !ok {
			return nil, false
		}
		if _, ok := d["id"].(string); !ok {
			return nil, false
		}
		entries, ok := d["entries"].([]any)
		if !ok || len(entries) > 2000 {
			return nil, false
		}
	}
	serialized, err := json.Marshal(state)
	if err != nil {
		return nil, false
	}
	return &ParsedAccountState{
		Needed:    needed,
		DeckCount: len(decks),
		Raw:       string(serialized),
	}, true
}

// DecodeStateRequest parses POST /account/state JSON safely using json.Number.
func DecodeStateRequest(body []byte) (state map[string]any, baseRevision *int, force bool, err error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var payload map[string]any
	if err := dec.Decode(&payload); err != nil || payload == nil {
		return nil, nil, false, httpErr(http.StatusBadRequest, "Invalid account data payload.")
	}
	rawState, ok := payload["state"].(map[string]any)
	if !ok {
		return nil, nil, false, httpErr(http.StatusBadRequest, "Invalid account data payload.")
	}
	if rawRev, exists := payload["baseRevision"]; exists && rawRev != nil {
		rev, ok := exactInt(rawRev)
		if !ok || rev < 0 {
			return nil, nil, false, httpErr(http.StatusBadRequest, "Invalid revision number.")
		}
		baseRevision = &rev
	}
	if f, ok := payload["force"].(bool); ok {
		force = f
	}
	return rawState, baseRevision, force, nil
}

// SaveAccountState persists synced account state with optimistic revision checking.
func (s *Store) SaveAccountState(ctx context.Context, userID int64, rawState map[string]any, baseRev *int, force bool) (revision int, updated int64, deckCount int, conflict *AccountConflict, err error) {
	parsed, ok := ParseAndValidateAccountState(rawState)
	if !ok {
		return 0, 0, 0, nil, httpErr(http.StatusBadRequest, "Invalid account data payload.")
	}
	now := time.Now().Unix()

	s.acctMu.Lock()
	defer s.acctMu.Unlock()

	db, err := s.getAccountDB()
	if err != nil {
		return 0, 0, 0, nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var curRev int
	var curUpd int64
	var curUpdPtr *int64
	err = tx.QueryRowContext(ctx, "SELECT revision, updated FROM account_state WHERE user_id=?", userID).Scan(&curRev, &curUpd)
	if err == nil {
		curUpdPtr = &curUpd
	} else if err != sql.ErrNoRows {
		return 0, 0, 0, nil, err
	}

	if baseRev != nil && !force && *baseRev != curRev {
		return 0, 0, 0, &AccountConflict{
			Message:  "Your account was updated on another device.",
			Revision: curRev,
			Updated:  curUpdPtr,
		}, nil
	}

	if len(parsed.Needed) > 0 {
		rows, err := tx.QueryContext(ctx, "SELECT image FROM account_image_refs WHERE user_id=?", userID)
		if err != nil {
			return 0, 0, 0, nil, err
		}
		refs := make(map[string]bool)
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				_ = rows.Close()
				return 0, 0, 0, nil, err
			}
			refs[h] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, 0, 0, nil, err
		}
		_ = rows.Close()

		for neededHash := range parsed.Needed {
			if !refs[neededHash] {
				return 0, 0, 0, nil, httpErr(http.StatusBadRequest, "Some artwork has not finished uploading. Try again.")
			}
		}
	}

	newRev := curRev + 1
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO account_state (user_id, revision, updated, data) VALUES (?,?,?,?) "+
			"ON CONFLICT(user_id) DO UPDATE SET revision=excluded.revision, updated=excluded.updated, data=excluded.data",
		userID, newRev, now, parsed.Raw,
	); err != nil {
		return 0, 0, 0, nil, err
	}
	if err := pruneAccountDataTx(ctx, tx, now, &userID, parsed.Needed); err != nil {
		return 0, 0, 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, nil, err
	}
	return newRev, now, parsed.DeckCount, nil, nil
}
