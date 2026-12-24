// SPDX-License-Identifier: GPL-3.0-or-later

package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"proxypress/internal/cache"
)

func TestMPCSingleflightAndHTTPErrorJSON(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("<html>503</html>"))
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{MPCBase: srv.URL, ScryfallDelay: -1})

	var wg sync.WaitGroup
	statuses := make([]int, 4)
	bodies := make([][]byte, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			statuses[idx], bodies[idx], _ = rc.MPC(context.Background(), http.MethodGet, "2/sources/", nil)
		}(i)
	}
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("expected 1 coalesced upstream call, got %d", calls.Load())
	}
	for i := range statuses {
		var errObj map[string]string
		if statuses[i] != http.StatusServiceUnavailable || json.Unmarshal(bodies[i], &errObj) != nil || errObj["name"] != "Relay error" {
			t.Fatalf("caller %d got unexpected status=%d body=%q", i, statuses[i], bodies[i])
		}
	}

	// Disallowed endpoint returns 404 without upstream call.
	st, _, _ := rc.MPC(context.Background(), http.MethodGet, "2/forbidden/", nil)
	if st != http.StatusNotFound || calls.Load() != 1 {
		t.Fatalf("expected 404 without upstream call, got st=%d calls=%d", st, calls.Load())
	}
}

func TestNoRedirectRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{ScryfallBase: srv.URL, ScryfallDelay: -1})

	_, _, err := rc.Scryfall(context.Background(), "/cards/named?exact=Sol+Ring", nil)
	if err == nil || !strings.Contains(err.Error(), "redirects are not allowed") {
		t.Fatalf("expected redirect rejection error, got %v", err)
	}
}

func TestScryfallCollectionAnd404Rewrite(t *testing.T) {
	cardID := "11111111-1111-4111-8111-111111111111"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/cards/collection":
			_, _ = w.Write([]byte(`{"object":"list","not_found":[],"data":[{"id":"` + cardID + `","name":"Sol Ring","set":"cmd","collector_number":"261"}]}`))
		case "/cards/search":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"object":"error","code":"not_found","status":404,"details":"No cards found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{ScryfallBase: srv.URL, ScryfallDelay: -1})

	if !IdentMatch(map[string]any{"id": strings.ToUpper(cardID)}, map[string]any{"id": cardID}) {
		t.Fatal("IdentMatch should handle uppercase UUID")
	}

	st, raw, err := rc.ScryfallCollection(context.Background(), []map[string]any{{"name": "Sol Ring"}})
	if err != nil || st != 200 || !strings.Contains(string(raw), "Sol Ring") {
		t.Fatalf("ScryfallCollection 1 failed: st=%d raw=%s err=%v", st, raw, err)
	}
	// Second lookup by id or name should hit per-card cache.
	_, _, _ = rc.ScryfallCollection(context.Background(), []map[string]any{{"id": cardID}})
	if calls.Load() != 1 {
		t.Fatalf("expected cached card by id without 2nd upstream call, calls=%d", calls.Load())
	}

	// 404 error object rewritten to 200 preserving status=404 in JSON.
	st, body, _, isErr, err := rc.ScryfallGet(context.Background(), "/cards/search?q=nothing")
	if err != nil || st != http.StatusOK || !isErr || !strings.Contains(string(body), `"status":404`) {
		t.Fatalf("expected rewritten 200 error object, got st=%d isErr=%v body=%s err=%v", st, isErr, body, err)
	}
}

