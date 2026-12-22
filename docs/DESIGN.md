---
name: Proxy Press
description: Decklist in, print-ready sheet out, laid flat on a graphite cutting mat.
colors:
  graphite-mat: "#1d1e20"
  rail: "#232427"
  rail-raised: "#2d2e32"
  sunk-well: "#17181a"
  hairline-rule: "#3c3e43"
  field-edge: "#74777f"
  chalk-text: "#ecedef"
  pencil-muted: "#a8abb2"
  cerulean-blue: "#3daee9"
  cerulean-blue-fill: "#3daee9"
  cerulean-blue-hover: "#5bc0f2"
  blue-ink: "#b8e5fa"
  focus-blue: "#7bcbf6"
  blue-dark-ink: "#0c1a24"
  sheet-paper: "#f5f6f2"
  warning-amber: "#eed98a"
  danger-coral: "#ff9c95"
  ok-green: "#a1d7aa"
  placeholder-pencil: "#989ba1"
  danger-solid: "#b8372f"
  paper-slot: "#e7e7e3"
  paper-ink: "#5e6065"
  paper-edge: "#a3a5aa"
typography:
  title:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "18px"
    fontWeight: 600
    lineHeight: 1.4
  body:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: 1.4
  label:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "12px"
    fontWeight: 400
    lineHeight: 1.4
  numeral:
    fontFamily: "ui-monospace, SF Mono, Cascadia Mono, DejaVu Sans Mono, Menlo, Consolas, monospace"
    fontSize: "12px"
    fontWeight: 400
    lineHeight: 1.4
    fontFeature: "tnum"
  numeral-strong:
    fontFamily: "ui-monospace, SF Mono, Cascadia Mono, DejaVu Sans Mono, Menlo, Consolas, monospace"
    fontSize: "14px"
    fontWeight: 700
    fontFeature: "tnum"
rounded:
  sm: "3px"
  md: "4px"
  lg: "6px"
spacing:
  s1: "4px"
  s2: "8px"
  s3: "12px"
  s4: "16px"
  s5: "24px"
  control: "36px"
  control-sm: "30px"
  control-touch: "44px"
components:
  button:
    backgroundColor: "{colors.rail-raised}"
    textColor: "{colors.chalk-text}"
    rounded: "{rounded.sm}"
    padding: "6px 11px"
    height: "{spacing.control}"
  button-primary:
    backgroundColor: "{colors.cerulean-blue-fill}"
    textColor: "{colors.blue-dark-ink}"
    rounded: "{rounded.sm}"
    padding: "6px 11px"
    height: "{spacing.control}"
  button-primary-hover:
    backgroundColor: "{colors.cerulean-blue-hover}"
    textColor: "{colors.blue-dark-ink}"
  input:
    backgroundColor: "{colors.sunk-well}"
    textColor: "{colors.chalk-text}"
    rounded: "{rounded.sm}"
    padding: "6px 9px"
  decklist-row:
    backgroundColor: "transparent"
    textColor: "{colors.chalk-text}"
    padding: "6px 0"
    height: "46px"
  section-value:
    backgroundColor: "transparent"
    textColor: "{colors.pencil-muted}"
    typography: "{typography.numeral}"
  section-value-changed:
    textColor: "{colors.warning-amber}"
  dialog:
    backgroundColor: "{colors.rail}"
    textColor: "{colors.chalk-text}"
    rounded: "{rounded.lg}"
---

# Design System: Proxy Press

## Overview

**Creative North Star: "The Cutting Mat & Decklist"**

The workspace is a graphite cutting mat on a print-shop bench. The sheet lies on the mat at true scale, with a millimeter grid behind it that starts at the sheet's own corner and rulers along its top and left edges carrying mm numerals. To the left the deck reads as a tournament decklist: count first, ruled rows, a double-ruled total. To the right the settings panel reads as a job ticket: each section's name on the left, its current value in tabular mono on the right, and the controls folded beneath it. The one live color is cerulean blue, the color of a cut line, and it marks only what is selected, focused, the next action, or something the app changed that the user has not yet accepted.

