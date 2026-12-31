# SPDX-License-Identifier: GPL-3.0-or-later
"""Upscale a card image to 1200 DPI and redraw its text with sharp edges.

Text is redrawn only where OCR reads a word, so artwork is left alone. Colors and
tones are held to the source, because Proxy Press applies print colors afterward.
"""

import csv
import io
import os
import subprocess
import tempfile

import cv2
import numpy as np
from PIL import Image

OUTPUT_DPI = 1200
ART_DPI = 600  # At or above this, artwork prints sharp without the slow model.
SCALE = 4
MODELS = os.environ.get("MODELS_DIR", "/opt/upscayl/models")
BINARY = os.environ.get("UPSCAYL_BIN", "/opt/upscayl/upscayl-bin")
DIGITAL_MODEL = "ultramix-balanced-4x"
SCAN_MODEL = "upscayl-standard-4x"  # Smooths printed dots that sharper models amplify.
MAX_SOURCE_PIXELS = 24_000_000
MAX_OUTPUT_PIXELS = 48_000_000
PRINT_DOT_THRESHOLD = 110.0  # Digital cards measured 39 to 49, a scanned card 285.
COLOR_CELL_PX = 8


def open_source(data):
    """Return RGB pixels, with transparent corners filled from the nearest pixel in the row."""
    image = Image.open(io.BytesIO(data), formats=("PNG", "JPEG", "WEBP"))
    if image.width * image.height > MAX_SOURCE_PIXELS or min(image.size) < 100:
        raise ValueError("Unsupported image size")
    pixels = np.asarray(image.convert("RGBA"))
    rgb, opaque = pixels[..., :3].copy(), pixels[..., 3] >= 250
    good_rows = np.flatnonzero(opaque.any(axis=1))
    if opaque.all() or not good_rows.size:
        return rgb
    columns = np.arange(rgb.shape[1])
    for y in np.flatnonzero(~opaque.all(axis=1)):
        row = good_rows[np.abs(good_rows - y).argmin()]
        good = np.flatnonzero(opaque[row])
        right = np.clip(np.searchsorted(good, columns), 0, good.size - 1)
        left = np.maximum(right - 1, 0)
        nearest = np.where(columns - good[left] <= good[right] - columns, good[left], good[right])
        rgb[y] = np.where(opaque[y][:, None], rgb[y], rgb[row, np.clip(nearest, good[0], good[-1])])
    return rgb


def has_print_dots(rgb):
    """Detect the regular dot pattern of a scanned print, seen as sharp frequency peaks."""
    n, (height, width) = 128, rgb.shape[:2]
    if min(height, width) < 2 * n:
        return False
    window = np.outer(np.hanning(n), np.hanning(n))
    fy, fx = np.fft.fftfreq(n)[:, None], np.fft.rfftfreq(n)[None]
    radius = np.hypot(fy, fx)
    # Text and frame edges peak on the axes, so those frequencies are ignored.
    usable = (radius > 0.08) & (np.abs(fy) > 0.03) & (fx > 0.03)
    ring_ids = (radius * 24).astype(int)
    rings = [m for k in range(2, 17) if (m := usable & (ring_ids == k)).sum() > 20]
    scores = []
    for y in np.linspace(height * 0.05, height * 0.95 - n, 16).astype(int):
        for x in np.linspace(width * 0.05, width * 0.95 - n, 12).astype(int):
            r, g, b = np.moveaxis(rgb[y:y + n, x:x + n].astype(np.float32), 2, 0)
            best = 0.0
            for channel in (0.299 * r + 0.587 * g + 0.114 * b, b - g, r - g):
                if channel.std() < 1.0:
                    continue
                power = np.abs(np.fft.rfft2((channel - channel.mean()) * window)) ** 2
                for mask in rings:
                    ring = power[mask]
                    best = max(best, float(ring.max() / (np.median(ring) + n * n * 0.02)))
            scores.append(best)
    return float(np.median(scores)) > PRINT_DOT_THRESHOLD