func TestDeckRelayMoxfieldAndArchidekt(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasPrefix(r.URL.Path, "/v2/decks/all/") {
			_, _ = w.Write([]byte(`{
				"name": "Fixture",
				"commanders": {"a": {"quantity": 1, "card": {"name": "Commander Eesha", "set": "jud", "cn": "8"}}},
				"mainboard": {"b": {"quantity": 2, "card": {"name": "Forest"}}}
			}`))
			return
		}
		if r.URL.Path == "/api/decks/123/" {
			_, _ = w.Write([]byte(`{
				"name": "Archive",
				"categories": [{"name": "Maybeboard", "includedInDeck": false}],
				"cards": [
					{"quantity": 1, "categories": ["Maybeboard"], "card": {"name": "Excluded"}},
					{"quantity": 2, "categories": ["Sideboard", "Tokens"], "card": {"name": "Treasure"}}
				]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{MoxfieldBase: srv.URL, ArchidektBase: srv.URL})

	st, raw, _ := rc.Deck(context.Background(), "https://moxfield.com/decks/fixture")
	var res struct {
		Text string    `json:"text"`
		Rows []deckRow `json:"rows"`
	}
	if st != 200 || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("moxfield failed: st=%d raw=%s", st, raw)
	}
	if res.Text != "1 Commander Eesha (JUD) 8\n2 Forest" && res.Text != "2 Forest\n1 Commander Eesha (JUD) 8" {
		// Note: commanders board iterates before mainboard, both rows must be present.
		t.Fatalf("unexpected moxfield text: %q", res.Text)
	}
	if res.Rows[0].Section != "commanders" || res.Rows[1].Section != "mainboard" {
		t.Fatalf("unexpected moxfield sections: %+v", res.Rows)
	}

	// Second call hits v2 cache.
	_, _, _ = rc.Deck(context.Background(), "https://moxfield.com/decks/fixture")
	if calls.Load() != 1 {
		t.Fatalf("expected moxfield cache hit, calls=%d", calls.Load())
	}

	st, raw, _ = rc.Deck(context.Background(), "https://archidekt.com/decks/123")
	if st != 200 || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("archidekt failed: st=%d raw=%s", st, raw)
	}
	if res.Text != "2 Treasure" || len(res.Rows) != 1 || res.Rows[0].Section != "Sideboard, Tokens" {
		t.Fatalf("unexpected archidekt result: %+v", res)
	}
}

func TestDeckRelayMoxfieldOrderIsStable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"mainboard": {
			"k1": {"quantity": 1, "card": {"name": "Zebra"}},
			"k2": {"quantity": 1, "card": {"name": "opt"}},
			"k3": {"quantity": 1, "card": {"name": "Forest", "set": "b", "cn": "2"}},
			"k4": {"quantity": 1, "card": {"name": "Forest", "set": "a", "cn": "1"}},
			"k5": {"quantity": 1, "card": {"name": "Duress"}},
			"k6": {"quantity": 1},
			"k7": null
		}}`))
	}))
	defer srv.Close()

	const want = "1 Duress\n1 Forest (B) 2\n1 Forest (A) 1\n1 opt\n1 Zebra"
	for range 20 {
		c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
		rc := New(c, Options{MoxfieldBase: srv.URL})
		st, raw, _ := rc.Deck(context.Background(), "https://moxfield.com/decks/order")
		var res struct {
			Text string `json:"text"`
		}
		if st != 200 || json.Unmarshal(raw, &res) != nil || res.Text != want {
			t.Fatalf("got st=%d text=%q, want %q", st, res.Text, want)
		}
	}
}

