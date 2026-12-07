// Probe for tools/console-check.js --probe. Runs inside the page.
//
// Alignment lives in the one print setup: no profile picker, nothing to save.
// The measured built-ins are a "Use measured values" button in Calibrate, and
// profiles and layouts saved before the setup are listed in Backups & data,
// each copied in only when asked, with Undo.
(async () => {
  const fails = [];
  const eq = (n, got, want) => { if (got !== want) fails.push(`${n}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`); };
  const saved = {list:S.calibrationProfiles, presets:S.presets, setup:structuredClone(S.setup), s:S.settings, p:S.printer};
  const four = () => [S.settings.offsetX, S.settings.offsetY, S.settings.backOffsetX, S.settings.backOffsetY].join(',');
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    S.calibrationProfiles = []; S.presets = []; S.printer = 'mf753';
    S.setup = freshSetup('hand');
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cardRotation:'upright', duplexMethod:'auto', duplexFlip:'long'});
    S.calibrationProfileId = setupProfile().id;
    renderAll();
    eq('no profile picker', $$('#panelProfile, #profileMenu, #layoutPresetSel').length, 0);

    // The measured built-in, offered for this printer and sheet.
    openPrintSettings('alignment');
    const btn = $('#measuredStarts [data-measured="c-mf753-310-auto"]');
    eq('the measured 310gsm values are offered', !!btn, true);
    btn.click();
    eq('they apply to the back', [S.settings.backOffsetX, S.settings.backOffsetY, S.settings.backScaleX, S.settings.backScaleY, S.settings.backRotate].join(','), '-2.61,-1.26,100.55,100.08,-0.61');
    eq('and are kept in the setup, still marked measured', `${calSlots(setupProfile())['letter/landscape']?.byDuplex?.['auto/long']?.backOffsetX} ${getCalibrationStatus().back.status}`, '-2.61 Measured');
    eq('the setup stays the active profile', S.calibrationProfileId, 'setup-hand');
    $('#toastAction').click();
    eq('Undo takes them back out', `${S.settings.backOffsetX} ${calSlots(setupProfile())['letter/landscape']}`, '0 undefined');
    S.printer = 'et2800'; renderAll();
    eq('another printer is not offered the Canon numbers', !!$('#measuredStarts [data-measured="c-mf753-310-auto"]'), false);
    S.printer = 'mf753'; renderAll();
    showCalibrateView(false);

    // The per-sheet fallbacks, in order.
    const at = (pageSize, orientation) => ({...DEFAULTS, pageSize, orientation});
    const two = {id:'w', name:'Two', settings:{'letter/landscape':{offsetX:1, offsetY:0, backOffsetX:-2.8, backOffsetY:-2.2}, 'letter/portrait':{offsetX:0, offsetY:1, backOffsetX:2.2, backOffsetY:-2.8}}};
    const g1 = calSlotFor(two, at('a4', 'portrait'));
    eq('same way round on another sheet is used as measured', `${g1.from} ${g1.key}`, 'size letter/portrait');
    const oneWay = {id:'x', name:'One way', settings:{'letter/landscape':
      {offsetX:1, offsetY:0, backOffsetX:-2.8, backOffsetY:-2.2, scaleX:100.25, scaleY:100}}};
    const g2 = calSlotFor(oneWay, at('a4', 'portrait'));
    eq('the other way round is turned to fit', `${g2.from} ${[g2.set.offsetX, g2.set.offsetY,
      g2.set.backOffsetX, g2.set.backOffsetY, g2.set.scaleX, g2.set.scaleY].join(',')}`, 'turned 0,1,2.2,-2.8,100,100.25');
    const legacy = {id:'y', name:'Old', settings:{duplexFlip:'short', backOffsetX:0, backOffsetY:1}};
    eq('an old flat set stays unscoped', `${calSlotFor(legacy, at('a4', 'portrait')).from}`, 'any');
    eq('an empty setup has no sets', Object.keys(calSlots(freshSetup().sides.hand.cal)).length, 0);

    // Earlier saved settings: listed, copied in only on request, with Undo.
    S.calibrationProfiles = [{id:'vanilla', name:'Vanilla', printer:'mf753', settings:{'letter/landscape':{offsetX:0, offsetY:1, backOffsetX:-1.5, backOffsetY:-1, byDuplex:{'auto/long':{backOffsetX:-1.5, backOffsetY:-1}}}}}];
    S.presets = [{id:'a4p', name:'A4 portrait', settings:{...Object.fromEntries(LAYOUT_SAVE_KEYS.map(k => [k, DEFAULTS[k]])), pageSize:'a4', pageW:210, pageH:297, orientation:'portrait'}}];
    renderAll();
    eq('earlier settings are listed', `${$('#earlierGroup').hidden} ${$$('#earlierList .earlier-row').length}`, 'false 2');
    eq('listing them changes nothing', four(), '0,0,0,0');
    $('#earlierList [data-earlier-profile="vanilla"]').click();
    eq('Use these numbers applies them', four(), '0,1,-1.5,-1');
    eq('and keeps them in the setup', calSlots(setupProfile())['letter/landscape']?.offsetY, 1);
    $('#toastAction').click();
    eq('Undo restores the setup', `${four()} ${calSlots(setupProfile())['letter/landscape']}`, '0,0,0,0 undefined');
    $('#earlierList [data-earlier-layout="a4p"]').click();
    eq('Use this sheet applies the layout', `${S.settings.pageSize} ${S.settings.orientation}`, 'a4 portrait');
    $('#toastAction').click();
    eq('Undo restores the sheet', `${S.settings.pageSize} ${S.settings.orientation}`, 'letter landscape');
    eq('nothing was deleted', `${S.calibrationProfiles.length} ${S.presets.length}`, '1 1');
  } catch (err) {
    fails.push('threw: ' + (err?.stack || err));
  } finally {
    Object.assign(S, {calibrationProfiles:saved.list, presets:saved.presets, setup:saved.setup, settings:saved.s, printer:saved.p});
    closeModal(true); renderAll();
  }
  return fails.length ? {fails} : true;
})();
