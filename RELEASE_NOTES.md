# Proxy Press v0.14.0

## Workspace redesign

- **Tabbed Print setup inspector.** Print settings are now organized into four focused tabs — **Sheet**, **Printing**, **Align**, and **Color** — with a pinned bottom summary showing the active paper, layout, duplex mode, alignment, and color state. Calibration now lives directly inside the **Align** tab.
- **Floating Checks popover.** Preflight checks stay collapsed in a compact status bar and open as a floating popover instead of pushing the sheet preview down the page. Multiple low-resolution warnings are grouped into a collapsible list, and issues no longer auto-expand on your first deck.
- **Cleaner header and unified stage toolbar.** Backups & data and Help & shortcuts now live in the header overflow menu, deck controls no longer collide on 1024px laptop screens, and Print and Order modes share a consistent stage toolbar and rail toggles (`Ctrl+\` toggles Print setup).
- **Accurate Fit zoom and zoom buttons.** **Fit** now keeps the full sheet, ruler, and bottom dimension label visible without vertical clipping. The zoom readout shows the exact percentage alongside dedicated `−` and `+` buttons and keyboard shortcuts.
- **Order workspace & card list refinements.** Order mode now displays a bracket progress card with inline upload steps. Card rows deduplicate status pills without text clipping, hide bulk selection on empty decks, and clear selection with `Escape`.

## Dialogs & fixes

- **Duplex Wizard, Art Picker, Custom Card Maker, and Color Calibration.** Fixed arrow and label overlaps in the Duplex Wizard diagram, added an inline *Apply to all copies* toggle in the Art Picker footer, fixed vertical canvas clipping in Custom Card Maker, and corrected Color Calibration labels and empty preview states.
- **Split-card search and profile sync reliability.** Improved community art search fallbacks for split, Adventure, and Prepared cards (`Front // Back`), and hardened saved profile synchronization.
