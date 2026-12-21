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
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	nonAlnumSpaceRe = regexp.MustCompile(`[^a-z0-9]+`)
	imageKeyRe      = regexp.MustCompile(`^[\w-]{1,64}$`)
	sha256HexRe     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	tokenOrEmblemRe = regexp.MustCompile(`token|emblem`)
)

// ShareSummary describes a published shared deck returned by GET /shares.
type ShareSummary struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Name    string `json:"name"`
}

// ArtItem describes an indexed instance art entry returned by GET /art.
type ArtItem struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Face  string  `json:"face"`
	Bleed float64 `json:"bleed"`
	Size  int64   `json:"size"`
}

// CardFace holds minimal Scryfall face metadata needed by UploadArt.
type CardFace struct {
	Name string `json:"name"`
}

// CardMeta holds Scryfall card fields needed for instance art indexing.
type CardMeta struct {
	ID        string          `json:"id"`
	OracleID  string          `json:"oracle_id"`
	Name      string          `json:"name"`
	Layout    string          `json:"layout"`
	ImageURIs json.RawMessage `json:"image_uris"`
	CardFaces []CardFace      `json:"card_faces"`
}

var shareImageMIMEs = map[string]bool{
	"image/png":     true,
	"image/jpeg":    true,
	"image/gif":     true,
	"image/bmp":     true,
	"image/webp":    true,
	"image/avif":    true,
	"image/svg+xml": true,
}

var accountAssetMIMEs = map[string]bool{
	"image/png":                     true,
	"image/jpeg":                    true,
	"image/gif":                     true,
	"image/bmp":                     true,
	"image/webp":                    true,
	"image/avif":                    true,
	"image/svg+xml":                 true,
	"font/ttf":                      true,
	"font/otf":                      true,
	"font/woff":                     true,
	"font/woff2":                    true,
	"application/octet-stream":      true,
	"application/x-font-ttf":        true,
	"application/x-font-otf":        true,
	"application/font-woff":         true,
	"application/font-woff2":        true,
	"application/vnd.ms-fontobject": true,
}

// ValidShareImageMIME reports whether mime is allowed for shares and instance art.
func ValidShareImageMIME(mime string) bool {
	return shareImageMIMEs[mime]
}

// ValidAccountAssetMIME reports whether mime is allowed for account image/font uploads.
func ValidAccountAssetMIME(mime string) bool {
	return accountAssetMIMEs[mime]
}

// ValidArtImage validates magic bytes for supported image formats.
func ValidArtImage(mime string, body []byte) bool {
	switch mime {
	case "image/png":
		return bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		return bytes.HasPrefix(body, []byte("\xff\xd8\xff"))
	case "image/gif":
		return bytes.HasPrefix(body, []byte("GIF87a")) || bytes.HasPrefix(body, []byte("GIF89a"))
	case "image/bmp":
		return bytes.HasPrefix(body, []byte("BM"))
	case "image/webp":
		return len(body) >= 12 && bytes.HasPrefix(body, []byte("RIFF")) && bytes.Equal(body[8:12], []byte("WEBP"))
	case "image/avif":
		if len(body) < 12 || !bytes.Equal(body[4:8], []byte("ftyp")) {
			return false
		}
		head := body[:min(len(body), 64)]
		return bytes.Contains(head, []byte("avif")) || bytes.Contains(head, []byte("avis"))
	case "image/svg+xml":
		head := body[:min(len(body), 4096)]
		head = bytes.TrimLeft(head, "\xef\xbb\xbf \t\r\n")
		return (bytes.HasPrefix(head, []byte("<svg")) || bytes.HasPrefix(head, []byte("<?xml"))) &&
			bytes.Contains(head, []byte("<svg"))
	default:
		return false
	}
}

// ValidAccountAsset validates image magic bytes or non-empty font payloads up to 15 MB.
func ValidAccountAsset(mime string, body []byte) bool {
	if len(body) == 0 || !accountAssetMIMEs[mime] {
		return false
	}
	if strings.HasPrefix(mime, "image/") {
		return ValidArtImage(mime, body)
	}
	return len(body) <= 15*1024*1024
}

// ArtName normalizes a card/face name for accent- and case-insensitive search.
func ArtName(name string) string {
	lower := strings.ToLower(name)
	lower = strings.ReplaceAll(lower, "æ", "ae")
	lower = strings.ReplaceAll(lower, "œ", "oe")
	decomposed := norm.NFKD.String(lower)
	var b strings.Builder
	b.Grow(len(decomposed))
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(nonAlnumSpaceRe.ReplaceAllString(b.String(), " "))
}