Density is that of a working tool, not a dashboard. Everything lies flat on the mat. Sections are separated by hairline rules, not boxed. The white sheet is the brightest object on screen and nothing competes with it. Overlays (dialogs, popovers, menus, the toast) are the only things that leave the surface.

The system replaces an earlier glassy dark-SaaS look and refuses its devices: glass bars, glows, boxes nested inside boxes, eyebrow labels and side-stripe callouts.

**Key Characteristics:**
- Graphite neutrals in four close steps, paper white for the sheet only, cerulean blue as the single live color.
- The mat grid and rulers are drawn at the sheet's own scale, so 10 mm on the mat is 10 mm on paper.
- System sans for words in three sizes (12 / 14 / 18); system mono with tabular figures for every number.
- Selection is drawn as crop-mark corners, the same marks the printer gets.
- Flat, ruled sections; only overlays lift.
- Drawn line icons at a 1.5 stroke, never glyphs.

## Colors

Neutral graphite with no hue cast, one saturated cerulean blue, and a paper white kept for the sheet itself.

### Primary
- **Cerulean Blue** (#3daee9): the single live color. Selection (crop marks, the selected-card wash, the selection bar's border), the primary action (Download, Change selected art), cut lines, active segment, and ticket values the app changed until the user accepts them. Text on it is Blue Dark Ink.
- **Cerulean Blue Fill** (#3daee9): the primary button's fill, under dark ink (7.1:1). It reaches 5.4:1 or better on every rail.
- **Cerulean Blue Hover** (#5bc0f2): primary-action hover only.
- **Focus Blue** (#7bcbf6): the 2px keyboard focus outline, offset 2px.
- **Blue Ink** (#b8e5fa): blue-tinted note text, such as the settings-panel note that explains a change ("A double-faced card made this job double-sided.").
- **Blue Dark Ink** (#0c1a24): text on a blue fill.

### Neutral
- **Graphite Mat** (#1d1e20): page background and the mat behind the sheet; also the flat background of settings sections and preset rows.
- **Rail** (#232427): header, side rails and dialog surfaces. One step lighter than the mat.
- **Rail Raised** (#2d2e32): default button fill.
- **Sunk Well** (#17181a): text inputs, selects and textareas sit below the mat.
- **Hairline Rule** (#3c3e43): row rules, section rules, panel edges, ruler minor ticks.
- **Field Edge** (#74777f): control borders and ruler major ticks; at least 3:1 against the mat and the rails, so every control edge is visible.
- **Chalk Text** (#ecedef): primary text, and the double rule over the deck total.
- **Pencil Muted** (#a8abb2): secondary text, ruler numerals, totals' secondary counts.
- **Sheet Paper** (#f5f6f2): the sheet preview only. It is the brightest thing on screen.

### Status
- **Warning Amber** (#eed98a), **Danger Coral** (#ff9c95), **OK Green** (#a1d7aa): text and borders for warnings, destructive actions and success states. They report state; they are never decoration.

The mat grid uses white at very low alpha (#ffffff05 minor, #ffffff0c major); hairline washes use #d4d6da1f and #d4d6da08; the blue wash is Cerulean Blue at 12%.

### Named Rules
**The One Live Color Rule.** Cerulean Blue is the only hue that means "act on this" or "this is the current one". If something is blue, it is selected, focused, the next action, a cut line, or a change awaiting acceptance. Nothing else is blue.

**The Changed-Until-Accepted Rule.** When the app changes a setting on the user's behalf, the section value stays marked in the settings panel, with a note and explicit choices, until the user accepts it. The output never changes silently.

**The Paper Is Brightest Rule.** Sheet Paper is reserved for the sheet. No UI surface is lighter than Chalk Text, and no surface uses the paper color.

## Typography

**Body Font:** system-ui (with -apple-system, Segoe UI, Roboto, sans-serif)
**Label/Mono Font:** ui-monospace (with SF Mono, Cascadia Mono, DejaVu Sans Mono, Menlo, Consolas, monospace)

**Character:** The machine's own sans for words, the machine's own mono for numbers: a printed form, not a brand. No web fonts load for the UI.

### Hierarchy
- **Title** (600-650, 18px, 1.4): column headings (Cards, Print summary), step and empty-state headings, gallery names.
- **Body** (400, 14px, 1.4): default text, buttons, card names, section names.
- **Label** (400, 12px, 1.4): hints, meta lines, tags, compact buttons, bar status.
- **Numeral** (mono, 12px, tabular): every number and measurement: set codes and collector numbers, section values, the check line, zoom, sheet dimensions, page counts.
- **Numeral Strong** (mono 700, 14px, tabular): decklist quantities and the deck total.

On phones (820px and below) inputs, selects and textareas are set at 16px so the browser does not zoom on focus. Ruler numerals are 11px mono; they are instrument markings, not text.

### Named Rules
**The Mono Numbers Rule.** A number is set in mono with tabular figures wherever it appears, including inside sentences of status text. Words never are.

**The Three Sizes Rule.** UI text uses 12, 14 and 18px. Hierarchy beyond that comes from weight and placement, not new sizes.

## Layout

Three columns under a one-row header, with no footer. The header holds the name, the Print at home / Order prints segment, the deck picker with deck options (and a compact Save deck action in Quick print), then Share, Account (when enabled), a unified utility menu (Backups & data, Help & shortcuts), and the one primary button: **Download**, a split button whose label follows the job (Download PDF, or Download order ZIP when ordering; a cutting machine's files and instructions live in its menu). All header utility controls share the same 3px square-shouldered geometry across breakpoints.

Below the header, the left rail is the card list, the center is the mat (`#stage`), and the right rail is the **settings panel** (`clamp(300px, 25vw, 380px)`). The panel never replaces the sheet: every setting is edited beside the sheet it changes. In Order mode the same panel holds the order settings (with a package bracket bar, cardstock, finish, shared cardback, and upload steps), and the card list starts hidden because the gallery already shows every card. Either rail can be hidden via symmetric icon toggles in the unified stage toolbar (`Ctrl+B` for the card list, `Ctrl+\` for settings); the choice is remembered.

The `#stage` shell is a clean flex column with a non-scrolling stage toolbar and compact **status strip** above the scrollable `#pages` area. The unified stage toolbar sits in one row under the header in both Print and Order modes: left-rail toggle, sheet navigation (`[` `]`), `Front | Back | Both` (`F` `B` `O`), `Guides` (`G`), numeric zoom (`−` slider `+` `%` + `Fit`, `Ctrl+0`), and the right-rail toggle when settings are hidden. Directly under it sits the status strip (`Ready to print · 14 sheets · print at 100%`, or `Review warnings · Review N issues`) whose details open in a **floating popover** over the mat so diagnostics never shift the sheet down. Repetitive per-card warnings (3+ low-resolution cards) collapse into one grouped summary row with quick actions. The rulers come next inside `#pages`, then the sheet at true fit scale (keeping both the top ruler and bottom mm label inside the viewport).

The mat grid is part of the layout, not a texture. The preview sets the grid to the sheet's zoom: 10 mm minor and 50 mm major squares, tightening to 5 mm and 10 mm once the zoom is high enough, with the grid origin moved onto the sheet's top-left corner. The rulers hang off the sheet's top and left edges and move with it, with numerals every 50 mm (every 10 mm at high zoom). In order mode the grid returns to the stage origin.

Spacing steps are 4, 8, 12, 16 and 24px. Controls are 36px tall, 30px for compact controls (`--ctl-sm`), and 44px on touch layouts (`--ctl-touch`, 820px and below). From 1101 to 1250px the card list narrows to 240px and the sheet controls may wrap. From 821 to 1100px the card list and the settings panel take turns beside the sheet: opening one closes the other, and settings start hidden. The header drops the counts below 1250px and the name below 1000px. At 820px and below the rails collapse: the header wraps to two rows with the deck picker and Download on the second, and a bottom tab bar switches between Cards, Preview (with a mono count) and Settings. At 360px the name hides.

## Elevation & Depth

The workspace is flat. Depth comes from tone: the mat, the rails one step lighter, inputs one step darker, all separated by hairline rules. Settings sections, preset tables, the selected-card strip and the order gallery lie directly on the mat with no fill and no box. Only overlays leave the surface.

### Shadow Vocabulary
- **Overlay** (`box-shadow: 0 18px 46px #0a0c0dc2, 0 2px 6px #0a0c0d80`): dialogs, the quick-setup popover and the toast.
- Dropdown menus, the Download menu and the context menu use the same overlay shadow. There is one elevation, not a ladder.
- **Scrim** (`--scrim`, graphite at 72%): behind dialogs and the busy indicator.

### Named Rules
**The Flat On The Mat Rule.** Nothing on the workspace casts a shadow or sits in a box inside another box. A section is a rule above a heading, not a card. If it does not float over the workspace, it does not lift.

## Shapes

Small, square-ish corners, as on cut stock and print-shop hardware: 3px for buttons and inputs, 4px for menus, tiles and the toast, 6px for dialogs and popovers. Flattened elements (decklist rows, settings sections, preset cells) use no radius at all. Edges are 1px hairlines; the one heavy rule is the 3px double rule above the deck total. Selection is drawn as crop-mark corners: 3px blue L-brackets at the corners of a selected card on the sheet, and 9px corner brackets offset outside a selected decklist row.

## Components

### Buttons
Plain and square-shouldered; they look like keys on a machine panel.
- **Shape:** gently squared (3px), 36px minimum height (30px compact via `--ctl-sm`, 44px on touch layouts via `--ctl-touch`).
- **Default:** Rail Raised fill, Field Edge border, Chalk Text label.
- **Primary:** Cerulean Blue fill and border, Blue Dark Ink label at weight 700. Used once per area for the next step (Download, Change selected art).
- **Hover / Focus / Active:** default buttons take a 35% blue border on hover; primary brightens to Cerulean Blue Hover. Focus is a 2px Focus Blue outline offset 2px. Pressing scales to 0.98 over 150ms.
- **Danger:** Danger Coral label on the default button.

### Segmented Controls
- **View segments** (Front / Back and similar choices of one): a Sunk Well track with a Field Edge border and 4px radius; segments are muted text with no fill, and the active one is filled Cerulean Blue with Blue Dark Ink at weight 600.
- **Toggles** (Guides): a separate default button with aria-pressed; on, it takes the 12% blue wash and Blue Ink. An on/off switch never sits inside a segmented choice.
- **Mode switch** (Print at home / Order prints): a Sunk Well track with a Hairline Rule border and 3px inner padding; the active mode takes the 12% blue wash, Blue Ink text and a faint inset blue edge, so it reads as the current place rather than an action.

### Inputs / Fields
- **Style:** Sunk Well fill, Field Edge border, 3px radius, 6px 9px padding.
- **Focus:** the shared 2px Focus Blue outline.
- **Selects** use a drawn chevron, not a glyph.

### Decklist
The card list reads as a printed tournament decklist.
- **Rows:** no fill, no radius, a Hairline Rule under each row, 46px minimum. Columns are quantity (Numeral Strong, editable in place with a border only on hover and focus), thumbnail, name with a mono set-code meta line, and a row menu.
- **Hover:** a faint fill wash.
- **Selected:** the 12% blue wash plus blue corner brackets outside the row's top-left and bottom-right.
- **Total:** a 3px double rule in Chalk Text, the count in Numeral Strong, the unique-name count in muted mono.

### Settings Panel
The right rail uses a **tabbed inspector** with a pinned live summary footer (**Print settings** or **Order settings**).
- **Named print presets:** print setup uses named presets (`#presetSel` backed by `S.setup.saved`) at the top of Print settings with a preset menu (`New preset…`, `Rename preset…`, `Delete preset`). Changes to the active preset save automatically across decks and Quick print, while a deck keeps only its card backs and double-faced handling.
- **Cut with** (`Silhouette | By hand`) stays pinned at the top of Print settings: each side keeps its own paper, layout and per-sheet alignment, so switching brings back what that kind of print last used. Stock is a `Standard | Foil` toggle in the Color tab, and each stock keeps its own colors.
- **Four focused tabs:** `Sheet`, `Printing`, `Align` (with a status dot for Measured / Manual / Estimated), and `Color`. Calibration lives directly inside the `Align` tab with no sub-view swap, placing its primary actions (`Align front and back…`, `Print double-sided test (2 pages)`) in a top action block above the alignment offset fields and overlay comparison.
- **Pinned summary footer:** stays docked at the bottom of the rail showing the live mono job summary (`Letter · 8/sheet (2×4)`, alignment status, sides, stock, and DPI) across all tabs.
- **Measured values** from the built-in profiles appear in `Align`, offered only for the printer, sheet and duplex mode they were measured on. Profiles and layouts saved before the setup are listed in Backups & data, used only on request, with Undo.
- **Changes apply at once,** including alignment, which applies when a field is committed (Enter, Tab away, spinner) and offers Undo in the toast.
- **Changed:** a value the app changed automatically shows a note in Blue Ink and explicit choices directly under the panel header until accepted.

### Download And Checks
- **Download** is the only primary button in the header. The split's chevron opens a menu with the other files for the job, the deck file, and the print instructions. Cut files from the menu are for the sheet on screen.
- **Checks** run continuously and report in the compact status strip above `#pages`. The stage status strip reports job-level readiness and sheet/print checks, deduplicated from the left-rail card-art triage strip (which handles per-card artwork issues such as low resolution or missing backs). Clicking `Review issues` opens a floating popover anchored to the strip (and bottom sheet on phones) without shifting the sheet preview. Repetitive low-resolution warnings (3+ cards) group into a collapsible summary with direct fix actions.
- Artwork near (but not touching) a registration mark is not a warning. A muted tip under the check line says which marks, and to cover the artwork beside them with a sticky note while the cutter scans.
- The card list is dense on desktop with a double-ruled decklist total at the bottom: the reorder handle shows in the gutter on hover or focus, names keep to one line, Change art shares the set line, and per-card issues render as concise deduplicated pills (`Low res`, `Fix back`).
- After a download, the toast says to print at Actual size (100%) and links to the instructions.

### Sheet On The Mat
The preview sheet in Sheet Paper on the scaled grid, with mm rulers on its top and left edges and its page size in mono below. Card selection on the sheet is the crop-mark overlay; selected tiles in the order gallery take the blue wash instead.

With no cards, the sheet is still drawn at fit scale: a dashed Field Edge outline with no paper fill (Sheet Paper is for a real sheet), the card slots as Hairline Rule rectangles, the rulers, and the paper, size and layout in mono below. The heading and one sentence sit centered inside it. With an empty deck the sidebar holds the import panel, so the sheet does not repeat it; phones, where the sidebar is another view, get a single Add cards button.

### Small Dialogs
Short questions (a name, a choice between faces) use an in-app dialog, never the browser's `prompt()`. One field or a column of choices, the primary action on the right, and Cancel only in the header. On phones it is a bottom sheet rather than a full-screen page. Opened over another dialog, it stacks and returns to that dialog.

### Settings And Presets
Settings sections are flat on the mat: a Hairline Rule above each, 16px vertical padding, no fill, no radius. Alignment shows each value once, in its field; the source badge (Measured, Entered by hand, Estimated, Not adjusted) sits in the column header rather than in a summary banner that repeats the form.

### Icons
Drawn inline SVG line icons, 16px, 1.5 stroke, round caps and joins, in currentColor.

### Import
With an empty deck the import panel (quick add, paste a decklist, other sources) is the card list's content. Once the deck has cards, the sidebar is only the list, and **Add cards** opens the same panel in a dialog, with suggestions at the bottom.

### Motion
Motion only shows a change of state, in two tokens: `--motion-quick` (150 ms) for disclosures, chevrons and hover color, and `--motion-panel` (240 ms) for rails, dialogs and the sheet, both on `--ease-out`. Settings sections and the check-line issues open by height (200 ms in, 150 ms out); their `hidden` state changes at once and only the picture lags. The rails slide 12 px in from their own edge. Nothing that redraws may flash: a sheet redraw keeps the old sheet until the new artwork has decoded (at most 450 ms), and showing or hiding a rail pins the sheet in place and then glides it to its new fit size. Switching between Print at home and Order prints, and between the phone tabs, is one View Transition: the card list and settings rails slide toward or away from their own edge, the stage morphs to its new size, and its content fades through with the new view rising 8 px. The update waits until the new content is drawn, so an empty state is never captured. The header takes no part in the transition, because naming it would trap its menus under the panels. Transition names are set only while a transition runs, so they never change stacking the rest of the time. The settings panel swaps its text out then in over its own color, and the stage's new view fades in over the old one, which stays opaque, so nothing shows through mid-fade. Entry animations are never tied to CSS state (`[open]`, a display change, a class), because a re-render or a class toggle replays them: disclosures animate from the click that opened them and rails from the toggle that showed them. Segmented controls (the mode switch and Front | Back | Both) show their choice as one pill that slides between options, and their labels keep the same weight on and off so the control never changes width. A new sheet slides in from the side it came from. Cards just added to the list arrive with a brief accent wash. Dialogs and toasts fade out as well as in: a closing dialog leaves an inert copy, built from a template so nothing reloads, that fades while the real dialog has already closed.
`prefers-reduced-motion` turns all of it off.

## Terminology

One name per concept, everywhere it appears.

| Concept | Say | Not |
|---|---|---|
| The physical count of a deck | cards ("112 cards") | copies, in a deck total |
| One physical card of a repeated name | copy ("3 copies need a back") | instance |
| Distinct entries in the list | names | unique cards |
| A cutting machine | Silhouette cutter | Cameo (except where the model matters), cutting machine, plotter |
| Cutting without a machine | Cut by hand | rotary, trimmer mode |
| Hand-cutting marks | Sheet cut lines, Corner brackets, Card outlines, Margin marks | corner marks, crop ticks (except as a corner shape) |
| Machine alignment marks | registration marks | reg marks, sensor marks |
| One or two printed sides | Single-sided, Double-sided | simplex, duplex in labels (duplex is fine in help) |
| The files you get | Download PDF / ZIP / order | export, render |
| The checks before printing | checks, issues | preflight, review |
| The settings rail | Print settings / Order settings | inspector, job ticket, setup |

## Do's and Don'ts

### Do:
- **Do** keep Cerulean Blue (#3daee9) for selection, focus, the primary action, cut lines and changed-until-accepted values only.
- **Do** set every number in system mono with tabular figures.
- **Do** separate sections with a 1px Hairline Rule (#3c3e43) and lay them flat on the mat.
- **Do** keep control borders at Field Edge (#74777f) or stronger so every control edge is at least 3:1.
- **Do** draw the mat grid and rulers at the sheet's own scale, aligned to the sheet's corner.
- **Do** mark selection with crop-mark corners.
- **Do** use drawn SVG icons at a 1.5 stroke.

### Don't:
- Don't use print-shop or developer slang in visible text ("job ticket", "8 up", "rendering", "cut paths"). Do keep the terms card printers already use: offset, bleed, crop, registration marks, duplex, DPI.
- **Don't** add a second accent hue, a lavender accent, gradients or glows.
- **Don't** use glass or blurred bars, or shadows on anything that does not float over the workspace.
- **Don't** nest a bordered panel inside another bordered panel.
- **Don't** add eyebrow labels or uppercase tracked kickers above headings.
- **Don't** use a thick colored stripe on one side of a callout.
- **Don't** introduce UI text sizes outside 12, 14 and 18px.
- **Don't** make any UI surface as bright as the sheet.
- **Don't** use the bundled serif faces (Crimson Text, Goudy Bookletter 1911, Spectral) for UI text; they exist only to render custom cards.
