# Proxy Press v0.16.1

## Presets and save status

- Added an explicit **Save** button beside the preset selector.
- Added a live save-state label to the pinned print-settings footer.
- Preset save actions now persist the current print settings immediately.

## Artwork and printing

- Improved community-art matching by ranking exact names first and fetching all remaining hits when autofill misses an exact match.
- Polished print settings, card rows, mobile issue feedback, template labels, undo coverage, and UI copy.
- Added duplex PDF splitting, sheet ranges, CSV import, and animation fixes.

## Go HTTP backend

- Rewrote the self-hosted HTTP server in Go (`cmd/proxypress-server` and `internal/{auth,cache,config,httpserver,ratelimit,relay,store}`), replacing the Python `ThreadingHTTPServer` runtime in the Docker image with a static `CGO_ENABLED=0` binary.
- Preserved full compatibility with existing `shares.sqlite3` and `accounts.sqlite3` databases (via pure-Go `modernc.org/sqlite`), `CACHE/session.key` session signing, 310,000-iteration `pbkdf2_sha256` password hashes, disk cache entries, CSP `<script>` hash injection, and CLI/environment configuration.
- Preserved all HTTP endpoints, security headers, ETag/304 handling, multi-tier rate limiting, Slow-POST and header/URI limits, and upstream relays for Scryfall, community art search, Moxfield, Archidekt, and EDHREC.
- Updated `Dockerfile` to a multi-stage `golang:1.27-alpine` build targeting `alpine:3.21` as a non-root user.
- Added an opt-in `PROXYPRESS_SERVER_CMD` hook to `tools/shares-check.py` and `tools/console-check.js` so those HTTP verification checks run against the Go binary.