func pruneSharesTx(ctx context.Context, tx *sql.Tx, now int64) error {
	r1, err := tx.ExecContext(ctx, "DELETE FROM shares WHERE document IS NULL AND created < ?", now-86400)
	if err != nil {
		return err
	}
	r2, err := tx.ExecContext(ctx,
		"DELETE FROM share_images WHERE NOT EXISTS (SELECT 1 FROM share_refs WHERE share_refs.image=share_images.hash) "+
			"AND NOT EXISTS (SELECT 1 FROM instance_art WHERE instance_art.image=share_images.hash OR instance_art.thumb=share_images.hash)")
	if err != nil {
		return err
	}
	n1, _ := r1.RowsAffected()
	n2, _ := r2.RowsAffected()
	if n1+n2 > 0 {
		_, _ = tx.ExecContext(ctx, "PRAGMA incremental_vacuum(64)")
	}
	return nil
}

// ListShares returns all published shared decks newest first.
func (s *Store) ListShares(ctx context.Context) ([]ShareSummary, error) {
	db, err := s.getShareDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		"SELECT id, created, COALESCE(name, json_extract(document, '$.deck.name'), 'Shared deck') "+
			"FROM shares WHERE document IS NOT NULL ORDER BY created DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]ShareSummary, 0)
	for rows.Next() {
		var item ShareSummary
		var rawName sql.NullString
		if err := rows.Scan(&item.ID, &item.Created, &rawName); err != nil {
			return nil, err
		}
		name := "Shared deck"
		if rawName.Valid && rawName.String != "" {
			name = rawName.String
		}
		name = truncateRunes(name, 300)
		item.Name = name
		items = append(items, item)
	}
	return items, rows.Err()
}

// CheckShareStatus checks that a share exists and is still a draft (unless forDelete).
func (s *Store) CheckShareStatus(ctx context.Context, token string, forDelete bool) error {
	db, err := s.getShareDB()
	if err != nil {
		return err
	}
	var doc sql.NullString
	err = db.QueryRowContext(ctx, "SELECT document FROM shares WHERE id=?", token).Scan(&doc)
	if err == sql.ErrNoRows {
		return httpErr(http.StatusNotFound, "Share link not found.")
	}
	if err != nil {
		return err
	}
	if !forDelete && doc.Valid {
		return httpErr(http.StatusConflict, "This link is already ready. Create a new link to share changes.")
	}
	return nil
}

// CreateDraftShare creates a new 32-character draft share token.
func (s *Store) CreateDraftShare(ctx context.Context) (string, error) {
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	if err := pruneSharesTx(ctx, tx, now); err != nil {
		return "", err
	}
	var published, drafts int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM shares WHERE document IS NOT NULL").Scan(&published); err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM shares WHERE document IS NULL").Scan(&drafts); err != nil {
		return "", err
	}
	if published >= 1000 {
		return "", httpErr(http.StatusConflict, "Remove an old share link before creating another.")
	}
	if drafts >= 500 {
		return "", httpErr(http.StatusConflict, "Too many unfinished share uploads in progress. Try again later.")
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := base64.URLEncoding.EncodeToString(raw[:])
	if _, err := tx.ExecContext(ctx, "INSERT INTO shares (id, created, document, name) VALUES (?,?,NULL,NULL)", token, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

// DeleteShare deletes a share and prunes unreferenced images.
func (s *Store) DeleteShare(ctx context.Context, token string) error {
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM shares WHERE id=?", token).Scan(&exists); err == sql.ErrNoRows {
		return httpErr(http.StatusNotFound, "Share link not found.")
	} else if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM shares WHERE id=?", token); err != nil {
		return err
	}
	if err := pruneSharesTx(ctx, tx, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// UploadShareImage validates and deduplicates an image attached to a draft share.
func (s *Store) UploadShareImage(ctx context.Context, token, mime string, body []byte) (string, error) {
	if len(body) == 0 || !ValidArtImage(mime, body) {
		return "", httpErr(http.StatusBadRequest, "Please choose valid card artwork.")
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	length := int64(len(body))

	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	var doc sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT document FROM shares WHERE id=?", token).Scan(&doc)
	if err == sql.ErrNoRows {
		return "", httpErr(http.StatusNotFound, "Share link not found.")
	}
	if err != nil {
		return "", err
	}
	if doc.Valid {
		return "", httpErr(http.StatusConflict, "This link is already ready. Create a new link to share changes.")
	}

	var linked int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM share_refs WHERE share=? AND image=?", token, digest).Scan(&linked)
	isLinked := err == nil
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	var deckBytes int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) FROM share_images JOIN share_refs ON image=hash WHERE share=?", token).Scan(&deckBytes); err != nil {
		return "", err
	}
	if !isLinked && deckBytes+length > s.cfg.ShareDeckBytes {
		return "", httpErr(http.StatusRequestEntityTooLarge, "This deck exceeds the per-deck artwork limit. Split it into smaller decks.")
	}

	var imgExists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM share_images WHERE hash=?", digest).Scan(&imgExists)
	if err == sql.ErrNoRows {
		var used int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) FROM share_images").Scan(&used); err != nil {
			return "", err
		}
		if used+length > s.cfg.ShareStorageBytes {
			return "", httpErr(http.StatusInsufficientStorage, "Share storage is full. Remove an old share link and try again.")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO share_images (hash, mime, data, size) VALUES (?,?,?,?)", digest, mime, body, length); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO share_refs (share, image) VALUES (?,?)", token, digest); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return digest, nil
}

