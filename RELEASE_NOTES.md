# Proxy Press v0.13.0

## One print setup

- **Your print setup saves itself.** Printer, paper, layout, alignment and colours are one setup for your account. It saves the moment anything changes and is the same for every deck and for Quick print. There is no profile to pick and no Save button. A deck keeps only its own card backs.
- **Cut with is the one switch.** Silhouette and By hand each remember their own paper, template and alignment. Switch back and you get exactly what you last used for that kind of print.
- **Fewer controls.** The alignment profile picker, the saved-layouts picker and the stock colour menu are gone. Stock is a Standard | Foil toggle, each stock keeps its own colours, and Reset goes back to the built-in values.
- **Measured values in Calibrate.** On the Canon MF753Cdw II with Letter landscape and long-edge automatic duplex, **Use measured values** fills in the ProxyJak 310gsm back alignment measured on 2026-11-27, with Undo.
- **Nothing old is lost.** The first time you open this version, the numbers on screen and the profile you were using become your setup. Every other profile and saved layout is listed in **Backups & data → Earlier saved settings**, used only when you ask.

## Fixes

- **Alignment stopped disappearing.** Hand-entered offsets were replaced by older saved numbers after a paper, direction, duplex, layout, printer or deck change, and account sync dropped every per-sheet alignment set. Both are fixed.
- **Adventure, Prepared and split cards find community art.** These cards have one face named "Front // Back". Art search now tries the whole name, the first half and the second half, and merges what it finds. Double-faced cards still search each side under its own name.
