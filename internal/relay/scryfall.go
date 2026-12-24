// SPDX-License-Identifier: GPL-3.0-or-later

package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"proxypress/internal/config"
	"proxypress/internal/store"
)

var (
	sfGetRouteRe = regexp.MustCompile(`^(/cards/(named|search|autocomplete|[0-9a-f-]{36})|/symbology)$`)
	symNameRe    = regexp.MustCompile(`^(index\.json|[A-Z0-9]{1,12}\.svg)$`)
	symSVGURIRe  = regexp.MustCompile(`^https://svgs\.scryfall\.io/card-symbols/([A-Z0-9]{1,12}\.svg)(\?\d+)?$`)
)

// Scryfall sends a single 100ms-paced request to api.scryfall.com.
func (c *Client) Scryfall(ctx context.Context, pathWithQuery string, body any) (int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	if err := c.waitSFSlot(reqCtx); err != nil {
		return 0, nil, err
	}

	method := http.MethodGet
	var reqBody *bytes.Reader
	if body != nil {
		method = http.MethodPost
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reqBody = bytes.NewReader(encoded)
	}

	var req *http.Request
	var err error
	if reqBody != nil {
		req, err = http.NewRequestWithContext(reqCtx, method, c.scryfallBase+pathWithQuery, reqBody)
	} else {
		req, err = http.NewRequestWithContext(reqCtx, method, c.scryfallBase+pathWithQuery, nil)
	}
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := ReadUpstream(resp.Body, 64*1024)
		if len(raw) == 0 {
			raw = []byte("{}")
		}
		if json.Valid(raw) {
			return resp.StatusCode, raw, nil
		}
		fallback, _ := json.Marshal(map[string]string{
			"object":  "error",
			"details": fmt.Sprintf("Scryfall returned HTTP %d", resp.StatusCode),
		})
		return resp.StatusCode, fallback, nil
	}

	data, err := ReadUpstream(resp.Body, config.MaxUpstream)
	if err != nil {
		return 0, nil, err
	}
	if !json.Valid(data) {
		return 0, nil, fmt.Errorf("invalid JSON from Scryfall")
	}
	return resp.StatusCode, data, nil
}