// ParsedShareDoc holds validated share document metadata needed at publish time.
type ParsedShareDoc struct {
	Name   string
	Needed map[string]bool
	Raw    string
}

// ParseAndValidateShareDocument validates a share manifest JSON payload.
func ParseAndValidateShareDocument(raw []byte) (*ParsedShareDoc, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, false
	}
	if extra := dec.Decode(&struct{}{}); extra == nil {
		return nil, false
	}
	if strVal(doc["app"]) != "proxy-press" || strVal(doc["type"]) != "linked-deck" {
		return nil, false
	}
	ver, ok := exactInt(doc["version"])
	if !ok || ver != 1 {
		return nil, false
	}
	deck, ok := doc["deck"].(map[string]any)
	if !ok {
		return nil, false
	}
	images, ok := doc["images"].(map[string]any)
	if !ok || len(images) > 4000 {
		return nil, false
	}
	settings, ok := doc["settings"].(map[string]any)
	if !ok {
		return nil, false
	}
	entries, ok := deck["entries"].([]any)
	if !ok || len(entries) < 1 || len(entries) > 2000 {
		return nil, false
	}

	keys := make(map[string]bool)
	var totalQty int64
	for _, rawEntry := range entries {
		e, ok := rawEntry.(map[string]any)
		if !ok {
			return nil, false
		}
		qty, ok := exactInt(e["qty"])
		if !ok || qty < 0 || qty > 999 {
			return nil, false
		}
		totalQty += int64(qty)
		faces, ok := e["faces"].([]any)
		if !ok || len(faces) < 1 || len(faces) > 8 {
			return nil, false
		}
		for _, rawFace := range faces {
			f, ok := rawFace.(map[string]any)
			if !ok {
				return nil, false
			}
			custom, ok := f["custom"].(string)
			if !ok {
				return nil, false
			}
			keys[custom] = true
			if rawTpl, exists := f["template"]; exists && rawTpl != nil {
				tpl, ok := rawTpl.(map[string]any)
				if !ok {
					return nil, false
				}
				for _, tk := range []string{"artKey", "frameKey", "popKey"} {
					if v, ok := tpl[tk].(string); ok {
						keys[v] = true
					}
				}
			}
		}
	}
	if cb, ok := deck["cardback"].(map[string]any); ok {
		if custom, ok := cb["custom"].(string); ok {
			keys[custom] = true
		}
	}
	if backImg, ok := settings["backImage"].(string); ok {
		keys[backImg] = true
	}

	if totalQty <= 0 || totalQty > 20000 {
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
	for k := range keys {
		if _, exists := images[k]; !exists {
			return nil, false
		}
	}

	serialized, err := json.Marshal(doc)
	if err != nil {
		return nil, false
	}
	name := "Shared deck"
	if n, ok := deck["name"].(string); ok {
		name = n
	} else if _, exists := deck["name"]; exists && deck["name"] != nil {
		name = strAny(deck["name"])
	}
	name = truncateRunes(name, 300)
	return &ParsedShareDoc{
		Name:   name,
		Needed: needed,
		Raw:    string(serialized),
	}, true
}

