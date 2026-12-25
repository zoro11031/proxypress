# Proxy Press v0.17.0

## Print only new cards

- After a download, Proxy Press asks whether the cards printed well. **Mark as printed** remembers them, and **Not printed** then lays out only the cards that still need printing. The preview, PDF, white base and cut files all follow it.
- Added cards, extra copies and cards whose artwork changed become due again. Replacing a decklist keeps the marks on cards that stay. Orders always include every card.

## Decks and artwork

- New cards use the art you already chose for them in another deck. For an existing deck, choose **Use art from other decks** from the deck menu.
- Quick print keeps its cards across reloads until you discard them or save them as a deck.
- Decklist import reads more formats: Magic Online `.dek` files, CSV files that are dropped or pasted, and more ways of writing set codes and counts. Section headings no longer become cards, and accented and flavor names match.
- **Fill missing art** no longer skips cards in large decks.
- Clicking a card in the list reliably shows and focuses it on its sheet.

## Fixes for lost work

- Fixed several ways that signing in, signing out, an expired session or a failed load could overwrite or drop decks, edits, artwork or Quick print cards.
- Deleting the open deck no longer saves its print settings and card back over another deck.
- Importing one deck from a full backup works when its cards use online art.

## Printing and cutting

- The white base PDF for foil stock downloads again.
- MTG artwork printed at other card sizes is trimmed in the right place, so its border will sit slightly differently from earlier prints. MTG-size prints do not change.
- Sheets that cards fill exactly no longer lose a row or column.
- Cut files line up with the print when both a print rotation and a printer offset are set.
- Custom pages lie the way the Portrait and Landscape buttons say. Saved pages print as before, but the button may now show the other direction.
- New browsers start without a chosen printer instead of assuming an Epson ET-2800. **Reset settings** also clears the printer.

## Speed and phone layout

- PDF export is faster and freezes the page far less, most of all with foil settings. Large decks respond faster, and the first load downloads about a quarter as much.
- On phones, the sheet preview is larger and messages no longer cover the controls.

## Desktop app

- Closing the app saves pending edits first, and opening it twice brings back the first window instead of starting a second one that could not save.
- Added File menu commands to open, save and download, **Help → Check for Updates…**, an interface size setting, and opening deck files from the command line.
- The window size is remembered, the background server restarts if it stops, and download messages wait until the file is saved.

## Self-hosted servers

- Added time limits on requests and responses, and tightened sign-in and account-saving limits.
- Existing `shares.sqlite3` and `accounts.sqlite3` files are changed to mode 0600 when opened. A backup job that runs as another user will need access granted.
- Updated Go to 1.27.5, Electron to 45.8.2 and the Docker image to Alpine 3.24.
