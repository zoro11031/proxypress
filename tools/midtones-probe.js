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

    // Shadows: black and white fixed, near-black lifted most, mid-grey barely,
    // and a dark brown lifted in proportion so it stays brown.
    const tone = document.createElement('canvas'); tone.width = 200; tone.height = 168;
    const tg = tone.getContext('2d');
    for (const [i, fill] of ['rgb(0,0,0)','rgb(36,36,36)','rgb(128,128,128)','rgb(255,255,255)','rgb(40,30,12)'].entries()) { tg.fillStyle = fill; tg.fillRect(i * 40, 0, 40, 168); }
    const toneFace = {name: 'ShadowSwatch', png: tone.toDataURL('image/png')};
    const tFlat = await renderFace(toneFace, 72, false, 0, base);
    const tLift = await renderFace(toneFace, 72, false, 0, {...base, shadows: 100});
    const at = (cvs, slot) => px(cvs, (slot * 40 + 20) / 200);
    check('shadows keeps black', at(tLift, 0)[0] <= 2, at(tLift, 0)[0]);
    check('shadows keeps white', at(tLift, 3)[0] >= 253, at(tLift, 3)[0]);
    const darkGain = at(tLift, 1)[0] - at(tFlat, 1)[0], midGain = at(tLift, 2)[0] - at(tFlat, 2)[0];
    check('shadows lifts near-black by about 50 levels at 100%', darkGain >= 40 && darkGain <= 60, darkGain);
    check('shadows barely moves mid-grey', midGain >= 0 && midGain <= 12, midGain);
    const [br, bg, bb] = at(tLift, 4), [fr, fg, fb] = at(tFlat, 4);
    check('shadows lifts a dark brown', br > fr + 25, `${fr}->${br}`);
    check('shadows keeps a dark brown brown', Math.abs(br / bb - fr / fb) < 0.6 && br > bg && bg > bb, `${fr}/${fg}/${fb} -> ${br}/${bg}/${bb}`);
    let mono = true, prev = -1;
    for (let i = 0; i <= 255; i++) { const v = shadowCurve(i / 255, 100); if (v < prev) mono = false; prev = v; }
    check('shadow curve is monotonic at 100%', mono);
    check('settings signature includes shadows', settingsSig({...base, shadows: 40}) !== settingsSig(base));
    check('cleanSettings clamps shadows', cleanSettings({shadows: 500}).shadows === 100 && cleanSettings({shadows: -5}).shadows === 0 && cleanSettings({}).shadows === 0);
    check('shadows is a print colour key with a slider', PRESET_IMAGE_KEYS.includes('shadows') && PRINT_COLOR_CONTROLS.some(c => c.k === 'shadows'));

    check('settings signature includes midtones', settingsSig({...base, midtones: 140}) !== settingsSig(base));
    check('cleanSettings clamps midtones', cleanSettings({midtones: 999}).midtones === 200 && cleanSettings({midtones: 10}).midtones === 50);
    check('cleanSettings defaults midtones', cleanSettings({}).midtones === 100);

    const legacyFoil = cleanFoilColors({brightness: 112, saturation: 150, contrast: 110, foilTint: 5});
    check('foil defaults saved before midtones still load', legacyFoil && legacyFoil.midtones === 100 && legacyFoil.brightness === 112, JSON.stringify(legacyFoil));
    check('midtones is a print colour key', PRESET_IMAGE_KEYS.includes('midtones'));

    S.settings.midtones = 130; renderSettings();
    const slider = $('#setting-midtones'), num = $('#num-midtones');
    check('Midtones slider renders with value', slider && num && +slider.value === 130 && +num.value === 130);
    renderColorSliders(); check('Midtones change marks the slider changed', $('[data-row="midtones"]')?.classList.contains('changed'));
  } catch (err) {
    fails.push('threw: ' + (err.stack || err));
  } finally {
    S.settings = origSettings;
    S.foilColorDefaults = origFoil;
    renderAll();
  }
  return fails.length ? {fails} : true;
})();
