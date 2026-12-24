// SPDX-License-Identifier: GPL-3.0-or-later

package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"proxypress/internal/config"
)

var deckURLRe = regexp.MustCompile(`^https?://(?:www\.)?(moxfield|archidekt)\.com/decks/([A-Za-z0-9_-]{1,40})(?:[/?#]|$)`)

var moxfieldBoards = []string{
	"commanders",
	"companions",
	"signatureSpells",
	"mainboard",
	"sideboard",
	"attractions",
	"stickers",
	"contraptions",
}

type deckRow struct {
	SourceLine string `json:"sourceLine"`
	Section    string `json:"section"`
}

type deckResult struct {
	status int
	body   []byte
}

func moxfieldName(item map[string]any) string {
	card, _ := item["card"].(map[string]any)
	return strings.ToLower(strVal(card["name"]))
}

// Deck imports a public Moxfield or Archidekt deck into Proxy Press's v2 text+rows format.
func (c *Client) Deck(ctx context.Context, rawURL string) (int, []byte, error) {
	m := deckURLRe.FindStringSubmatch(strings.TrimSpace(rawURL))
	if m == nil {
		return http.StatusBadRequest, []byte(`{"message":"Paste a Moxfield or Archidekt deck link"}`), nil
	}
	site, deckID := m[1], m[2]
	key := fmt.Sprintf("deck:v2:%s:%s", site, deckID)

	if hit, ok := c.cache.GetString(key, config.DeckTTL); ok {
		return http.StatusOK, []byte(hit), nil
	}

	apiURL := fmt.Sprintf("%s/v2/decks/all/%s", c.moxfieldBase, deckID)
	siteTitle := "Moxfield"
	if site == "archidekt" {
		apiURL = fmt.Sprintf("%s/api/decks/%s/", c.archidektBase, deckID)
		siteTitle = "Archidekt"
	}

	val, doErr := c.cache.Do(key, func() (any, error) {
		if hit, ok := c.cache.GetString(key, config.DeckTTL); ok {
			return deckResult{status: http.StatusOK, body: []byte(hit)}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
		if err != nil {
			errJSON, _ := json.Marshal(map[string]string{"message": "Could not reach " + siteTitle})
			return deckResult{status: http.StatusBadGateway, body: errJSON}, nil
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			errJSON, _ := json.Marshal(map[string]string{"message": "Could not reach " + siteTitle})
			return deckResult{status: http.StatusBadGateway, body: errJSON}, nil
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 400 {
			msg := fmt.Sprintf("%s returned %d", siteTitle, resp.StatusCode)
			if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
				msg = "Deck not found or not public"
			}
			errJSON, _ := json.Marshal(map[string]string{"message": msg})
			return deckResult{status: http.StatusBadGateway, body: errJSON}, nil
		}

		raw, err := ReadUpstream(resp.Body, config.MaxUpstream)
		if err != nil {
			errJSON, _ := json.Marshal(map[string]string{"message": "Could not reach " + siteTitle})
			return deckResult{status: http.StatusBadGateway, body: errJSON}, nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var payload map[string]any
		if err := dec.Decode(&payload); err != nil || payload == nil {
			errJSON, _ := json.Marshal(map[string]string{"message": "Could not reach " + siteTitle})
			return deckResult{status: http.StatusBadGateway, body: errJSON}, nil
		}

		lines := make([]string, 0)
		rows := make([]deckRow, 0)
		addEntry := func(qty any, name, setCode, cn, section string) {
			if strings.TrimSpace(name) == "" {
				return
			}
			qStr := anyToString(qty)
			if qStr == "" {
				qStr = "1"
			}
			source := fmt.Sprintf("%s %s", qStr, name)
			if setCode != "" && cn != "" {
				source += fmt.Sprintf(" (%s) %s", strings.ToUpper(setCode), cn)
			}
			lines = append(lines, source)
			rows = append(rows, deckRow{SourceLine: source, Section: section})
		}

		if site == "moxfield" {
			for _, board := range moxfieldBoards {
				boardData, ok := payload[board].(map[string]any)
				if !ok {
					continue
				}
				// Boards are keyed by id, and Go visits map keys in random order. Sort by
				// name so the same deck always imports in the same order.
				items := make([]map[string]any, 0, len(boardData))
				for _, key := range slices.Sorted(maps.Keys(boardData)) {
					item, _ := boardData[key].(map[string]any)
					if card, _ := item["card"].(map[string]any); card != nil {
						items = append(items, item)
					}
				}
				slices.SortStableFunc(items, func(a, b map[string]any) int {
					return strings.Compare(moxfieldName(a), moxfieldName(b))
				})
				for _, item := range items {
					card := item["card"].(map[string]any)
					qty := item["quantity"]
					if qty == nil {
						qty = 1
					}
					addEntry(qty, strVal(card["name"]), strVal(card["set"]), anyToString(card["cn"]), board)
				}
			}
		} else {
			skipCats := make(map[string]bool)
			if cats, ok := payload["categories"].([]any); ok {
				for _, rc := range cats {
					cm, ok := rc.(map[string]any)
					if !ok {
						continue
					}
					catName := strVal(cm["name"])
					included, _ := cm["includedInDeck"].(bool)
					if !included && catName != "Sideboard" {
						skipCats[catName] = true
					}
				}
			}
			if cards, ok := payload["cards"].([]any); ok {
				for _, rv := range cards {
					v, ok := rv.(map[string]any)
					if !ok {
						continue
					}
					var catNames []string
					skipped := false
					if rawCats, ok := v["categories"].([]any); ok {
						for _, rc := range rawCats {
							if cs, ok := rc.(string); ok {
								if skipCats[cs] {
									skipped = true
									break
								}
								catNames = append(catNames, cs)
							}
						}
					}
					if skipped {
						continue
					}
					card, _ := v["card"].(map[string]any)
					if card == nil {
						continue
					}
					name := ""
					if oc, ok := card["oracleCard"].(map[string]any); ok {
						name = strVal(oc["name"])
					}
					if name == "" {
						name = strVal(card["name"])
					}
					setCode := ""
					if ed, ok := card["edition"].(map[string]any); ok {
						setCode = strVal(ed["editioncode"])
					}
					qty := v["quantity"]
					if qty == nil {
						qty = 1
					}
					addEntry(qty, name, setCode, anyToString(card["collectorNumber"]), strings.Join(catNames, ", "))
				}
			}
		}

		out, err := json.Marshal(map[string]any{
			"name":    strVal(payload["name"]),
			"text":    strings.Join(lines, "\n"),
			"version": 2,
			"rows":    rows,
		})
		if err != nil {
			return nil, err
		}
		c.cache.PutString(key, string(out))
		return deckResult{status: http.StatusOK, body: out}, nil
	})
	res, ok := val.(deckResult)
	if doErr != nil || !ok {
		return http.StatusBadGateway, []byte(`{"message":"Could not reach ` + siteTitle + `"}`), nil
	}
	return res.status, res.body, nil
}
