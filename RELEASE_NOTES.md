# Proxy Press v0.11.9

- In Order prints the main button reads **Place order**. It shows how to place the order, then downloads the order ZIP.

## From v0.11.8

- **Share button beside Download.** It creates a link anyone can open; in the desktop app, where links aren't available, it saves the deck file to send instead. On narrow windows and phones it's an icon next to Help.
- Switching views quickly (for example mode then tab) no longer logs an error when one animation interrupts another.

## From v0.11.7

- **A denser card list.** A card with an issue shows the fix (for example *Low resolution*) where *Change art* was, so each row is two lines instead of three.
- **The sheet preset in use is marked again.** On a fresh install and after reloading, Letter · Landscape (or whichever matches) is highlighted. The four presets sit in a 2×2 grid.
- The Add cards dialog loses its box-in-a-box, and its two drawers look alike.
- Destructive items in the deck and card menus (Remove all cards, Delete deck, Remove card) sit below a divider.
- On phones the empty decklist box is tall enough to show its whole example.
- Help describes the new order flow, and the Shared cardback label matches the other fields.

## From v0.11.6

- **Order steps come first.** Download order now shows how to place the order, and the ZIP downloads from that dialog. Afterwards a message confirms what downloaded, with a link back to the steps.

## From v0.11.5

- **Ctrl/⌘+Z undoes** while an Undo message is showing (text fields keep their own undo).
- **Switching decks animates** like switching modes, and the window title names the open deck.
- The save indicator no longer shifts the header on every edit; a grey dot marks a pending save and a failed save turns red.
- On narrow phones the card maker's title gets its own row instead of "Custom …".

## From v0.11.4

- **Zoom and pan the sheet.** Ctrl/⌘ + scroll or a trackpad pinch zooms around the pointer, and holding Space while dragging pans a zoomed sheet. The sheet toolbar stays on screen while you scroll sideways.
- **More shortcuts:** / filters the card list, A adds cards, ? opens Help.
- **Tidier everywhere:** Front | Back no longer clips, the order gallery fills its row, the copy-selection bar is one action plus two links, and choosing a first cardback no longer shows a broken image.
- **Phones:** short dialogs (welcome, backups) are bottom sheets sized to their content.
- Help and How to print no longer mention the print & cut ZIP or a Printer & paper section, which are gone.

## From v0.11.3

- **Animations no longer flicker or replay.** The side panels slid in a second time after switching modes, open sections in Print settings re-faded on every change, and the sheet dimmed partway through a mode switch. Each now animates once, and the new view fades in over the old one.
- Opening a dialog straight after closing another no longer shows the old one fading over it.

## From v0.11.2

- **Print at home and Order prints animate.** The card list and settings slide in and out from their edges and the sheet or gallery fades through. The phone tabs do the same.
- **Segmented controls slide** their highlight between options instead of jumping.
- **Less flicker.** The order gallery and the sheet keep what is on screen until the new artwork is ready, including when switching modes.
- New sheets slide in from the direction you moved, new cards briefly highlight in the list, and dialogs and messages fade out as well as in.
- Phones: Settings opens at the top with the printer profile, the sheet toolbar takes two rows instead of three, and the mode switch no longer overlaps Help (it reads Print / Order on the narrowest screens).

## From v0.11.1

- **A denser card list.** Names keep to one line, Change art shares the set line, and card issues are short links.
- **Artwork near the cutter's marks is a tip, not a warning:** cover it with a sticky note while the cutter scans.
- **Smoother.** Sections and issues open with a short animation, and the sheet no longer flickers when settings change or a side panel opens or closes.
- **Download PDF** is the header button with a Silhouette cutter too; the Studio cut file leads its menu, and the print & cut ZIP is gone.

## From v0.11.0

The workspace is reorganised so the sheet stays on screen while you set it up and download it.

- **Print settings sit beside the sheet.** Layout, Cutting, Printer, Alignment and Color & stock are sections in a side panel, with their current values in the headers. Changes show on the sheet as you make them. A **Printer profile** picker at the top applies a saved printer, double-sided method and alignment in one step.
- **One Download button.** The header button downloads the PDF, or the order ZIP when ordering. Its menu has the other files: cut files for the sheet on screen (Studio first), the registration test page, one sheet only, share link, deck file and instructions.
- **Checks above the sheet.** A line above the preview says whether the job is ready. Issues open in place with the same fix buttons. The review dialogs and the footer bar are gone.
- **Order prints.** Stock, foil and cardback are in the side panel. The card list starts hidden because the gallery already shows every card.
- **Alignment applies as you enter it,** with Undo. There is no Apply step.
- **Add cards** opens a dialog once the deck has cards, with suggestions inside. An empty deck still shows the paste box in the sidebar.
- **Sheet controls:** Front | Back | Both (the backs' outlines over the fronts), a separate Guides toggle, and shortcuts: [ ] for sheets, F B O for sides, G for guides, Ctrl+0 to fit, Ctrl+B for the card list. Help lists them.
- With a mouse, hovering a card row shows its checkbox, so selecting several cards needs no separate mode.
- Narrow desktop windows (821–1100px) show the card list or the settings beside the sheet, one at a time, instead of squeezing all three.

## Downloads

**Windows x64:** [Installer (.exe)](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/Proxy-Press-0.11.9.exe) or [MSI](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/Proxy-Press-0.11.9.msi).

**Linux x86_64:** [AppImage](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/Proxy-Press-0.11.9.AppImage), [Debian or Ubuntu](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/Proxy-Press-0.11.9.deb), [Fedora or openSUSE](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/Proxy-Press-0.11.9.rpm), [Arch or CachyOS](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/Proxy-Press-0.11.9.pacman), or [AUR build files](https://github.com/zoro11031/proxypress/releases/download/v0.11.9/proxypress-bin-aur.tar.gz).
