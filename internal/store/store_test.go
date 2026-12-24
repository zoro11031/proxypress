// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"proxypress/internal/config"
)

var tinyPNG = mustDecodeBase64("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII=")

func mustDecodeBase64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func TestLegacyShareDBMigrationAndArtLifecycle(t *testing.T) {
	cacheDir := t.TempDir()
	dbPath := filepath.Join(cacheDir, "shares.sqlite3")

	// Seed a legacy DB missing share_images.size and shares.name.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	sum := sha256.Sum256(tinyPNG)
	hLegacy := hex.EncodeToString(sum[:])
	legacyDoc := `{"app":"proxy-press","version":1,"type":"linked-deck","deck":{"name":"Legacy Deck","entries":[{"qty":1,"faces":[{"custom":"a"}]}]},"settings":{},"images":{"a":"` + hLegacy + `"}}`
	for _, stmt := range []string{
		"CREATE TABLE shares (id TEXT PRIMARY KEY, created INTEGER NOT NULL, document TEXT)",
		"CREATE TABLE share_images (hash TEXT PRIMARY KEY, mime TEXT NOT NULL, data BLOB NOT NULL)",
		"CREATE TABLE share_refs (share TEXT REFERENCES shares(id) ON DELETE CASCADE, image TEXT REFERENCES share_images(hash), PRIMARY KEY(share,image))",
		"CREATE TABLE instance_art (id INTEGER PRIMARY KEY, image TEXT REFERENCES share_images(hash), thumb TEXT REFERENCES share_images(hash), card TEXT NOT NULL, oracle TEXT NOT NULL, name TEXT NOT NULL, face TEXT NOT NULL, kind TEXT NOT NULL, search TEXT NOT NULL, bleed REAL NOT NULL, created INTEGER NOT NULL, UNIQUE(image,oracle,face))",
	} {
		if _, err := rawDB.Exec(stmt); err != nil {
			t.Fatalf("seed schema: %v", err)
		}
	}
	if _, err := rawDB.Exec("INSERT INTO share_images VALUES (?,?,?)", hLegacy, "image/png", tinyPNG); err != nil {
		t.Fatalf("seed image: %v", err)
	}
	if _, err := rawDB.Exec("INSERT INTO shares VALUES (?,?,?)", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", time.Now().Unix(), legacyDoc); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	if _, err := rawDB.Exec("INSERT INTO share_refs VALUES (?,?)", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", hLegacy); err != nil {
		t.Fatalf("seed ref: %v", err)
	}
	_ = rawDB.Close()

	cfg := config.Default()
	cfg.CacheDir = cacheDir
	cfg.ShareStorageBytes = 2 * 1048576
	cfg.ShareDeckBytes = 1048576

	st := New(cfg)
	defer st.Close()
	ctx := context.Background()

	shares, err := st.ListShares(ctx)
	if err != nil || len(shares) != 1 || shares[0].Name != "Legacy Deck" {
		t.Fatalf("ListShares after legacy migration failed: shares=%+v err=%v", shares, err)
	}

	// Verify size column backfilled.
	var backfilledSize int64
	db, err := st.getShareDB()
	if err != nil {
		t.Fatalf("getShareDB: %v", err)
	}
	if err := db.QueryRow("SELECT size FROM share_images WHERE hash=?", hLegacy).Scan(&backfilledSize); err != nil || backfilledSize != int64(len(tinyPNG)) {
		t.Fatalf("expected backfilled size %d, got %d (err=%v)", len(tinyPNG), backfilledSize, err)
	}

	// Instance art upload, dedup across printings, accent-insensitive search, thumb fallback & replace, share retention.
	cardID := "11111111-1111-4111-8111-111111111111"
	otherID := "22222222-2222-4222-8222-222222222222"
	card := CardMeta{ID: cardID, OracleID: otherID, Name: "Lightning Bolt", Layout: "normal", ImageURIs: json.RawMessage(`{"png":"x"}`)}
	face, ok := ResolveCardFace(card, 0)
	if !ok || face != "Lightning Bolt" {
		t.Fatalf("ResolveCardFace failed: %q %v", face, ok)
	}
	artID, err := st.UploadArt(ctx, card, face, 3.048, "image/png", tinyPNG)
	if err != nil {
		t.Fatalf("UploadArt: %v", err)
	}
	// Dedup across another printing with same oracle_id
	otherCard := CardMeta{ID: otherID, OracleID: otherID, Name: "Lightning Bolt", Layout: "normal", ImageURIs: json.RawMessage(`{"png":"x"}`)}
	artID2, err := st.UploadArt(ctx, otherCard, "Lightning Bolt", 0, "image/png", tinyPNG)
	if err != nil || artID2 != artID {
		t.Fatalf("expected deduplicated artID %d, got %d (err=%v)", artID, artID2, err)
	}

	results, err := st.SearchArt(ctx, "lightning bólt", "CARD")
	if err != nil || len(results) != 1 || results[0].Bleed != 3.048 {
		t.Fatalf("SearchArt accent-insensitive failed: %+v err=%v", results, err)
	}
	tokResults, err := st.SearchArt(ctx, "lightning", "TOKEN")
	if err != nil || len(tokResults) != 0 {
		t.Fatalf("expected no TOKEN results, got %+v err=%v", tokResults, err)
	}

	// Missing thumb falls back to image (hasThumb=false)
	_, _, _, hasThumb, found, err := st.GetArtImage(ctx, artID, true)
	if err != nil || !found || hasThumb {
		t.Fatalf("expected fallback thumb without hasThumb, found=%v hasThumb=%v err=%v", found, hasThumb, err)
	}
	png2 := append(append([]byte(nil), tinyPNG...), 0)
	if err := st.UploadArtThumb(ctx, artID, "image/png", png2); err != nil {
		t.Fatalf("UploadArtThumb: %v", err)
	}
	_, _, thumbData, hasThumb, found, err := st.GetArtImage(ctx, artID, true)
	if err != nil || !found || !hasThumb || len(thumbData) != len(png2) {
		t.Fatalf("expected uploaded thumb, found=%v hasThumb=%v err=%v", found, hasThumb, err)
	}

	// Null card_faces returns false cleanly
	nullFaces := CardMeta{ID: "33333333-3333-4333-8333-333333333333", Name: "Null Faces"}
	if _, ok := ResolveCardFace(nullFaces, 0); ok {
		t.Fatal("expected null card_faces to reject face 0")
	}

	// Delete legacy share -> art retains image; delete art -> reclaims unreferenced image.
	if err := st.DeleteShare(ctx, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); err != nil {
		t.Fatalf("DeleteShare: %v", err)
	}
	if _, _, _, _, found, err := st.GetArtImage(ctx, artID, false); err != nil || !found {
		t.Fatal("indexed art image should survive share deletion")
	}
	if err := st.DeleteArt(ctx, artID); err != nil {
		t.Fatalf("DeleteArt: %v", err)
	}
	var imgCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM share_images").Scan(&imgCount); err != nil || imgCount != 0 {
		t.Fatalf("expected 0 unreferenced images remaining, got %d (err=%v)", imgCount, err)
	}
}

