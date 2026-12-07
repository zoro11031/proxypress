# One Print Setup Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the alignment-profile, saved-layout and stock-default pickers with one account-wide print setup that saves itself, with Silhouette / hand cut as the only switch.

**Architecture:** `S.setup` holds two sides (`silhouette`, `hand`), each with its sheet keys and a private alignment profile (`{id, name, printer:null, settings:<calSlots>}`) that the existing `calSlotFor` / `resolveAppliedCalibration` / `keepAlignmentInProfile` machinery uses as the active profile. Colour per stock reuses `S.standardColorDefaults` / `S.foilColorDefaults`, now written on every save. `save()` captures `S.settings` into the setup; `activateDeck` builds `S.settings` from the setup plus the deck's own keys.

**Tech Stack:** single-file `proxy-press.html`, probes run with `node tools/console-check.js --probe`.

**Spec:** `docs/superpowers/specs/2026-12-07-one-print-setup-design.md`

## Global Constraints

- Nothing the user entered is ever replaced by an older value without an action of theirs.
- No dropdown or menu whose job is saving or loading settings remains in the print panel.
- Old profiles, layouts and colour defaults are kept (`S.calibrationProfiles`, `S.presets`, kv `presets`), never deleted.
- Deck-only keys: `backs`, `backImage`, `backImageBleed`, `dfcMode`, `dfcChosen`.
- Strict CSP: `node tools/console-check.js` must PASS.

## Review Focus

- Account sign-in / sync pull: the setup's nested alignment slots survive `storeServerStateLocally` (today's `cleanCalibrationProfile` drops them).
- Switching Silhouette → hand → Silhouette returns the exact Silhouette paper, template and alignment.
- Opening an old deck with stale `printSettings` does not change the setup.
- First load after upgrade with an active built-in or user profile keeps the numbers currently on screen.
- Undo on an alignment edit restores the setup's stored value too.

---

### Task 1: Setup model, migration, sync

**Files:** Modify `proxy-press.html` (S init ~2781, `save` ~2836, `load` ~2887-2930, `activateDeck` ~6741, profile helpers ~12300-12440, account payload ~16455, `storeServerStateLocally` ~16530). Test: rewrite `tools/project-settings-probe.js`.

**Interfaces (produces):**
- `DECK_ONLY_KEYS`, `SIDE_KEYS` (PRESET_KEYS minus colour keys, `stock`, `whiteBase*`, DECK_ONLY_KEYS), `COLOR_SETUP_KEYS = ['stock','whiteBase','whiteBaseStrength','whiteBaseRegPads']`.
- `cutSide(s = S.settings) -> 'silhouette'|'hand'`
- `captureSetup()` — writes `S.settings` into `S.setup.sides[cutSide()]`, colours into the stock default, `S.setup.color`.
- `settingsFromSetup(deckSettings, side = S.setup.cut) -> settings`
- `setupProfile(side = cutSide()) -> profile` (stable object stored at `S.setup.sides[side].cal`)
- `migrateSetup(ui) -> setup`; `cleanSetup(raw) -> setup|null` (keeps nested slot objects and `byDuplex`).

- [ ] Probe asserts: decks share one setup; edit in deck A visible in deck B; reload keeps it; old ui without `setup` migrates with current numbers; `cleanSetup` round-trip keeps `letter/landscape.byDuplex['auto/long'].backOffsetX`.
- [ ] Implement; `S.calibrationProfileId` always equals `setupProfile().id`; `calProfiles()` = built-ins + both setup profiles.
- [ ] Run probe + calibration probes → PASS.

### Task 2: Cut switch remembers each side

- [ ] `switchCut(side)`: `captureSetup()`; if the target side has sheet keys, apply them + `resolveAppliedCalibration()`; else existing `applyCameoLayout` / `applyRotaryLayout`. Probe: Silhouette→hand→Silhouette returns paper, template, offsetX.

### Task 3: Panel

- [ ] Cut with moves to the top of the panel. Remove `#profileBar`, `#colorMenu`, Saved layouts row (`renderPresets` renders nothing in the panel). `#stockSel` select becomes seg buttons `#stockStandard` / `#stockFoil`. Reset colours resets to built-in values. Add `#setupSavedNote` "Saved automatically · same for every deck".
- [ ] Update settings-panel, workspace-flow, quick-print, calprofile, calibration-status probes.

### Task 4: Measured values and earlier settings

- [ ] Calibrate: `#useMeasured` button per built-in with a set for this printer and sheet; applies with Undo.
- [ ] Backups & data: "Earlier saved settings" lists `S.calibrationProfiles` and `S.presets` with "Use these numbers" / "Use this sheet", each with Undo.

### Task 5: Verify and ship

- [ ] `python3 -m py_compile proxy-press-server.py`, `node tools/console-check.js`, `node tools/overhaul-check.js` (core tier) → all PASS. Commit, push.
