// SPDX-License-Identifier: GPL-3.0-or-later

package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"proxypress/internal/config"
)

var suggestSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,159}$`)

type suggestCard struct {
	Name  string `json:"name"`
	Score int    `json:"score"`
	Kind  string `json:"kind"`
}

type suggestResponse struct {
	Cards []suggestCard `json:"cards"`
}

type suggestResult struct {
	status int
	body   []byte
}

// Suggestions fetches and caches EDHREC related card recommendations for slug.
func (c *Client) Suggestions(ctx context.Context, slug string) (int, []byte, error) {
	if !suggestSlugRe.MatchString(slug) {
		return http.StatusNotFound, []byte("Not found"), nil
	}
	key := "suggest:" + slug
	if hit, ok := c.cache.GetRaw(key, config.SearchTTL); ok {
		return http.StatusOK, hit, nil
	}

	val, doErr := c.cache.Do(key, func() (any, error) {
		if hit, ok := c.cache.GetRaw(key, config.SearchTTL); ok {
			return suggestResult{status: http.StatusOK, body: hit}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("%s/pages/cards/%s.json", c.edhrecBase, slug), nil)
		if err != nil {
			return suggestResult{status: http.StatusBadGateway, body: []byte(`{"message":"Suggestions are unavailable right now"}`)}, nil
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return suggestResult{status: http.StatusBadGateway, body: []byte(`{"message":"Suggestions are unavailable right now"}`)}, nil
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusNotFound {
			out, _ := json.Marshal(suggestResponse{Cards: []suggestCard{}})
			c.cache.PutRaw(key, out)
			return suggestResult{status: http.StatusOK, body: out}, nil
		}
		if resp.StatusCode >= 400 {
			return suggestResult{status: http.StatusBadGateway, body: []byte(`{"message":"Suggestions are unavailable right now"}`)}, nil
		}

		raw, err := ReadUpstream(resp.Body, 2*1024*1024)
		if err != nil {
			return suggestResult{status: http.StatusBadGateway, body: []byte(`{"message":"Suggestions are unavailable right now"}`)}, nil
		}
		var data struct {
			Similar   []string `json:"similar"`
			Container struct {
				JSONDict struct {
					Cardlists []struct {
						Tag       string `json:"tag"`
						Cardviews []struct {
							Name string `json:"name"`
						} `json:"cardviews"`
					} `json:"cardlists"`
				} `json:"json_dict"`
			} `json:"container"`
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			return suggestResult{status: http.StatusBadGateway, body: []byte(`{"message":"Suggestions are unavailable right now"}`)}, nil
		}

		seen := make(map[string]bool)
		cards := make([]suggestCard, 0, 64)
		add := func(name string, score int, kind string) {
			if name == "" || len(name) > 300 || seen[name] || len(cards) >= 64 {
				return
			}
			seen[name] = true
			cards = append(cards, suggestCard{Name: name, Score: score, Kind: kind})
		}

		for i, name := range data.Similar {
			if i >= 24 {
				break
			}
			add(name, 80-i, "Similar card")
		}
		for _, group := range data.Container.JSONDict.Cardlists {
			base := 0
			switch group.Tag {
			case "highliftcards":
				base = 60
			case "topcards":
				base = 30
			default:
				continue
			}
			for i, cv := range group.Cardviews {
				if i >= 20 {
					break
				}
				add(cv.Name, base-i, "Often played together")
			}
		}

		out, err := json.Marshal(suggestResponse{Cards: cards})
		if err != nil {
			return suggestResult{status: http.StatusBadGateway, body: []byte(`{"message":"Suggestions are unavailable right now"}`)}, nil
		}
		c.cache.PutRaw(key, out)
		return suggestResult{status: http.StatusOK, body: out}, nil
	})
	res, ok := val.(suggestResult)
	if doErr != nil || !ok {
		return http.StatusBadGateway, []byte(`{"message":"Suggestions are unavailable right now"}`), nil
	}
	return res.status, res.body, nil
}
