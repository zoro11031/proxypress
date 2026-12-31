# Proxy Press

Make Magic: The Gathering proxies from a decklist. Pick artwork, print sheets at home, or prepare an order for MakePlayingCards.

![Card list and print sheet preview](screenshots/print-preview.png)

## Install

**Desktop:** download the Windows (`.exe`, `.msi`) or Linux (AppImage, `.deb`, `.rpm`, `.pacman`) package from the [latest release](https://github.com/zoro11031/proxypress/releases/latest). Mark the AppImage executable before running it. Press **Alt** for the menu bar, which has **Help → Check for Updates…**. The app never checks on its own. You can also open a deck file or decklist with it: `proxypress my-deck.json`.

**Docker:** clone the repository and run `docker compose up -d`, then open `http://localhost:8642`. To use it from other devices, set `PROXY_PRESS_BIND` in `.env` to the server's LAN address. [`.env.example`](.env.example) lists the password and sharing options. To update:

```sh
git pull --ff-only
docker compose up -d --build
```

**Card enhancement (Docker, optional):** the upscaler service can make low-resolution cards sharper when you download a PDF. It needs a GPU that supports Vulkan. In `.env`, set `UPSCALER_URL=http://upscaler:8650` and `COMPOSE_PROFILES=upscaler`, then run the update commands above. You can then turn on **Enhance low-resolution cards** in **Print settings → Color → PDF quality**, and choose whether to enhance the whole card or only the text. On an Intel Iris Xe GPU, a 300 DPI card takes about a minute for the whole card, or about 5 seconds for only the text. The results are saved, so each card is only enhanced once. An estimate of the total time is shown next to the checkbox.

## Add cards

Choose **Add cards** to paste a decklist, import a Moxfield or Archidekt link, or upload images. To swap artwork, choose **Change art** from a card's menu and pick a printing or community art. **Create a card** puts your own art in a card frame.

Art you pick is remembered: when you add the same card to another deck, it arrives with that art, and the message says how many cards did. For a deck you already have, open the deck menu and choose **Use art from other decks**. It leaves cards you chose art for, and printed cards, as they are.

![Choosing artwork for a card](screenshots/art-picker.png)

## Print at home

1. Set paper, layout and sides in **Print settings**, beside the sheet, and check both sides in the preview.
2. When the line above the sheet says it is ready, choose **Download PDF**. Its menu has one-sheet PDFs, the deck file and the print instructions.
3. Print at **Actual size / 100%**.

### Print only new cards

After a download, choose **Mark as printed** once the sheets come out well. When you change the deck later, switch to **Not printed** above the sheet: only cards you added, extra copies and cards with new artwork are laid out, and the PDF and cut files match. **Replace from decklist** keeps the marks and artwork of cards that stay in the deck. A card's menu marks single cards, and the deck menu marks or clears the whole deck. Orders always include every card.

### Align the backs

If the backs are off-center, use **Align → Align front and back…**. Its double-sided test prints your real layout on both sides with five pin points on every card. Push a pin through each point from the front and read where the hole lands on the 1 mm grid behind it, or scan page 2 against black paper and let Proxy Press read every hole. The holes are read, not light through the card, so it works on thick black-core stock; print it on the stock you will use, because the back drifts differently on card than on paper. One point corrects the back's offset; points on cards far apart also correct its angle and size. A scan reads a back up to about 8 mm off in one pass. The front is never changed. On Card Maker templates the wizard also shows the result as `offset_pdf.py --x_offset/--y_offset/--angle` values and takes Card Maker's own saved offset (`offset_data.json`).

### Silhouette cutters

In **Print settings → Cutting**, choose **Silhouette cutter** and your paper size. The **Silhouette Card Maker** templates match Card Maker's own output: card positions, bleed, registration marks and the sheet label, checked against its `create_pdf.py` on all 190 templates. It turns printed guides off and sets the bleed and registration marks for you. For double-sided sheets, flip on the long edge.

With a Silhouette cutter, the **Download** menu has the cut files for the sheet on screen: the Studio file first, then DXF and SVG. Cut with files from the same layout as the PDF you printed. In Silhouette Studio, open the Studio file or the DXF. The print and cut instructions are in the same menu. See also the [Silhouette Card Maker guide](https://alan-cha.github.io/silhouette-card-maker/tutorial/guide/).

![Cutting settings](screenshots/cutting-workflow.png)

### Foil colors

In **Print settings → Color**, set **Stock** to **Foil** and print a test sheet on your foil paper. If it comes out dark, raise **Midtones**: it lightens the middle of the range without turning light areas white, which Brightness does. If it comes out muted, raise Saturation. **Save as foil default** reuses those settings for every foil layout; **Stock: Standard** has its own default.

## Order prints

Switch to **Order prints**. Pick a cardstock and a shared card back in **Order settings**, then choose **Place order**. It walks through the upload, then downloads the order ZIP.

![Order gallery](screenshots/order-mode.png)

## Accounts, backups, and sharing

Decks are saved in your browser by default. Quick print keeps its cards there too, until you discard them or save them as a deck. **Backups & data** saves a backup of everything, and **Share or save a deck copy** exports one deck with its artwork.

On a self-hosted server you can also **Sign in** or create an account to store your decks, custom artwork, and printing/alignment settings (including calibration profiles and presets) on the server across devices. Check **Remember me** to stay signed in for 30 days, or leave it unchecked for a browser-session login. When you create or sign into an account on a browser with existing stored decks or print/alignment settings, Proxy Press prompts you to migrate them into your account (or you can import stored browser decks and `.json` backup/deck files anytime from **Account → Import stored decks…**).

You can also **Create share link**, and anyone with the link can open that copy in Quick print or save it to their decks. Artwork you upload and match to a card becomes searchable for other users on the same server.

## Project docs

- [Product](docs/PRODUCT.md)
- [Design](docs/DESIGN.md)
- [Release notes](docs/RELEASE_NOTES.md)

## Credits and license

Thanks to [MPC Autofill](https://mpcfill.com) ([Patreon](https://www.patreon.com/mpcfill)), [Scryfall](https://scryfall.com), [EDHREC](https://edhrec.com) and [Silhouette Card Maker](https://github.com/Alan-Cha/silhouette-card-maker).

Licensed under [GPL-3.0-or-later](LICENSE). Card art, fonts, frames and trademarks belong to their owners.
