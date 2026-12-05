(async () => {
  const saved = structuredClone(S), fails = [];
  const check = (name, ok) => { if (!ok) fails.push(name); };
  const waitFor = async (fn, ms = 5000) => {
    const end = Date.now() + ms;
    while (Date.now() < end) { if (fn()) return true; await sleep(40); }
    return false;
  };
  const makeRichCard = () => {
    const c = document.createElement('canvas'); c.width = 240; c.height = 336;
    const ctx = c.getContext('2d');
    const bg = ctx.createLinearGradient(0, 0, 0, c.height);
    bg.addColorStop(0, '#0c1220'); bg.addColorStop(0.35, '#2b4a7a'); bg.addColorStop(0.7, '#d48a42'); bg.addColorStop(1, '#f4efe2');
    ctx.fillStyle = bg; ctx.fillRect(0, 0, c.width, c.height);
    // Vivid color patches + dark detail + light text box.
    ctx.fillStyle = '#c82828'; ctx.fillRect(24, 30, 84, 70);
    ctx.fillStyle = '#1f8a4c'; ctx.fillRect(132, 30, 84, 70);
    ctx.fillStyle = '#2458b8'; ctx.fillRect(24, 118, 84, 70);
    ctx.fillStyle = '#e0b020'; ctx.fillRect(132, 118, 84, 70);
    ctx.fillStyle = '#1a1512'; ctx.fillRect(24, 206, 84, 48);
    ctx.fillStyle = '#4a3525'; ctx.fillRect(34, 216, 64, 28);
    ctx.fillStyle = '#efe8d8'; ctx.fillRect(24, 266, 192, 46);
    ctx.fillStyle = '#181818'; ctx.fillRect(36, 282, 140, 8);
    return c;
  };
  const simulatePrinter = (srcCvs, {gamma = 1, shadowCrush = 0, satGain = 1, settings = NEUTRAL_PRINT_COLORS}) => {
    const out = document.createElement('canvas'); out.width = srcCvs.width; out.height = srcCvs.height;
    const ctx = out.getContext('2d'); ctx.drawImage(srcCvs, 0, 0);
    const img = ctx.getImageData(0, 0, out.width, out.height), d = img.data;
    applyPrintColorsToData(d, settings);
    for (let i = 0; i < d.length; i += 4) {
      let r = d[i] / 255, g = d[i+1] / 255, b = d[i+2] / 255;
      const L = 0.2126 * r + 0.7152 * g + 0.0722 * b;
      let L2 = Math.pow(Math.max(0, L), gamma);
      if (shadowCrush) L2 = Math.max(0, L2 - shadowCrush * Math.pow(1 - L2, 3));
      r = Math.max(0, Math.min(1, L2 + (r - L) * satGain));
      g = Math.max(0, Math.min(1, L2 + (g - L) * satGain));
      b = Math.max(0, Math.min(1, L2 + (b - L) * satGain));
      d[i] = Math.round(r * 255); d[i+1] = Math.round(g * 255); d[i+2] = Math.round(b * 255);
    }
    ctx.putImageData(img, 0, 0);
    return out;
  };

  let key;
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    const orig = makeRichCard();

    // 1. Auto-crop on white flatbed scan background.
    const bed = document.createElement('canvas'); bed.width = 400; bed.height = 500;
    const bctx = bed.getContext('2d'); bctx.fillStyle = '#f8f8f8'; bctx.fillRect(0, 0, 400, 500);
    bctx.drawImage(orig, 80, 70, 240, 336);
    const crop = detectScanCardBounds(bed);
    check('auto-crop detects card on flatbed background', crop.x > 0.16 && crop.x < 0.24 && crop.y > 0.11 && crop.y < 0.18 && crop.w > 0.54 && crop.w < 0.66 && crop.h > 0.62 && crop.h < 0.72);

    // 2. Auto-rotation detects 90° and 180° rotated scans.
    const rot90 = document.createElement('canvas'); rot90.width = orig.height; rot90.height = orig.width;
    const rctx = rot90.getContext('2d'); rctx.translate(rot90.width / 2, rot90.height / 2); rctx.rotate(Math.PI / 2); rctx.drawImage(orig, -orig.width / 2, -orig.height / 2);
    const bestRot = detectBestScanRotation(rot90, {x:0, y:0, w:1, h:1}, orig);
    check('auto-rotation recovers 90° scan orientation', bestRot === 270);

    // 3. Pass 1 calibration: dark + muted printer.
    const darkMutedScan = simulatePrinter(orig, {gamma: 1.38, shadowCrush: 0.06, satGain: 0.72});
    const aligned1 = extractAlignedColorPair(orig, darkMutedScan, {x:0, y:0, w:1, h:1}, 0);
    const model1 = fitColorTransferModel([aligned1], NEUTRAL_PRINT_COLORS);
    const solved1 = solveColorCalibration(model1, NEUTRAL_PRINT_COLORS, false);
    check('Pass 1 detects dark midtones and muted saturation', model1.diag.midDelta < -0.05 && model1.diag.satRatio < 0.80);
    check('Pass 1 solver boosts midtones and saturation', solved1.suggested.midtones > 115 && solved1.suggested.saturation > 120);
    check('Pass 1 solver cuts predicted color/tone error substantially', solved1.predictedError < model1.diag.scanError * 0.55);

    // 4. Pass 2 refinement: printed with midtones=115, sat=120, still came out slightly dark.
    const pass1Settings = {...NEUTRAL_PRINT_COLORS, midtones: 115, saturation: 120};
    const pass2Scan = simulatePrinter(orig, {gamma: 1.35, satGain: 0.80, settings: pass1Settings});
    const aligned2 = extractAlignedColorPair(orig, pass2Scan, {x:0, y:0, w:1, h:1}, 0);
    const model2 = fitColorTransferModel([aligned2], pass1Settings);
    const solved2 = solveColorCalibration(model2, pass1Settings, false);
    check('Pass 2 refines above Pass 1 baseline instead of regressing', solved2.suggested.midtones > 118 && solved2.predictedError < model2.diag.scanError * 0.65);

    // 5. End-to-end modal UI flow: load scan, verify badges/curve/sliders, apply + Undo.
    key = await storeImage(await new Promise(r => orig.toBlob(r, 'image/png')));
    deck().entries = [{uid:uid(), name:'Calibration Sample', qty:1, faces:[{name:'Calibration Sample', custom:key, srcBleed:0}]}];
    S.settings = cleanSettings({...DEFAULTS, stock:'standard', ...NEUTRAL_PRINT_COLORS, backs:false});
    renderAll();
    $('#btnCalibrateColor').click();
    await waitFor(() => !!$('#ccalScanFile'));
    const scanBlob = await new Promise(r => darkMutedScan.toBlob(r, 'image/png'));
    const dt = new DataTransfer(); dt.items.add(new File([scanBlob], 'scan.png', {type:'image/png'}));
    $('#ccalScanFile').files = dt.files;
    $('#ccalScanFile').dispatchEvent(new Event('change'));
    await waitFor(() => !$('#ccalResults').hidden && !$('#ccalApply').disabled);
    check('modal renders diagnosis badges and tone curve SVG', $('#ccalDiag').textContent.includes('Match:') && !!$('#ccalCurve svg'));
    check('baseline toggle hidden when current settings are neutral', $('.ccal-baseline')?.hidden === true);
    check('pair tab uses real keyboard-focusable button', !!$('#ccalPairs button.ccal-pair-btn'));
    const suggestedMid = +$('#ccal-midtones').value;
    check('modal slider populated with lifted midtones', suggestedMid > 115);
    $('#ccalApply').click();
    await waitFor(() => !$('#overlay').classList.contains('on'));
    check('Apply updates deck color settings', S.settings.midtones === suggestedMid);
    check('Apply offers Undo toast', !$('#toastAction').hidden && $('#toastAction').textContent === 'Undo');
    $('#toastAction').click();
    check('Undo restores previous color settings', S.settings.midtones === 100);

    return fails.length ? {failed: fails} : true;
  } finally {
    closeModal(true);
    Object.assign(S, saved);
    if (key) await removeImageIfUnused(key).catch(() => {});
    applyMode(); save(); renderAll();
  }
})();
