# One print setup that saves itself

2026-12-07. Approach A, chosen by the user.

## Why

The user kept losing hand-tuned alignment and could not tell which control
kept what. The Print settings panel saves a setup in four places: the
Alignment profile picker (printer + alignment per sheet), Saved layouts
(sheet arrangement), the Stock menu (colour sliders), and a full copy of all
of it inside every deck, Quick print included. Each has its own dropdown or
"…" menu, and the per-deck copy silently wins when it is stale.

The user prints the same way almost every time. The only regular difference
is **Silhouette or hand cut**. Everything else (printer, paper, stock,
alignment) is effectively one setup.

## Goals

- One print setup per account. It saves as soon as anything changes. No save
  button, no profile to pick, nothing to remember.
- The same setup for every deck and for Quick print.
- "Cut with: Silhouette | By hand" is the one switch. Each side remembers its
  own sheet (paper, direction, card size, template, bleed, margins, guides,
  marks) and its own alignment, so switching brings back what was last used
  for that kind of print.
- The panel says plainly that it saves automatically.

## Non-goals

- Multiple printers or multiple named setups. If that is needed later it is a
  new request.
- Changing how alignment is measured (Calibrate, the duplex wizard, the scan
  workflow), how the PDF is built, or Order mode's settings.
- Redesigning Color & output beyond removing its save menu.

## Anti-goals (failure even if it works)

- Any path where a number the user entered is replaced by an older one
  without the user doing it.
- A dropdown or menu whose job is saving or loading settings.
- Losing existing profiles, layouts or colour defaults during migration.

## Approaches considered

- **A. One setup that saves itself (chosen).** Removes the pickers. Least to
  understand. Cost: no named alternatives.
- B. Two named setups ("Silhouette", "Hand cut") in one picker. Handles a
  second printer, but keeps a dropdown and a manage menu the user does not
  need.
- C. Keep the panel and only autosave. Least work; leaves the maze.

## Design

### Where the setup lives

`S.setup = {cut: 'silhouette' | 'hand', printer, silhouette: {...}, hand: {...}}`,
stored in the account's `ui` record (synced like `ui.settings` is today).
Each side holds every print setting that is about the printer and sheet:
the sheet keys (today's `LAYOUT_SAVE_KEYS`), the alignment keys
(`CAL_KEYS` plus `duplexMethod`, `duplexFlip`), and the colour keys
(`stock` and `PRESET_IMAGE_KEYS`).

Builder's call: colour is shared across both sides rather than per side. The
user named only the cut method as varying; the same stock goes through the
printer either way. Store colour once at `S.setup.color`.

Alignment stays keyed per sheet inside each side (the existing
`calSlotKey` slots and `byDuplex`), because a Letter landscape set is not an
A4 portrait set. That logic (`calSlotFor`, turning, fallbacks) is kept as is.

`S.settings` remains the live object every renderer reads. It is built from
`S.setup` (active side + colour) plus the deck's own keys. Every change to a
setup key writes it into `S.setup` and saves.

### What stays per deck

Only what belongs to the cards: `backs`, `backImage`, `backImageBleed`,
`dfcMode`/`dfcChosen`, the deck's cardback, and `calibrationState`
provenance. `d.printSettings` stops carrying sheet, alignment and colour
keys; on load they are ignored. `activateDeck` no longer replaces the setup.

### Panel

```
Print settings
  Cut with   [ Silhouette | By hand ]
  Sheet      paper, direction, card size, template, cutting/layout options
  Printing   printer, print dialog settings, card backs
  Alignment  summary line   [Calibrate…]
  Color      [ Standard | Foil ]  sliders
  ✓ Saved automatically · same for every deck
```

Removed: the profile bar (`#panelProfile`, `#profileMenu`, `#profileState`),
the Saved layouts row and its menu, the Stock "…" menu. Stock becomes a
two-button toggle. "Cut with" moves to the top of the panel because it is the
one switch.

### Measured built-ins

`BUILTIN_CAL_PROFILES` stop being pickable. In Calibrate, a button "Use
measured values: Canon MF753Cdw II · ProxyJak 310gsm" appears when a built-in
has a set for the current printer and sheet. It writes those numbers into the
setup with an Undo toast.

### Migration (once, on first load after the update)

1. The active alignment profile (or, with none, the current `S.settings`)
   becomes the setup. Its slots go to the side matching each slot's
   `silhouette` value where known, otherwise to the side the current
   `S.settings.silhouette` names. Builder's call: a slot with no cut method
   recorded is copied to both sides, since an offset measured on a sheet is
   the printer's, not the cut method's.
2. The current sheet keys become the active side's sheet. The other side
   starts from the most recent deck that used the other cut method, or from
   the built-in defaults for it.
3. Saved colour defaults for the current stock become `S.setup.color`.
4. Every other alignment profile, saved layout and colour default is kept
   untouched under `ui.legacy` and is listed in Backups & data with a
   "Use these numbers" action that copies one into the setup with Undo.
   Nothing is deleted.

Backup files and shared deck files that contain `printSettings` keep
importing: their deck-only keys are used, the rest is ignored, and Import
from backup offers "Also use this backup's print setup" as an opt-in.

### Saving

A single `saveSetup()` after any change to a setup key: typed alignment,
Calibrate, duplex wizard, paper/direction/template changes, printer, stock,
sliders. Undo toasts keep working by restoring into `S.setup`.

## Constraints

- One HTML file, strict CSP: check with `node tools/console-check.js` and
  the relevant `--probe` files.
- Account sync and backups must round-trip the new `ui.setup` and
  `ui.legacy`.
- The user's uncommitted work from another session is already in
  `proxy-press.html`; it is committed as its own baseline before this starts.
- Probes asserting the old pickers (calprofile, calibration-status,
  settings-panel, project-settings, quick-print) are rewritten, not deleted.

## Left to the builder

Exact copy, the order of sections below Cut with, how the Backups & data
legacy list looks, and which existing helpers to fold together.
