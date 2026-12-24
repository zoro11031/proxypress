// Probe for tools/console-check.js --probe. Runs inside the page.
//
// A custom page lies the way the direction buttons say, however its size was
// typed, and nothing saved before that was true moves: a wide page saved as
// 'landscape' came out portrait, so it still does, with its own alignment.
(async () => {
  const fails = [];
  const eq = (n, got, want) => { if (got !== want) fails.push(`${n}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`); };
  const saved = {setup:structuredClone(S.setup), s:S.settings, p:S.printer, mode:S.mode, profile:S.calibrationProfileId};
  const dirButtons = () => { syncPreviewControls(); return $('.paper-direction button.on')?.dataset.orientation; };
  const set = (id, value) => { const el = $('#setting-' + id); if (el.type === 'radio') el.checked = true; else el.value = value; el.dispatchEvent(new Event('change', {bubbles:true})); };
  const page = () => { const L = layout(); return `${Math.round(L.W)}x${Math.round(L.H)}`; };
  const shown = () => `${$('#paperForm label.on input')?.value} ${dirButtons()}`;
  const off = () => [S.settings.offsetX, S.settings.offsetY].join(',');
  const start = (over, slots = {}, side = 'hand') => {
    S.setup = freshSetup(side); S.setup.sides[side].cal.settings = slots;
    S.setup = cleanSetup(JSON.parse(JSON.stringify(S.setup)));
    S.settings = cleanSettings({...DEFAULTS, ...over}); S.calibrationProfileId = setupProfile().id; renderAll();
  };
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode(); S.printer = 'et2800';

    for (const silhouette of [false, true]) {
      const cut = silhouette ? 'Silhouette' : 'hand cut';
      start({pageSize:'letter', orientation:'landscape', silhouette}, {}, silhouette ? 'silhouette' : 'hand');
      set('pageSize', 'custom'); set('pageW', 330); set('pageH', 210);
      eq(`${cut}: a wide page with Landscape chosen is landscape`, `${page()} ${shown()}`, '330x210 landscape landscape');
      set('orientation-portrait');
      eq(`${cut}: Portrait turns it`, `${page()} ${shown()}`, '210x330 portrait portrait');
      set('orientation-landscape');
      eq(`${cut}: Landscape turns it back`, `${page()} ${shown()}`, '330x210 landscape landscape');
      set('pageW', 210); set('pageH', 330);
      eq(`${cut}: the same page typed tall is the same page`, `${page()} ${shown()}`, '330x210 landscape landscape');
      set('pageW', 330); set('pageH', 210); set('pageSize', 'a4');
      eq(`${cut}: another paper keeps the direction`, `${page()} ${shown()}`, '297x210 landscape landscape');
    }

    // The direction on the mat is stored in the same terms, and follows the same rules.
    const mat = () => { const f = registrationFrame(layout(), S.settings); return `${f.W}x${f.H} ${f.turned} ${$('#cameoRegOrientation').value}`; };
    const pickMat = value => { const el = $('#cameoRegOrientation'); el.value = value; el.onchange(); };
    const cameo = {pageSize:'custom', orientation:'landscape', silhouette:true, scmTemplate:'custom', scmCustomChosen:true};
    start({...cameo, pageW:330, pageH:210, regOrientation:'landscape'}, {}, 'silhouette');
    eq('a saved mat direction cuts as it did, and says which way it lies', mat(), '210x330 false portrait');
    pickMat('landscape');
    eq('Landscape on the mat turns the sheet', mat(), '330x210 true landscape');
    set('pageW', 200);
    eq('a retyped size keeps the mat direction', mat(), '210x200 true landscape');

    start({pageSize:'custom', pageW:330, pageH:210, orientation:'portrait'});
    S.settings = presetSettings(BUILTIN_PRESETS.find(p => p.id === 'b-letter-land'));
    eq('a landscape preset over a wide page is landscape', page(), '279x216');

    // Saved by an earlier version: both ways round, each with its own alignment.
    const slots = {'custom:330x210/landscape':{offsetX:1, offsetY:2}, 'custom:330x210/portrait':{offsetX:3, offsetY:4},
      'letter/landscape':{offsetX:5, offsetY:6}, 'letter/portrait':{offsetX:7, offsetY:8}};
    start({pageSize:'custom', pageW:330, pageH:210, orientation:'landscape', offsetX:1, offsetY:2}, slots);
    eq('a saved wide page prints as it did, and says which way it lies', `${page()} ${off()} ${shown()}`, '210x330 1,2 portrait portrait');
    eq('its alignment is still its own', calSlotFor(setupProfile(), S.settings).from, 'exact');
    eq('and is named for the way it lies', calSlotName(calSlotKey(S.settings)), 'Custom 330×210 mm portrait');
    set('orientation-landscape');
    eq('the other way round brings its own alignment', `${page()} ${off()}`, '330x210 3,4');
    set('orientation-portrait');
    eq('and back again', `${page()} ${off()}`, '210x330 1,2');
    eq('no saved alignment was rewritten', JSON.stringify(Object.keys(slots).map(k => [setupProfile().settings[k]?.offsetX, setupProfile().settings[k]?.offsetY])), '[[1,2],[3,4],[5,6],[7,8]]');

    // A size with no set of its own borrows one from a page lying the same way.
    set('orientation-landscape'); set('pageW', 340);
    eq('borrowed alignment comes from a landscape page', `${page()} ${calSlotDir(calSlotFor(setupProfile(), S.settings).key)}`, '340x210 landscape');
    const turned = calSlotFor({settings:{'letter/portrait':{offsetX:0, offsetY:1}}}, S.settings);
    eq('a portrait set is turned to fit it', `${turned.from} ${turned.set.offsetX},${turned.set.offsetY}`, 'turned 1,0');
  } catch (e) { fails.push('threw: ' + (e && e.stack)); }
  finally {
    S.setup = saved.setup; S.settings = saved.s; S.printer = saved.p; S.mode = saved.mode; S.calibrationProfileId = saved.profile;
    save(true); applyMode(); renderAll();
  }
  return fails.length ? {failed:fails} : true;
})()
