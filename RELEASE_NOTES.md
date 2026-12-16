# Proxy Press v0.15.0

## Named print presets

- Added named print presets in Print setup so you can save, switch, rename, and delete printer, paper, stock, and calibration combinations.
- Displays the active preset's printer, paper size, and stock summary under the Preset selector.
- Automatically names an existing pre-preset Canon MF753 setup as Canon ImageClass 310 GSM Proxyjak.
- Simplified cut guides to four independent checkboxes (turning on Margin turns the others off) and moved alignment auto-save notice into the Align tab.

## Workspace, stage, and dialog redesign

- Unified the card selection bar (`#cardSelection`) across Print and Order modes, replacing the duplicate proof footer (`#proofCardFooter`).
- Updated the stage toolbar and download menu so Silhouette cutting-machine jobs default to downloading the print and cut ZIP, with individual PDF, Studio, DXF, SVG, and registration test downloads in the menu.
- Consolidated the Order gallery by removing the duplicate boxed cardback prompt in favor of preflight and side-panel cardback controls, replacing the cardstock comparison disclosure with an inline summary, and opening the ZIP review modal directly from Download order.
- Added fallback to default scale (`100`) in `cleanSettings` when `scaleX`, `scaleY`, `backScaleX`, or `backScaleY` is `<= 0` or non-finite.
