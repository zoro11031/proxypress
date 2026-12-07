# Proxy Press v0.12.1

## Card-adding & workspace redesign

- **Unified 3-tab Add cards dialog.** Paste a decklist, Moxfield/Archidekt link, or drop/choose `.txt`/`.dec`/`.csv`/`.json`/`.xml` files in **Decklist & link** (with an inline Add / Replace toggle), drop or paste card images and launch the Card Maker in **Images & custom**, or add needed tokens and browse deck ideas in **Tokens & ideas**. Offline artwork folder tools moved cleanly into **Backups & data**.
- **Smarter sidebar Quick Add.** Type natural MTG syntax (`4 Lightning Bolt`, `2x Sol Ring (CMM) 410`) with rich full-width autocomplete (highlighted match, `+N` pill, cached mana cost/type, and `×N in deck` count), inline loading feedback, inline typo suggestions right beneath the input on misses, and automatic handoff to the Add cards dialog when pasting a multi-line list or deck URL.
- **Single-step inline typo recovery.** When an imported list contains misspelled cards, the review dialog now fetches close matches inline so you can include fixes (individually or all at once) and finish importing in a single click — and unmatched decklists show one-click **Add** / **Add all suggestions** directly inside the Add cards dialog.
- **Consistent empty-deck layout & Quick print by default.** Opens into a temporary Quick print workspace without spawning empty saved decks or shifting the sidebar when adding your first card. Create, rename, duplicate, or delete saved decks inline (with Undo), or promote a Quick print via **Save as deck…**.
- **Bulk card selection, actionable preflight warnings & UI polish.** Select ranges or individual copies to bulk delete with Undo, resolve art/preflight warnings directly from the status bar, and enjoy clearer header labels (`Help`, `Backups`), calmer segmented toggles so **Download PDF** is the sole primary CTA, sticky Calibrate save bar, and immediate **Reset settings** with Undo.

## Accounts, sync & security

- **Optional user accounts & sync.** Sign in with remember-me sessions to sync decks, artwork, presets, alignment profiles, and color defaults across devices, with guided local deck migration on first sign-in.
- **Hardened server & updated desktop runtime.** Layered Layer-7 DDoS protection, rate limiting, Slowloris guards, strict same-origin CSRF checks, and updated Electron (`45.6.1`), `electron-builder` (`26.18.x`), and jsPDF to patch CVEs.

## Print settings & alignment

- **Print settings, rebuilt.** Paper size, sheet direction, and **Alignment profile** each appear once. With a Silhouette cutter, Portrait picks Card Maker borderless (9 upright cards on a portrait page) and Landscape picks standard (8 cards). Saved layouts store only the sheet so loading one never overwrites alignment, colors, or printer.
- **Front offset on Card Maker templates & ProxyJak 310gsm built-in profile.** Shift the entire Card Maker page (cards + registration marks together) when thick cardstock feeds off-center, and start from the measured `Canon MF753Cdw II · ProxyJak 310gsm` long-edge auto-duplex profile.
- **High-visibility hand-cut guides.** Hand-cut guides default to bright red (`#ff331a`) for clearer visibility on dark card borders.

## Color & foil

- **Prepress color pipeline V2 & scan-based color calibration.** S-curve Contrast, gamut-safe Saturation, shadow-chroma-preserving Midtones, Shadows lift, and chroma-weighted Foil tint — plus a **Calibrate color from scan** tool that fits your printer's tone curve against a scanned card.
- **Saved Standard & Foil color defaults auto-apply.** Your saved Standard and Foil color defaults now apply automatically when loading decks, opening or reloading Quick print, or restoring backups (while preserving deliberate per-deck color tweaks).
- **3 × 3 foil test sheet & optional white underbase PDF (pass 1).** Test Midtones (`100 / 115 / 130`) × Shadows (`0 / 30 / 60`) on one foil sheet, and optionally export a pass-1 white toner mask (**Smart mask** or **Uniform coat**) aligned 1:1 with the color PDF.