func TestCollectionNameCachePrefersCardOverToken(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"data": [
			{"id": "t", "name": "Elf", "layout": "token", "set": "ttst", "collector_number": "1"},
			{"id": "c", "name": "Elf", "layout": "normal", "set": "tst", "collector_number": "2"}
		]}`))
	}))
	defer srv.Close()
	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{ScryfallBase: srv.URL})
	token := map[string]any{"set": "ttst", "collector_number": "1"}
	name := map[string]any{"name": "Elf"}
	if st, _, err := rc.ScryfallCollection(context.Background(), []map[string]any{token, name}); st != 200 || err != nil {
		t.Fatalf("collection failed: st=%d err=%v", st, err)
	}
	st, raw, err := rc.ScryfallCollection(context.Background(), []map[string]any{name})
	if st != 200 || err != nil || calls.Load() != 1 || !strings.Contains(string(raw), `"id": "c"`) && !strings.Contains(string(raw), `"id":"c"`) {
		t.Fatalf("expected the cached card, not the token: st=%d calls=%d raw=%s err=%v", st, calls.Load(), raw, err)
	}
}

func TestSuggestionsRelay(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/pages/cards/snapcaster-mage.json":
			_, _ = w.Write([]byte(`{
				"similar": ["Mission Briefing"],
				"container": {"json_dict": {"cardlists": [
					{"tag": "topcommanders", "cardviews": [{"name": "Excluded commander"}]},
					{"tag": "highliftcards", "cardviews": [{"name": "Torrential Gearhulk"}]}
				]}}
			}`))
		case "/pages/cards/oversized-response.json":
			_, _ = w.Write([]byte(strings.Repeat("x", 2*1024*1024+1)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{EDHRECBase: srv.URL})

	st, raw, _ := rc.Suggestions(context.Background(), "snapcaster-mage")
	var parsed suggestResponse
	if st != 200 || json.Unmarshal(raw, &parsed) != nil {
		t.Fatalf("suggestions failed: st=%d raw=%s", st, raw)
	}
	if len(parsed.Cards) != 2 || parsed.Cards[0].Name != "Mission Briefing" || parsed.Cards[1].Name != "Torrential Gearhulk" {
		t.Fatalf("unexpected suggestions: %+v", parsed.Cards)
	}

	// Cached second call
	_, _, _ = rc.Suggestions(context.Background(), "snapcaster-mage")
	if calls.Load() != 1 {
		t.Fatalf("expected cache hit, calls=%d", calls.Load())
	}

	// Invalid slug rejected with 404
	if st, _, _ := rc.Suggestions(context.Background(), "https://evil.example"); st != 404 {
		t.Fatalf("expected 404 for invalid slug, got %d", st)
	}

	// Oversized response returns 502
	if st, _, _ := rc.Suggestions(context.Background(), "oversized-response"); st != 502 {
		t.Fatalf("expected 502 for oversized response, got %d", st)
	}
}

func TestIsAllowedMPCPath(t *testing.T) {
	if !IsAllowedMPCPath("2/editorSearch/") || !IsAllowedMPCPath("2/sources/?foo=bar") {
		t.Fatal("expected allowed MPC paths to pass")
	}
	if IsAllowedMPCPath("2/forbidden/") || IsAllowedMPCPath("../etc/passwd") || IsAllowedMPCPath("") {
		t.Fatal("expected disallowed MPC paths to fail")
	}
}

func TestScryfallCollectionLargeIDsAndMalformedEntries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Leading null entry tests slice alignment; large integer IDs test json.Number decoding.
		_, _ = w.Write([]byte(`{
			"object": "list",
			"not_found": [],
			"data": [
				null,
				{"id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "name": "Large ID Card", "mtgo_id": 12345678, "multiverse_ids": [87654321]}
			]
		}`))
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{ScryfallBase: srv.URL, ScryfallDelay: -1})

	idents := []map[string]any{
		{"mtgo_id": json.Number("12345678")},
		{"multiverse_id": json.Number("87654321")},
	}
	st, _, err := rc.ScryfallCollection(context.Background(), idents)
	if err != nil || st != http.StatusOK {
		t.Fatalf("ScryfallCollection failed: st=%d err=%v", st, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream call, got %d", calls.Load())
	}

	// Second lookup by mtgo_id and multiverse_id must hit cache with the real card object, not null.
	st2, raw2, err2 := rc.ScryfallCollection(context.Background(), idents)
	if err2 != nil || st2 != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("expected cache hit without 2nd upstream call: st=%d calls=%d err=%v", st2, calls.Load(), err2)
	}
	if strings.Contains(string(raw2), "null") || !strings.Contains(string(raw2), "Large ID Card") {
		t.Fatalf("cached collection payload misaligned or missing card: %s", raw2)
	}
}

func TestDeckRelayUseNumberAndZeroQuantity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v2/decks/all/") {
			_, _ = w.Write([]byte(`{
				"name": "Numeric Deck",
				"mainboard": {
					"a": {"quantity": 0, "card": {"name": "Zero Copy", "set": "tst", "cn": 1234567}}
				}
			}`))
			return
		}
		if r.URL.Path == "/api/decks/999/" {
			_, _ = w.Write([]byte(`{
				"name": "Archidekt Numeric",
				"categories": [],
				"cards": [
					{"quantity": 0, "categories": ["Main"], "card": {"name": "Zero Arch", "edition": {"editioncode": "tst"}, "collectorNumber": 7654321}}
				]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{MoxfieldBase: srv.URL, ArchidektBase: srv.URL})

	st, raw, _ := rc.Deck(context.Background(), "https://moxfield.com/decks/num")
	if st != http.StatusOK || !strings.Contains(string(raw), "0 Zero Copy (TST) 1234567") {
		t.Fatalf("moxfield numeric formatting failed: st=%d raw=%s", st, raw)
	}

	st, raw, _ = rc.Deck(context.Background(), "https://archidekt.com/decks/999")
	if st != http.StatusOK || !strings.Contains(string(raw), "0 Zero Arch (TST) 7654321") {
		t.Fatalf("archidekt numeric formatting failed: st=%d raw=%s", st, raw)
	}
}