def run_model(rgb):
    model = SCAN_MODEL if has_print_dots(rgb) else DIGITAL_MODEL
    with tempfile.TemporaryDirectory(prefix="enhance-") as tmp:
        src, dst = os.path.join(tmp, "in.png"), os.path.join(tmp, "out.png")
        Image.fromarray(rgb).save(src, compress_level=1)
        done = subprocess.run(
            [BINARY, "-i", src, "-o", dst, "-m", MODELS, "-n", model, "-s", str(SCALE), "-f", "png"],
            capture_output=True, text=True, timeout=900, cwd=tmp)
        if done.returncode or not os.path.isfile(dst):
            raise RuntimeError(f"Upscaler failed: {done.stderr[-500:]}")
        with Image.open(dst) as out:
            up = np.array(out.convert("RGB"))
    # Correct broad color shifts. Finer cells would bring back the source's blur.
    height, width = up.shape[:2]
    grid = (max(1, rgb.shape[1] // COLOR_CELL_PX), max(1, rgb.shape[0] // COLOR_CELL_PX))
    small = [cv2.resize(i, grid, interpolation=cv2.INTER_AREA).astype(np.float32) for i in (rgb, up)]
    # The upscaler exits 0 with a black image when it cannot read its model or loses the GPU.
    if np.abs(small[0] - small[1]).mean() > 12:
        raise RuntimeError(f"Upscaler output does not match the source: {done.stderr[-500:]}")
    shift = cv2.resize(small[0] - small[1], (width, height), interpolation=cv2.INTER_CUBIC)
    return np.clip(np.rint(up + shift), 0, 255).astype(np.uint8)


def ellipse(n):
    return cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (n, n))


def ocr_words(mask):
    """Read black-on-white text from a glyph mask. Return word boxes OCR is sure about."""
    page = Image.fromarray(np.where(mask, 0, 255).astype(np.uint8))
    png = io.BytesIO()
    page.save(png, format="PNG", dpi=(600, 600), compress_level=1)
    done = subprocess.run(
        ["tesseract", "stdin", "stdout", "--psm", "11", "--dpi", "600", "tsv"],
        input=png.getvalue(), capture_output=True, timeout=120, check=True,
        env={**os.environ, "OMP_THREAD_LIMIT": "2"})
    rows = csv.DictReader(io.StringIO(done.stdout.decode("utf-8", "replace")), delimiter="\t",
                          quoting=csv.QUOTE_NONE)
    lines = {}
    for row in rows:
        letters = sum(c.isalnum() for c in row["text"] or "")
        if letters and float(row["conf"]) >= 0:  # Mana symbols read as "@" or "%".
            line = tuple(row[k] for k in ("block_num", "par_num", "line_num"))
            box = [int(row[k]) for k in ("left", "top", "width", "height")]
            lines.setdefault(line, []).append((letters, float(row["conf"]), box))
    # Texture in artwork can read as a stray short word, so weigh the whole line. An
    # accepted line is taken whole: one gray word among black ones is worse than none.
    boxes = []
    for words in lines.values():
        sure = [w for w in words if w[1] >= 50]
        letters = sum(w[0] for w in sure)
        if letters >= 4 and sum(w[0] * w[1] for w in sure) / letters >= 80:
            tallest = max(w[2][3] for w in sure)
            boxes += [w[2] for w in words if w[1] >= 50 or (w[0] >= 2 and w[2][3] <= 1.3 * tallest)]
    return boxes


def find_glyphs(rgb, light):
    """Return a mask of letters in one polarity. rgb is the card at 600 DPI."""
    lum = cv2.cvtColor(rgb, cv2.COLOR_RGB2GRAY)
    if light:
        mask = (cv2.morphologyEx(lum, cv2.MORPH_TOPHAT, ellipse(31)) > 60) & (lum > 140)
    else:
        mask = (cv2.morphologyEx(lum, cv2.MORPH_BLACKHAT, ellipse(31)) > 60) & (lum < 125)
    n, labels, stats, _ = cv2.connectedComponentsWithStats(mask.astype(np.uint8), connectivity=8)
    x, y, w, h, area = stats.T
    flat, count = labels.ravel(), np.maximum(np.bincount(labels.ravel(), minlength=n), 1)
    value = np.bincount(flat, lum.ravel(), n) / count
    chroma = np.bincount(flat, (rgb.max(2).astype(float) - rgb.min(2)).ravel(), n) / count
    letter = (h >= 9) & (h <= 95) & (w <= 170) & (area >= 35) & (chroma < 45)
    letter[0] = False
    keep, words = np.zeros(n, bool), np.zeros(mask.shape, np.uint8)
    cx, cy = x + w / 2, y + h / 2
    for left, top, width, height in ocr_words(letter[labels]):
        if height > 110:
            continue
        inside = letter & (cx >= left) & (cx <= left + width) & (cy >= top) & (cy <= top + height)
        if not inside.any():
            continue
        middle = np.median(value[inside])
        keep |= inside & (np.abs(value - middle) < 60)
        words[max(0, top - 8):top + height + 9, max(0, left - 30):left + width + 31] = 1
    # Dots, commas, and dashes are too small for the letter test. Take those beside a word.
    if keep.any():
        middle = np.median(value[keep])
        beside = np.bincount(flat, words.ravel(), n) / count > 0.6
        small = (area >= 12) & (((h < 30) & (w < 30)) | ((h < 20) & (w < 90)))
        keep |= beside & small & (chroma < 45) & (np.abs(value - middle) < 70)
        keep[0] = False
    return keep[labels]


def sharpen_text(card):
    """Redraw text in place. card is RGB at 1200 DPI."""
    height, width = card.shape[:2]
    half = cv2.resize(card, (width // 2, height // 2), interpolation=cv2.INTER_AREA)
    for light in (True, False):
        glyphs = find_glyphs(half, light).astype(np.uint8)
        blocks = cv2.dilate(glyphs, np.ones((41, 121), np.uint8))
        n, _, stats, _ = cv2.connectedComponentsWithStats(blocks, connectivity=8)
        for x, y, w, h, _ in stats[1:n]:
            sharpen_block(card, glyphs[y:y + h, x:x + w], 2 * x, 2 * y, light)


def sharpen_block(card, glyphs, x, y, light):
    """Steepen the letter edges of one block, between its ink and the background beside it."""
    h, w = 2 * glyphs.shape[0], 2 * glyphs.shape[1]
    region = card[y:y + h, x:x + w]
    if region.shape[:2] != (h, w):
        return
    enlarge = lambda m: cv2.resize(m, (w, h), interpolation=cv2.INTER_NEAREST).astype(np.float32)
    grown = lambda n: enlarge(cv2.dilate(glyphs, ellipse(n)))
    core, source = enlarge(glyphs) > 0, region.astype(np.float32)
    lum = cv2.cvtColor(region, cv2.COLOR_RGB2GRAY).astype(np.float32)
    ink = np.median(region[core], axis=0)
    ink_lum = float(np.median(lum[core]))
    beside, around = grown(9) - grown(5) > 0, grown(25) - grown(13) > 0
    # Dark strokes with a lighter band beside them are the shadow of embossed or outlined letters.
    if not light and np.median(lum[beside]) - np.median(lum[around]) > 20:
        return
    clear = 1 - grown(7)
    weight = cv2.GaussianBlur(clear, (0, 0), 8) + 1e-3
    behind = cv2.GaussianBlur(source * clear[..., None], (0, 0), 8) / weight[..., None]
    behind_lum = cv2.GaussianBlur(lum * clear, (0, 0), 8) / weight
    contrast = ink_lum - behind_lum
    contrast = np.maximum(contrast, 1) if light else np.minimum(contrast, -1)
    cover = np.clip(((lum - behind_lum) / contrast - 0.5) * 3 + 0.5, 0, 1)[..., None]
    # Near-white and near-black text becomes solid, so it prints without halftone dots.
    if light and ink.min() >= 200:
        ink = np.full(3, 255)
    elif not light and ink.max() <= 70:
        ink = np.zeros(3)
    crisp = behind * (1 - cover) + ink * cover
    # Fade out away from the letters, and where they barely differ from the background.
    amount = cv2.GaussianBlur(grown(5), (0, 0), 1.5) * np.clip((np.abs(contrast) - 50) / 30, 0, 1)
    amount = amount[..., None]
    region[:] = np.clip(np.rint(source + (crisp - source) * amount), 0, 255).astype(np.uint8)


def enhance(data, dpi, upscale):
    """Return a JPEG of the card at OUTPUT_DPI. dpi is the source's resolution on the card.

    Without upscale, artwork is only resized, and the text is still sharpened.
    """
    rgb = open_source(data)
    size = tuple(round(v * OUTPUT_DPI / dpi) for v in (rgb.shape[1], rgb.shape[0]))
    if size[0] * size[1] > MAX_OUTPUT_PIXELS:
        raise ValueError("Unsupported image size")
    if upscale:
        rgb = run_model(rgb)
    if (rgb.shape[1], rgb.shape[0]) != size:
        shrink = rgb.shape[1] > size[0]
        rgb = cv2.resize(rgb, size, interpolation=cv2.INTER_AREA if shrink else cv2.INTER_CUBIC)
    rgb = np.ascontiguousarray(rgb)
    sharpen_text(rgb)
    out = io.BytesIO()
    Image.fromarray(rgb).save(out, format="JPEG", quality=95, subsampling=0, dpi=(OUTPUT_DPI,) * 2)
    return out.getvalue()
