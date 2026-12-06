# Proxy Press v0.12.0

## Workspace & Quick print

- **Quick print by default & redesigned Deck Picker.** Opens into a temporary Quick print workspace without spawning empty saved decks or clobbering saved projects, preserving your printer, alignment, cutting, and color settings while keeping deck-specific cardbacks isolated. Create, rename, duplicate, or delete saved decks inline (with Undo), or promote a Quick print via **Save as deck…**.
- **Sidebar Quick Add & in-modal unmatched card suggestions.** Type a card name directly at the top of the card list with live Scryfall autocomplete and Enter-to-add. Unmatched decklist typos now appear directly inside the **Add cards** dialog with one-click **Add** and **Add all suggestions**.
- **Bulk card selection & actionable preflight warnings.** Select ranges or individual copies to bulk delete with Undo, and resolve missing-art or preflight warnings directly from the status bar.
- **Good UI polish.** Clearer header labels (`Help`, `Backups`), calmer segmented toggles so **Download PDF** stands out as the sole primary CTA, sticky Calibrate save bar with single-sided back-field collapse, manual-flip accordion inside auto-duplex Print instructions, and immediate **Reset settings** with Undo.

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