func TestCoalescedCallerSurvivesLeaderCancellation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
	rc := New(c, Options{MPCBase: srv.URL, ScryfallDelay: -1})

	leaderCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, _ = rc.MPC(leaderCtx, http.MethodGet, "2/sources/", nil)
	}()
	time.Sleep(10 * time.Millisecond)
	st, body, _ := rc.MPC(context.Background(), http.MethodGet, "2/sources/", nil)
	wg.Wait()
	if st != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("coalesced caller got status=%d body=%q after leader canceled", st, body)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream call, got %d", calls.Load())
	}
}

func TestDeckAndSuggestionsFailedFlightReturn502(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"ok","similar":[]}`))
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name string
		key  string
		call func(rc *Client) (int, []byte, error)
	}{
		{"suggest", "suggest:sol-ring", func(rc *Client) (int, []byte, error) {
			return rc.Suggestions(context.Background(), "sol-ring")
		}},
		{"deck", "deck:v2:moxfield:abc123", func(rc *Client) (int, []byte, error) {
			return rc.Deck(context.Background(), "https://moxfield.com/decks/abc123")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)
			rc := New(c, Options{EDHRECBase: srv.URL, MoxfieldBase: srv.URL, ScryfallDelay: -1})

			started := make(chan struct{})
			release := make(chan struct{})
			leaderDone := make(chan struct{})
			go func() {
				defer close(leaderDone)
				defer func() { _ = recover() }()
				_, _ = c.Do(tc.key, func() (any, error) {
					close(started)
					<-release
					panic("leader failed")
				})
			}()
			<-started

			type result struct {
				status int
				body   []byte
			}
			resCh := make(chan result, 1)
			go func() {
				st, body, _ := tc.call(rc)
				resCh <- result{st, body}
			}()
			time.Sleep(100 * time.Millisecond)
			close(release)
			<-leaderDone

			select {
			case res := <-resCh:
				var obj map[string]string
				if res.status != http.StatusBadGateway || json.Unmarshal(res.body, &obj) != nil || obj["message"] == "" {
					t.Fatalf("expected 502 JSON error, got status=%d body=%q", res.status, res.body)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for coalesced caller")
			}
		})
	}
}

func TestWaitSFSlotHonorsContext(t *testing.T) {
	rc := New(cache.NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour), Options{ScryfallDelay: 2 * time.Second})
	if err := rc.waitSFSlot(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := rc.waitSFSlot(ctx)
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("expected prompt context error, got err=%v after %v", err, time.Since(start))
	}
}