// PublishShare finalizes a draft share, trimming any unused draft images.
func (s *Store) PublishShare(ctx context.Context, token string, rawBody []byte) error {
	parsed, ok := ParseAndValidateShareDocument(rawBody)
	if !ok {
		return httpErr(http.StatusBadRequest, "This shared deck is incomplete or too large.")
	}

	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var doc sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT document FROM shares WHERE id=?", token).Scan(&doc)
	if err == sql.ErrNoRows {
		return httpErr(http.StatusNotFound, "Share link not found.")
	}
	if err != nil {
		return err
	}
	if doc.Valid {
		return httpErr(http.StatusConflict, "This link is already ready. Create a new link to share changes.")
	}

	rows, err := tx.QueryContext(ctx, "SELECT image FROM share_refs WHERE share=?", token)
	if err != nil {
		return err
	}
	refs := make(map[string]bool)
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			_ = rows.Close()
			return err
		}
		refs[h] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for h := range parsed.Needed {
		if !refs[h] {
			return httpErr(http.StatusBadRequest, "Some artwork has not finished uploading. Try again.")
		}
	}

	unusedCount := 0
	for h := range refs {
		if !parsed.Needed[h] {
			if _, err := tx.ExecContext(ctx, "DELETE FROM share_refs WHERE share=? AND image=?", token, h); err != nil {
				return err
			}
			unusedCount++
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE shares SET document=?, name=? WHERE id=?", parsed.Raw, parsed.Name, token); err != nil {
		return err
	}
	if unusedCount > 0 {
		if err := pruneSharesTx(ctx, tx, time.Now().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetSharedDocument returns the published JSON manifest for token.
func (s *Store) GetSharedDocument(ctx context.Context, token string) (string, bool, error) {
	db, err := s.getShareDB()
	if err != nil {
		return "", false, err
	}
	var doc string
	err = db.QueryRowContext(ctx, "SELECT document FROM shares WHERE id=? AND document IS NOT NULL", token).Scan(&doc)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return doc, true, nil
}

// GetSharedImage retrieves an image belonging to a published share.
func (s *Store) GetSharedImage(ctx context.Context, token, digest string) (mime string, data []byte, found bool, err error) {
	db, err := s.getShareDB()
	if err != nil {
		return "", nil, false, err
	}
	err = db.QueryRowContext(ctx,
		"SELECT mime, data FROM share_images JOIN share_refs ON image=hash WHERE share=? AND hash=?",
		token, digest,
	).Scan(&mime, &data)
	if err == sql.ErrNoRows {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return mime, data, true, nil
}

// SearchArt queries instance artwork by normalized name and kind (CARD/TOKEN).
func (s *Store) SearchArt(ctx context.Context, query, kind string) ([]ArtItem, error) {
	query = truncateRunes(query, 300)
	q := ArtName(query)
	if q == "" {
		return []ArtItem{}, nil
	}
	if kind == "" {
		kind = "CARD"
	}
	db, err := s.getShareDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		"SELECT a.id, a.name, a.face, a.bleed, s.size "+
			"FROM instance_art a JOIN share_images s ON a.image=s.hash "+
			"WHERE instr(a.search, ?) > 0 AND a.kind=? "+
			"ORDER BY a.created DESC, a.id DESC LIMIT 30",
		q, kind,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]ArtItem, 0)
	for rows.Next() {
		var item ArtItem
		if err := rows.Scan(&item.ID, &item.Name, &item.Face, &item.Bleed, &item.Size); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetArtImage returns the full image or thumbnail for an instance_art ID.
func (s *Store) GetArtImage(ctx context.Context, id int64, isThumb bool) (hash, mime string, data []byte, hasThumb, found bool, err error) {
	db, err := s.getShareDB()
	if err != nil {
		return "", "", nil, false, false, err
	}
	which := "image"
	if isThumb {
		which = "thumb"
	}
	err = db.QueryRowContext(ctx,
		"SELECT s.hash, s.mime, s.data, a.thumb IS NOT NULL "+
			"FROM instance_art a JOIN share_images s ON s.hash=CASE WHEN ?='thumb' THEN COALESCE(a.thumb,a.image) ELSE a.image END "+
			"WHERE a.id=?",
		which, id,
	).Scan(&hash, &mime, &data, &hasThumb)
	if err == sql.ErrNoRows {
		return "", "", nil, false, false, nil
	}
	if err != nil {
		return "", "", nil, false, false, err
	}
	return hash, mime, data, hasThumb, true, nil
}

// ArtExists reports whether an instance_art entry with id exists.
func (s *Store) ArtExists(ctx context.Context, id int64) (bool, error) {
	db, err := s.getShareDB()
	if err != nil {
		return false, err
	}
	var one int
	err = db.QueryRowContext(ctx, "SELECT 1 FROM instance_art WHERE id=?", id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// DeleteArt deletes an instance_art row and prunes unreferenced images.
func (s *Store) DeleteArt(ctx context.Context, id int64) error {
	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, "DELETE FROM instance_art WHERE id=?", id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return httpErr(http.StatusNotFound, "Artwork not found.")
	}
	if err := pruneSharesTx(ctx, tx, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// ResolveCardFace validates faceIndex against card metadata and returns the resolved face name.
func ResolveCardFace(card CardMeta, faceIndex int) (string, bool) {
	var faceNames []string
	trimmedURIs := bytes.TrimSpace(card.ImageURIs)
	if len(trimmedURIs) > 0 && !bytes.Equal(trimmedURIs, []byte("null")) && !bytes.Equal(trimmedURIs, []byte("{}")) {
		faceNames = []string{card.Name}
	} else {
		for _, f := range card.CardFaces {
			if f.Name != "" {
				faceNames = append(faceNames, f.Name)
			} else {
				faceNames = append(faceNames, card.Name)
			}
		}
	}
	if faceIndex < 0 || faceIndex >= len(faceNames) {
		return "", false
	}
	return faceNames[faceIndex], true
}

// UploadArt indexes and deduplicates instance artwork for a verified Scryfall card face.
func (s *Store) UploadArt(ctx context.Context, card CardMeta, faceName string, bleed float64, mime string, body []byte) (int64, error) {
	if len(body) == 0 || !ValidArtImage(mime, body) {
		return 0, httpErr(http.StatusBadRequest, "Choose valid card artwork.")
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	length := int64(len(body))
	oracle := card.OracleID
	if oracle == "" {
		oracle = card.ID
	}
	kind := "CARD"
	if tokenOrEmblemRe.MatchString(card.Layout) {
		kind = "TOKEN"
	}

	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID int64
	err = tx.QueryRowContext(ctx, "SELECT id FROM instance_art WHERE image=? AND oracle=? AND face=?", digest, oracle, faceName).Scan(&existingID)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	if err == sql.ErrNoRows {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM instance_art").Scan(&count); err != nil {
			return 0, err
		}
		if count >= 100000 {
			return 0, httpErr(http.StatusConflict, "Remove an old upload before adding more shared artwork.")
		}
	}

	var imgExists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM share_images WHERE hash=?", digest).Scan(&imgExists)
	if err == sql.ErrNoRows {
		var used int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) FROM share_images").Scan(&used); err != nil {
			return 0, err
		}
		if used+length > s.cfg.ShareStorageBytes {
			return 0, httpErr(http.StatusInsufficientStorage, "Artwork storage is full. Remove old shared decks or uploaded art.")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO share_images (hash, mime, data, size) VALUES (?,?,?,?)", digest, mime, body, length); err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx,
		"INSERT INTO instance_art (image,card,oracle,name,face,kind,search,bleed,created) VALUES (?,?,?,?,?,?,?,?,?) "+
			"ON CONFLICT(image,oracle,face) DO NOTHING",
		digest, card.ID, oracle, card.Name, faceName, kind, ArtName(faceName), bleed, time.Now().Unix(),
	); err != nil {
		return 0, err
	}
	var artID int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM instance_art WHERE image=? AND oracle=? AND face=?", digest, oracle, faceName).Scan(&artID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return artID, nil
}

// UploadArtThumb attaches or replaces the thumbnail image for an instance_art entry.
func (s *Store) UploadArtThumb(ctx context.Context, artID int64, mime string, body []byte) error {
	if len(body) == 0 || !ValidArtImage(mime, body) {
		return httpErr(http.StatusBadRequest, "Choose valid card artwork.")
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	length := int64(len(body))

	s.shareMu.Lock()
	defer s.shareMu.Unlock()

	db, err := s.getShareDB()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var oldThumb sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT thumb FROM instance_art WHERE id=?", artID).Scan(&oldThumb)
	if err == sql.ErrNoRows {
		return httpErr(http.StatusNotFound, "Artwork not found.")
	}
	if err != nil {
		return err
	}

	var imgExists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM share_images WHERE hash=?", digest).Scan(&imgExists)
	if err == sql.ErrNoRows {
		var used int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) FROM share_images").Scan(&used); err != nil {
			return err
		}
		if used+length > s.cfg.ShareStorageBytes {
			return httpErr(http.StatusInsufficientStorage, "Artwork storage is full. Remove old shared decks or uploaded art.")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO share_images (hash, mime, data, size) VALUES (?,?,?,?)", digest, mime, body, length); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, "UPDATE instance_art SET thumb=? WHERE id=?", digest, artID); err != nil {
		return err
	}
	if oldThumb.Valid && oldThumb.String != digest {
		if err := pruneSharesTx(ctx, tx, time.Now().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func exactInt(v any) (int, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	raw := n.String()
	if strings.ContainsAny(raw, ".eE") {
		return 0, false
	}
	iv, err := n.Int64()
	if err != nil {
		return 0, false
	}
	return int(iv), true
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}

func strAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func truncateRunes(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
