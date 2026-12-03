# Proxy Press v0.12.0

## Print settings, rebuilt

- **One place for each setting.** Paper size, sheet direction and the printer profile each appear once. The sheet presets, the second paper menu under Cutting and the extra profile pickers are gone.
- **The direction you pick is the sheet you get.** With a Silhouette cutter, Portrait picks the Card Maker borderless template (9 cards) and Landscape the standard one (8 cards). Choosing a template sets the direction to match. Where no template fits, Proxy Press marks are used, and the panel says so.
- **Card Maker borderless prints portrait with the cards upright**, as it goes on the mat. It used to come out as a landscape page with the cards sideways.
- **Profile at the top.** One picker, with Save changes, Save as new, Rename and Delete in its menu, and Undo after Delete. It says when the alignment differs from the saved profile or is estimated from another sheet. Choosing a profile applies it. Nothing is written back to it until you save.
- **Calibrate opens in the panel**, with the sheet still in view. The Alignment section shows the front and back numbers the job will use and where each came from.
- **Saved layouts** keep only the sheet, so loading one can't change your alignment, colors or printer.
- **Compact color controls:** one line per slider with its own reset, Reset to the stock's default, and foil tools only for foil.
- Sections no longer fold, and the panel is about a third of its old height.

## Foil

- **Prepress-grade color pipeline and updated foil default.** Foil tint no longer inherits Contrast/Saturation filters and is chroma- and highlight-weighted so pure whites get a clean warm-pearl layer while vivid metallic golds/blues and dark art stay untouched. Contrast now uses a smooth S-curve after Midtones/Shadows (zero shadow or highlight clipping), Saturation rolls off smoothly at the sRGB gamut boundary (no hue shift or clipped neon blobs), and Midtones preserves shadow chroma so dark browns and blues don't drift grey. The foil default starts at Midtones 115, Shadows 30, Saturation 150, Contrast 120, Foil tint 12. If you saved your own foil default, use **Reset foil default** in the ⋯ menu next to Stock.
- **The foil test sheet is a 3 × 3 grid:** Midtones 100, 115 and 130 across, Shadows 0, 30 and 60 down, with your current setting outlined. Print it on one sheet and use the numbers under the best card.
- **Optional white underbase PDF (pass 1).** Disabled by default (`Off`). When Foil stock is selected, choose **Smart mask** (white toner under whites, text boxes, and light art; bare foil on dark borders and vivid colors) or **Uniform coat** (flat white base across the art with black borders knocked out) and tune **White strength** (10–100%). Download the inverted grayscale pass-1 PDF from Foil tools or the Download menu; it aligns 1:1 with the regular color PDF, omits cut guides and registration mark shapes, and includes an optional **White pads behind registration marks** checkbox (off by default) to lay down matte white toner behind Pass 2's black Silhouette marks.
