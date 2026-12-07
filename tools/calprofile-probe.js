// Probe for tools/console-check.js --probe. Runs inside the page.
//
// Printer profiles: one picker at the top of the panel, and a menu that saves,
// saves as new, renames and deletes. Choosing a profile applies it; an
// alignment edit is saved into it straight away, and a built-in is copied to
// "<name> · my numbers" on the first edit instead of being changed. A profile holds one
// alignment set per sheet size and orientation, because every number is in the
// printed page's own axes.
(async () => {
  const fails = [];
  const eq = (n, got, want) => { if (got !== want) fails.push(`${n}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`); };
  const saved = {list:S.calibrationProfiles, id:S.calibrationProfileId, s:S.settings, p:S.printer};
  // Answers the name dialog the way a person would.
  const named = async (action, name) => {
    const pending = action();
    for (let i = 0; i < 20 && !$('#askInput'); i++) await sleep(25);
    $('#askInput').value = name; $('#askInput').dispatchEvent(new Event('input'));
    $('#askForm').requestSubmit();
    await pending;
  };
  const sel = $('#panelProfile'), prof = () => S.calibrationProfiles[0];
  const pickDirection = o => { const r = $('#setting-orientation-' + o); r.checked = true; r.dispatchEvent(new Event('change', {bubbles:true})); };
  const four = () => [S.settings.offsetX, S.settings.offsetY, S.settings.backOffsetX, S.settings.backOffsetY].join(',');
  const realConfirm = window.confirm;
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    S.calibrationProfiles = []; S.calibrationProfileId = null;
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cardRotation:'upright',
      offsetX:1, offsetY:0, backOffsetX:-2.8, backOffsetY:-2.2, printRotate:-0.21, backRotate:-0.62});
    renderAll();
    eq('one picker, starting with no profile', `${$$('#panelProfile').length} ${sel.value}`, '1 ');
    eq('nothing to save changes to yet', $('#profileUpdate').disabled && $('#profileRename').disabled && $('#profileDelete').disabled, true);
    eq('an unsaved alignment says so', $('#profileState').textContent.startsWith('Not saved in a profile'), true);

    await named(() => saveProfile(true), 'Foil');
    eq('saved one', S.calibrationProfiles.length, 1);
    eq('the picker follows the save', sel.value, prof().id);
    eq('first save scopes the set', Object.keys(prof().settings).join(','), 'letter/landscape');
    eq('the whole alignment block is in it', CAL_SLOT_KEYS.every(k => k in prof().settings['letter/landscape']), true);
    eq('a saved profile that matches says it saves as you go', $('#profileState').textContent, 'Alignment changes save to this profile as you make them.');

    // An alignment edit goes straight into the chosen profile: nothing to remember to save.
    S.settings.offsetX = 1.5; noteCalibration('front'); refreshCalibrationStatus();
    eq('an edit is saved into the profile in place', `${S.calibrationProfiles.length} ${prof().settings['letter/landscape'].offsetX}`, '1 1.5');
    eq('and leaves nothing unsaved', `${$('#profileState').classList.contains('changed')} ${$('#profileUpdate').disabled}`, 'false true');
    S.settings = cleanSettings({...S.settings, pageSize:'a4'}); resolveAppliedCalibration();
    S.settings = cleanSettings({...S.settings, pageSize:'letter'}); resolveAppliedCalibration();
    eq('a sheet change and back brings the edit back', S.settings.offsetX, 1.5);
    S.settings.offsetX = 1; noteCalibration('front');
    await named(() => saveProfile(false), 'unused');
    eq('and saving again keeps one profile', S.calibrationProfiles.length, 1);

    // No portrait set yet, so the switch offers the turn.
    window.confirm = () => true;
    pickDirection('portrait');
    eq('the switch turned the numbers', four(), '0,1,2.2,-2.8');
    eq('a sheet with no set says where its numbers came from', $('#profileState').textContent, 'Estimated from Letter landscape. Calibrate Letter portrait to measure it.');
    $('#profileUpdate').click(); await sleep(20);
    eq('the profile now holds both sheets', Object.keys(prof().settings).sort().join(','), 'letter/landscape,letter/portrait');

    // With an answer in hand it stops asking: the measured set is loaded.
    let asked = 0;
    window.confirm = () => { asked++; return true; };
    pickDirection('landscape');
    eq('the measured landscape set came back', four(), '1,0,-2.8,-2.2');
    eq('it did not ask when it had the answer', asked, 0);
    eq('loading a set does not move the cards',
      [S.settings.pageSize, S.settings.orientation, S.settings.cardRotation].join(','), 'letter,landscape,upright');
    const size = $('#setting-pageSize'); size.value = 'a4'; size.dispatchEvent(new Event('change', {bubbles:true}));
    eq('a sheet change asks nothing', `${four()} asked ${asked}`, '1,0,-2.8,-2.2 asked 0');

    // The fallbacks, in order.
    const at = (pageSize, orientation) => ({...DEFAULTS, pageSize, orientation});
    const g1 = calSlotFor(prof(), at('a4', 'portrait'));
    eq('same way round on another sheet is used as measured', `${g1.from} ${g1.key}`, 'size letter/portrait');
    const oneWay = {id:'x', name:'One way', printer:'mf753', settings:{'letter/landscape':
      {offsetX:1, offsetY:0, backOffsetX:-2.8, backOffsetY:-2.2, scaleX:100.25, scaleY:100}}};
    const g2 = calSlotFor(oneWay, at('a4', 'portrait'));
    eq('the other way round is turned to fit', `${g2.from} ${[g2.set.offsetX, g2.set.offsetY,
      g2.set.backOffsetX, g2.set.backOffsetY, g2.set.scaleX, g2.set.scaleY].join(',')}`, 'turned 0,1,2.2,-2.8,100,100.25');
    const legacy = {id:'y', name:'Old', printer:'mf753', settings:{duplexFlip:'short', backOffsetX:0, backOffsetY:1}};
    eq('an old flat set stays unscoped', `${calSlotFor(legacy, at('a4', 'portrait')).from}`, 'any');

    // Rename in place; a taken name is refused.
    await named(() => $('#profileRename').onclick(), 'Foil 310');
    eq('renamed in place', `${S.calibrationProfiles.length} ${prof().name}`, '1 Foil 310');
    await named(() => saveProfile(true), BUILTIN_CAL_PROFILES[0].name);
    eq('a built-in name is refused', S.calibrationProfiles.length, 1);

    // Save as new from a profile is a copy, and keeps the other sheet's set.
    await named(() => saveProfile(true), 'Foil copy');
    eq('save as new copies every sheet', Object.keys(S.calibrationProfiles[1].settings).sort().join(','), 'a4/landscape,letter/landscape,letter/portrait');
    eq('and picks the copy', S.calibrationProfileId, S.calibrationProfiles[1].id);

    // A built-in can be applied, not changed.
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', duplexMethod:'manual', duplexFlip:'long'});
    S.printer = 'mf753'; renderAll();
    sel.value = 'c-mf753-310-auto'; sel.dispatchEvent(new Event('change'));
    eq('310gsm built-in is applied', S.calibrationProfileId, 'c-mf753-310-auto');
    eq('310gsm built-in sets auto long duplex and front neutral',
      [S.settings.duplexMethod, S.settings.duplexFlip, S.settings.offsetX, S.settings.offsetY, S.settings.scaleX, S.settings.scaleY, S.settings.printRotate].join(','),
      'auto,long,0,0,100,100,0');
    eq('310gsm built-in sets measured back offsets, scale and rotation',
      [S.settings.backOffsetX, S.settings.backOffsetY, S.settings.backScaleX, S.settings.backScaleY, S.settings.backRotate].join(','),
      '-2.61,-1.26,100.55,100.08,-0.61');
    eq('and cannot be renamed, deleted or overwritten', $('#profileUpdate').disabled && $('#profileRename').disabled && $('#profileDelete').disabled, true);
    const builtinBefore = JSON.stringify(BUILTIN_CAL_PROFILES[0].settings), countBefore = S.calibrationProfiles.length;
    S.settings.backOffsetX = -2.4; noteCalibration('back');
    const mine = activeProfile();
    eq('an edit to a built-in copies it instead', `${S.calibrationProfiles.length - countBefore} ${mine?.builtin} ${mine?.name}`,
      '1 undefined Canon MF753Cdw II · ProxyJak 310gsm · automatic duplex, long edge · my numbers');
    eq('the copy holds the edit', calSlotFor(mine, S.settings).set.backOffsetX, -2.4);
    eq('the built-in is unchanged', JSON.stringify(BUILTIN_CAL_PROFILES[0].settings), builtinBefore);
    S.settings.backOffsetX = -2.5; noteCalibration('back');
    eq('a second edit reuses the copy', `${S.calibrationProfiles.length - countBefore} ${calSlotFor(activeProfile(), S.settings).set.backOffsetX}`, '1 -2.5');
    S.calibrationProfiles.splice(S.calibrationProfiles.indexOf(mine), 1);

    // Delete with undo, not a confirmation.
    sel.value = S.calibrationProfiles[1].id; sel.dispatchEvent(new Event('change'));
    $('#profileDelete').click();
    eq('deleted', `${S.calibrationProfiles.length} ${S.calibrationProfileId}`, '1 null');
    $('#toastAction').click();
    eq('undo brings it back, chosen', `${S.calibrationProfiles.length} ${S.calibrationProfileId === S.calibrationProfiles[1]?.id}`, '2 true');

    // Typing values into the calibrate view and saving commits them first.
    S.calibrationProfiles = []; S.calibrationProfileId = null;
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', duplexMethod:'auto', duplexFlip:'long'});
    openPrintSettings('alignment');
    const setAlign = (id, val) => { const el = document.getElementById(id); el.value = String(val); el.dispatchEvent(new Event('input', {bubbles:true})); };
    setAlign('input-backOffsetX', '-2.61'); setAlign('input-backScaleX', '100.55'); setAlign('input-backRotate', '-0.61');
    await named(() => saveProfile(false), 'Canon Auto Cardstock');
    eq('save committed the typed back offset', S.settings.backOffsetX, -2.61);
    eq('and saved it', prof().settings['letter/landscape'].backOffsetX, -2.61);

    // Choosing a saved profile from another setup loads it and clears a stale draft.
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', duplexMethod:'manual', duplexFlip:'long'});
    S.calibrationProfileId = null; refreshAlignmentPage();
    setAlign('input-backOffsetX', '9.99');
    sel.value = prof().id; sel.dispatchEvent(new Event('change'));
    eq('choosing it loads backOffsetX', S.settings.backOffsetX, -2.61);
    eq('and backRotate', S.settings.backRotate, -0.61);
    eq('and its duplex method', S.settings.duplexMethod, 'auto');
    eq('and clears the stale draft', $('#input-backOffsetX').value, '-2.61');
    showCalibrateView(false);
  } catch (e) { fails.push(`threw: ${e && e.message}`); }
  finally {
    window.confirm = realConfirm; closeModal(true);
    S.calibrationProfiles = saved.list; S.calibrationProfileId = saved.id; S.settings = saved.s; S.printer = saved.p; renderAll();
  }
  return fails.length ? {fails} : true;
})()
