// Regression probe: Midtones is a gamma curve applied to the rendered card.
// 100 is a no-op, above 100 lifts mid-greys without moving black or white,
// it reaches the PDF render path, separates preview cache entries, and
// foil defaults saved before the setting existed still load.
(async () => {
  const fails = [];
  const check = (name, ok, detail = '') => { if (!ok) fails.push(detail ? `${name}: ${detail}` : name); };
  const origSettings = structuredClone(S.settings);
  const origFoil = S.foilColorDefaults;
  try {
    const sw = document.createElement('canvas'); sw.width = 120; sw.height = 168;
    const g = sw.getContext('2d');
    g.fillStyle = 'rgb(0,0,0)'; g.fillRect(0, 0, 40, 168);
    g.fillStyle = 'rgb(128,128,128)'; g.fillRect(40, 0, 40, 168);
    g.fillStyle = 'rgb(255,255,255)'; g.fillRect(80, 0, 40, 168);
    const face = {name: 'MidtoneSwatch', png: sw.toDataURL('image/png')};
    const base = {...DEFAULTS, bleed: 0, bleedMode: 'black'};
    // One readback per canvas: repeated reads trip Chrome's willReadFrequently warning.
    const rows = new Map();
    const px = (cvs, fx) => {
      // Copy first: renderFace has already read the canvas once for the curve.
      if (!rows.has(cvs)) {
        const copy = document.createElement('canvas'); copy.width = cvs.width; copy.height = cvs.height;
        const cx = copy.getContext('2d'); cx.drawImage(cvs, 0, 0);
        rows.set(cvs, cx.getImageData(0, Math.floor(cvs.height / 2), cvs.width, 1).data);
      }
      const i = Math.floor(cvs.width * fx) * 4;
      return rows.get(cvs).slice(i, i + 4);
    };

    const flat = await renderFace(face, 72, false, 0, base);
    const lifted = await renderFace(face, 72, false, 0, {...base, midtones: 140});
    const expect = Math.round(255 * Math.pow(px(flat, 0.5)[0] / 255, 100 / 140));
    check('100% leaves mid-grey alone', Math.abs(px(flat, 0.5)[0] - 128) <= 2, px(flat, 0.5)[0]);
    check('140% lifts mid-grey by the gamma curve', Math.abs(px(lifted, 0.5)[0] - expect) <= 1, `${px(lifted, 0.5)[0]} vs ${expect}`);
    check('black stays black', px(lifted, 1 / 6)[0] <= 2, px(lifted, 1 / 6)[0]);
    check('white stays white', px(lifted, 5 / 6)[0] >= 253, px(lifted, 5 / 6)[0]);
    check('channels stay neutral', new Set([...px(lifted, 0.5)].slice(0, 3)).size === 1, [...px(lifted, 0.5)].join(','));

    check('settings signature includes midtones', settingsSig({...base, midtones: 140}) !== settingsSig(base));
    check('cleanSettings clamps midtones', cleanSettings({midtones: 999}).midtones === 200 && cleanSettings({midtones: 10}).midtones === 50);
    check('cleanSettings defaults midtones', cleanSettings({}).midtones === 100);

    const legacyFoil = cleanFoilColors({brightness: 112, saturation: 150, contrast: 110, foilTint: 5});
    check('foil defaults saved before midtones still load', legacyFoil && legacyFoil.midtones === 100 && legacyFoil.brightness === 112, JSON.stringify(legacyFoil));
    check('midtones is a print colour key', PRESET_IMAGE_KEYS.includes('midtones'));

    S.settings.midtones = 130; renderSettings();
    const slider = $('#setting-midtones'), num = $('#num-midtones');
    check('Midtones slider renders with value', slider && num && +slider.value === 130 && +num.value === 130);
    check('Midtones change marks the colors adjusted', /Standard, adjusted/.test($('#setupSummary')?.innerHTML || ''));
  } catch (err) {
    fails.push('threw: ' + (err.stack || err));
  } finally {
    S.settings = origSettings;
    S.foilColorDefaults = origFoil;
    renderAll();
  }
  return fails.length ? {fails} : true;
})();