// IdentKey builds the canonical cache key for a Scryfall collection identifier.
func IdentKey(ident map[string]any) string {
	keys := make([]string, 0, len(ident))
	for k := range ident {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	norm := make(map[string]string, len(ident))
	for _, k := range keys {
		norm[k] = strings.ToLower(anyToString(ident[k]))
	}
	b, _ := json.Marshal(norm)
	return "id:" + string(b)
}

// IdentMatch reports whether card satisfies Scryfall identifier ident.
func IdentMatch(ident, card map[string]any) bool {
	if v, ok := ident["id"]; ok {
		return strings.EqualFold(anyToString(card["id"]), anyToString(v))
	}
	if v, ok := ident["oracle_id"]; ok {
		return strings.EqualFold(anyToString(card["oracle_id"]), anyToString(v))
	}
	if v, ok := ident["illustration_id"]; ok {
		return strings.EqualFold(anyToString(card["illustration_id"]), anyToString(v))
	}
	if v, ok := ident["mtgo_id"]; ok {
		return anyToString(card["mtgo_id"]) == anyToString(v)
	}
	if v, ok := ident["multiverse_id"]; ok {
		target := anyToString(v)
		if mids, ok := card["multiverse_ids"].([]any); ok {
			for _, mid := range mids {
				if anyToString(mid) == target {
					return true
				}
			}
		}
		return false
	}
	if v, ok := ident["collector_number"]; ok {
		return strings.EqualFold(anyToString(card["set"]), anyToString(ident["set"])) &&
			strings.EqualFold(anyToString(card["collector_number"]), anyToString(v))
	}

	names := []string{anyToString(card["name"])}
	if faces, ok := card["card_faces"].([]any); ok {
		for _, rf := range faces {
			if fm, ok := rf.(map[string]any); ok {
				names = append(names, anyToString(fm["name"]))
			}
		}
	}
	wantName := anyToString(ident["name"])
	matchedName := false
	for _, n := range names {
		if strings.EqualFold(n, wantName) {
			matchedName = true
			break
		}
	}
	if !matchedName {
		return false
	}
	if setVal, hasSet := ident["set"]; hasSet {
		return strings.EqualFold(anyToString(card["set"]), anyToString(setVal))
	}
	return true
}

// ScryfallCollection resolves /cards/collection card-by-card from cache where possible.
func (c *Client) ScryfallCollection(ctx context.Context, identifiers []map[string]any) (int, []byte, error) {
	data := make([]json.RawMessage, 0, len(identifiers))
	var todo []map[string]any
	for _, ident := range identifiers {
		if hit, ok := c.cache.GetRaw(IdentKey(ident), config.CardTTL); ok {
			data = append(data, hit)
		} else {
			todo = append(todo, ident)
		}
	}

	notFound := make([]any, 0)
	if len(todo) > 0 {
		status, raw, err := c.Scryfall(ctx, "/cards/collection", map[string]any{"identifiers": todo})
		if err != nil {
			return http.StatusBadGateway, []byte("Could not reach Scryfall"), err
		}
		if status != http.StatusOK {
			return status, raw, nil
		}
		outerDec := json.NewDecoder(bytes.NewReader(raw))
		outerDec.UseNumber()
		var parsed struct {
			Data     []json.RawMessage `json:"data"`
			NotFound []any             `json:"not_found"`
		}
		if err := outerDec.Decode(&parsed); err != nil {
			return http.StatusBadGateway, []byte("Could not reach Scryfall"), err
		}
		if parsed.NotFound != nil {
			notFound = parsed.NotFound
		}

		type decodedCard struct {
			raw  json.RawMessage
			data map[string]any
		}
		freshCards := make([]decodedCard, 0, len(parsed.Data))
		for _, cardRaw := range parsed.Data {
			dec := json.NewDecoder(bytes.NewReader(cardRaw))
			dec.UseNumber()
			var cm map[string]any
			if dec.Decode(&cm) == nil && cm != nil {
				freshCards = append(freshCards, decodedCard{raw: cardRaw, data: cm})
				if idStr, ok := cm["id"].(string); ok && idStr != "" {
					c.cache.PutRaw(IdentKey(map[string]any{"id": idStr}), cardRaw)
				}
			}
			data = append(data, cardRaw)
		}

		for _, ident := range todo {
			// A token can share its name with a real card, so a name alone is only
			// cached for a token when no other card in the reply matches.
			_, byName := ident["name"]
			var match json.RawMessage
			for _, fc := range freshCards {
				if !IdentMatch(ident, fc.data) {
					continue
				}
				isToken := strings.Contains(strVal(fc.data["layout"]), "token") || strVal(fc.data["layout"]) == "emblem"
				if match == nil || !isToken {
					match = fc.raw
				}
				if !byName || !isToken {
					break
				}
			}
			if match != nil {
				c.cache.PutRaw(IdentKey(ident), match)
			}
		}
	}

	out, err := json.Marshal(map[string]any{
		"object":    "list",
		"not_found": notFound,
		"data":      data,
	})
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	return http.StatusOK, out, nil
}

type sfGetResult struct {
	status int
	raw    []byte
}

// ScryfallGet handles GET /sf/... routes, caching successful lookups and rewriting
// Scryfall 404 error objects to 200 (preserving "status": 404 in JSON).
func (c *Client) ScryfallGet(ctx context.Context, pathWithQuery string) (status int, body []byte, route string, isErrorObj bool, err error) {
	route = strings.SplitN(pathWithQuery, "?", 2)[0]
	if !sfGetRouteRe.MatchString(route) {
		return http.StatusNotFound, []byte(`{"object":"error","details":"Not relayed"}`), route, true, nil
	}
	ttl := config.CardTTL
	if route == "/cards/search" || route == "/cards/autocomplete" {
		ttl = config.SearchTTL
	}
	ckey := "get:" + pathWithQuery

	var res sfGetResult
	if hit, ok := c.cache.GetRaw(ckey, ttl); ok {
		res = sfGetResult{status: http.StatusOK, raw: hit}
	} else {
		val, sfErr := c.cache.Do(ckey, func() (any, error) {
			if hit, ok := c.cache.GetRaw(ckey, ttl); ok {
				return sfGetResult{status: http.StatusOK, raw: hit}, nil
			}
			st, raw, err := c.Scryfall(context.WithoutCancel(ctx), pathWithQuery, nil)
			if err != nil {
				return nil, err
			}
			if st == http.StatusOK {
				c.cache.PutRaw(ckey, raw)
			}
			return sfGetResult{status: st, raw: raw}, nil
		})
		if sfErr != nil {
			return http.StatusBadGateway, []byte("Could not reach Scryfall"), route, true, sfErr
		}
		res = val.(sfGetResult)
	}

	var obj map[string]any
	if json.Unmarshal(res.raw, &obj) == nil && obj != nil {
		if strVal(obj["object"]) == "error" {
			isErrorObj = true
			if res.status == http.StatusNotFound {
				if _, hasStatus := obj["status"]; !hasStatus {
					obj["status"] = 404
				}
				if rewritten, mErr := json.Marshal(obj); mErr == nil {
					res.raw = rewritten
				}
				res.status = http.StatusOK
			}
		}
	}
	return res.status, res.raw, route, isErrorObj, nil
}

// FetchCardByID resolves card metadata by Scryfall UUID for instance art verification.
func (c *Client) FetchCardByID(ctx context.Context, cardID string) (int, *store.CardMeta, error) {
	ckey := IdentKey(map[string]any{"id": cardID})
	if hit, ok := c.cache.GetRaw(ckey, config.CardTTL); ok {
		var meta store.CardMeta
		if json.Unmarshal(hit, &meta) == nil && meta.ID != "" {
			return http.StatusOK, &meta, nil
		}
	}
	st, raw, err := c.Scryfall(ctx, "/cards/"+cardID, nil)
	if err != nil {
		return http.StatusServiceUnavailable, nil, err
	}
	if st != http.StatusOK {
		return st, nil, nil
	}
	var meta store.CardMeta
	if err := json.Unmarshal(raw, &meta); err != nil || meta.ID != cardID {
		return http.StatusBadRequest, nil, nil
	}
	c.cache.PutRaw(ckey, raw)
	return http.StatusOK, &meta, nil
}

// Symbol fetches Scryfall's symbol index or individual mana symbol SVG with caching.
func (c *Client) Symbol(ctx context.Context, name string) ([]byte, bool, error) {
	if !symNameRe.MatchString(name) {
		return nil, false, nil
	}
	ckey := "sym:" + name
	if hit, ok := c.cache.GetString(ckey, config.SymbolTTL); ok {
		return []byte(hit), true, nil
	}

	val, err := c.cache.Do(ckey, func() (any, error) {
		if hit, ok := c.cache.GetString(ckey, config.SymbolTTL); ok {
			return []byte(hit), nil
		}
		body, err := c.fetchSymbol(context.WithoutCancel(ctx), name)
		if err != nil {
			return nil, err
		}
		c.cache.PutString(ckey, string(body))
		return body, nil
	})
	if err != nil {
		return nil, true, err
	}
	return val.([]byte), true, nil
}

func (c *Client) fetchSymbol(ctx context.Context, name string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if name == "index.json" {
		if err := c.waitSFSlot(reqCtx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.scryfallBase+"/symbology", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("scryfall symbology HTTP %d", resp.StatusCode)
		}
		raw, err := ReadUpstream(resp.Body, config.MaxUpstream)
		if err != nil {
			return nil, err
		}
		var parsed struct {
			Data []struct {
				Symbol string `json:"symbol"`
				SVGURI string `json:"svg_uri"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, err
		}
		out := make(map[string]string, len(parsed.Data))
		for _, item := range parsed.Data {
			if m := symSVGURIRe.FindStringSubmatch(item.SVGURI); m != nil {
				out[item.Symbol] = "/sym/" + m[1]
			}
		}
		return json.Marshal(out)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.scryfallSVGBase+"/card-symbols/"+name, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("scryfall svg HTTP %d", resp.StatusCode)
	}
	body, err := ReadUpstream(resp.Body, 256*1024)
	if err != nil {
		return nil, err
	}
	head := body[:min(len(body), 2048)]
	if !bytes.Contains(head, []byte("<svg")) {
		return nil, fmt.Errorf("not an svg")
	}
	return body, nil
}

func anyToString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	default:
		return fmt.Sprintf("%v", x)
	}
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}