func TestShareDraftPublishTrimAndQuotas(t *testing.T) {
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	cfg.ShareStorageBytes = 2 * 1048576
	cfg.ShareDeckBytes = 1048576
	st := New(cfg)
	defer st.Close()
	ctx := context.Background()

	tok, err := st.CreateDraftShare(ctx)
	if err != nil || len(tok) != 32 {
		t.Fatalf("CreateDraftShare: tok=%q err=%v", tok, err)
	}
	h1, err := st.UploadShareImage(ctx, tok, "image/png", tinyPNG)
	if err != nil {
		t.Fatalf("UploadShareImage 1: %v", err)
	}
	unused := append(append([]byte(nil), tinyPNG...), []byte("unused")...)
	h2, err := st.UploadShareImage(ctx, tok, "image/png", unused)
	if err != nil {
		t.Fatalf("UploadShareImage 2: %v", err)
	}

	doc := `{"app":"proxy-press","version":1,"type":"linked-deck","deck":{"name":"Trimmed","entries":[{"qty":1,"faces":[{"custom":"k1"}]}]},"settings":{},"images":{"k1":"` + h1 + `"}}`
	if err := st.PublishShare(ctx, tok, []byte(doc)); err != nil {
		t.Fatalf("PublishShare: %v", err)
	}
	if _, _, found, err := st.GetSharedImage(ctx, tok, h1); err != nil || !found {
		t.Fatal("referenced image should be served")
	}
	if _, _, found, err := st.GetSharedImage(ctx, tok, h2); err != nil || found {
		t.Fatal("unused draft image should be trimmed on publish")
	}

	// Per-deck quota check (1 MB)
	tok2, err := st.CreateDraftShare(ctx)
	if err != nil {
		t.Fatalf("CreateDraftShare 2: %v", err)
	}
	big := append(append([]byte(nil), tinyPNG...), make([]byte, 600*1024)...)
	if _, err := st.UploadShareImage(ctx, tok2, "image/png", big); err != nil {
		t.Fatalf("first 600KB upload should fit: %v", err)
	}
	big2 := append(append([]byte(nil), tinyPNG...), make([]byte, 600*1024)...)
	big2[len(big2)-1] = 1
	_, err = st.UploadShareImage(ctx, tok2, "image/png", big2)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 per-deck quota error, got %v", err)
	}
}

func TestAccountsLifecycleIsolationAndPermissions(t *testing.T) {
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	cfg.AccountStorageBytes = 1048576
	st := New(cfg)
	defer st.Close()
	ctx := context.Background()

	me, tokAlice, err := st.RegisterAccount(ctx, "Alice", "password123", false, "")
	if err != nil || !me.Authenticated || me.User.Username != "Alice" {
		t.Fatalf("RegisterAccount Alice failed: me=%+v err=%v", me, err)
	}
	// Duplicate case-insensitive
	if _, _, err := st.RegisterAccount(ctx, "alice", "password123", false, ""); err == nil {
		t.Fatal("expected 409 duplicate username")
	}

	// Verify 0600 permissions on accounts.sqlite3 (Unix only)
	info, err := os.Stat(filepath.Join(cfg.CacheDir, "accounts.sqlite3"))
	if err != nil {
		t.Fatalf("stat accounts.sqlite3: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 on accounts.sqlite3, got %v", info.Mode().Perm())
	}

	acctAlice, stale, err := st.CurrentAccount(ctx, tokAlice)
	if err != nil || stale || acctAlice == nil {
		t.Fatalf("CurrentAccount failed: acct=%+v stale=%v err=%v", acctAlice, stale, err)
	}

	h1, err := st.UploadAccountImage(ctx, acctAlice.ID, "image/png", tinyPNG)
	if err != nil {
		t.Fatalf("UploadAccountImage: %v", err)
	}
	statePayload := map[string]any{
		"version": json.Number("1"),
		"decks": []any{
			map[string]any{
				"id":      "d1",
				"name":    "Legacy Cube",
				"entries": []any{map[string]any{"uid": "e1"}},
			},
		},
		"settings": map[string]any{"pageSize": "a4"},
		"images":   map[string]any{"img-1": h1},
	}
	baseZero := 0
	rev, _, dc, conflict, err := st.SaveAccountState(ctx, acctAlice.ID, statePayload, &baseZero, false)
	if err != nil || conflict != nil || rev != 1 || dc != 1 {
		t.Fatalf("SaveAccountState rev 1 failed: rev=%d dc=%d conflict=%+v err=%v", rev, dc, conflict, err)
	}
	// Stale baseRevision triggers conflict
	_, _, _, conflict, err = st.SaveAccountState(ctx, acctAlice.ID, statePayload, &baseZero, false)
	if err != nil || conflict == nil || conflict.Revision != 1 {
		t.Fatalf("expected conflict at rev 1, got conflict=%+v err=%v", conflict, err)
	}

	// Second user isolation & check oracle block
	_, tokBob, err := st.RegisterAccount(ctx, "bob", "bobpassword1", false, "")
	if err != nil {
		t.Fatalf("RegisterAccount bob: %v", err)
	}
	acctBob, _, _ := st.CurrentAccount(ctx, tokBob)
	if _, _, found, _ := st.GetAccountImage(ctx, acctBob.ID, h1); found {
		t.Fatal("bob must not access alice's unlinked image")
	}
	present, missing, err := st.CheckAccountImages(ctx, acctBob.ID, []string{h1})
	if err != nil || len(present) != 0 || len(missing) != 1 || missing[0] != h1 {
		t.Fatalf("cross-user image check leaked hash: present=%v missing=%v err=%v", present, missing, err)
	}

	// Password change revokes other sessions while keeping current session valid
	_, tokAlice2, err := st.LoginAccount(ctx, "alice", "password123", true, "")
	if err != nil {
		t.Fatalf("second login alice: %v", err)
	}
	acctAlice2, _, _ := st.CurrentAccount(ctx, tokAlice2)
	if err := st.ChangePassword(ctx, acctAlice2, "password123", "newpassword123"); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if a1, _, _ := st.CurrentAccount(ctx, tokAlice); a1 != nil {
		t.Fatal("other session should be revoked on password change")
	}
	if a2, _, _ := st.CurrentAccount(ctx, tokAlice2); a2 == nil {
		t.Fatal("current session should remain valid after password change")
	}
}

func TestRuneTruncationPreservesUTF8(t *testing.T) {
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	st := New(cfg)
	defer st.Close()
	ctx := context.Background()

	// 310 multi-byte runes (each 4 bytes = 1240 bytes) must truncate cleanly at 300 runes.
	longName := strings.Repeat("🔥", 310)
	tok, err := st.CreateDraftShare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h1, err := st.UploadShareImage(ctx, tok, "image/png", tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	docObj := map[string]any{
		"app":     "proxy-press",
		"version": 1,
		"type":    "linked-deck",
		"deck": map[string]any{
			"name": longName,
			"entries": []any{
				map[string]any{"qty": 1, "faces": []any{map[string]any{"custom": "a"}}},
			},
		},
		"settings": map[string]any{},
		"images":   map[string]any{"a": h1},
	}
	rawDoc, _ := json.Marshal(docObj)
	if err := st.PublishShare(ctx, tok, rawDoc); err != nil {
		t.Fatalf("PublishShare: %v", err)
	}
	shares, err := st.ListShares(ctx)
	if err != nil || len(shares) != 1 {
		t.Fatalf("ListShares: shares=%+v err=%v", shares, err)
	}
	if !utf8.ValidString(shares[0].Name) {
		t.Fatalf("share name split UTF-8 rune: %q", shares[0].Name)
	}
	if utf8.RuneCountInString(shares[0].Name) != 300 {
		t.Fatalf("expected 300 runes, got %d", utf8.RuneCountInString(shares[0].Name))
	}

	// SearchArt query with >300 multi-byte runes must also stay valid UTF-8.
	longQuery := strings.Repeat("é", 310)
	if _, err := st.SearchArt(ctx, longQuery, "CARD"); err != nil {
		t.Fatalf("SearchArt with long UTF-8 query failed: %v", err)
	}
}
