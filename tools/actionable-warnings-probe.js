(async () => {
  const saved = structuredClone(S), fails = [];
  const check = (name, ok) => { if (!ok) fails.push(name); };
  const waitFor = async (fn, ms = 4000) => {
    const end = Date.now() + ms;
    while (Date.now() < end) { if (fn()) return true; await sleep(40); }
    return false;
  };
  let key;
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    const c = document.createElement('canvas'); c.width = 744; c.height = 1039;
    const ctx = c.getContext('2d'); ctx.fillStyle = '#335577'; ctx.fillRect(0, 0, c.width, c.height);
    key = await storeImage(await new Promise(r => c.toBlob(r, 'image/png')));
    const d = deck();
    d.cardback = null;
    d.entries = [{uid:uid(), name:'Test Card', qty:1, faces:[{name:'Test Card', custom:key}]}];

    // 1. Missing shared cardback is a non-blocking warning with a direct Turn off button (and Undo) + queue button.
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cols:4, rows:2, backs:true, backImage:null});
    renderAll(); showPreflight();
    await waitFor(() => latestPrintReview?.scopeKey === reviewKey() && latestPrintReview.issues.some(i => i.type === 'back_image'));
    const backPre = await runPreflight();
    check('back_image is a non-blocking warning, not an error', backPre.valid && !backPre.errors.some(i => i.type === 'back_image') && backPre.warnings.some(i => i.type === 'back_image'));
    check('Download PDF stays enabled when shared back is missing', !$('#btnExport').disabled && !$('#btnExportPdfTab').disabled);
    check('back_image offers both Choose card back and Turn off shared back', $('[data-review-issue]')?.textContent === 'Choose card back' && $('[data-fix-issue]')?.textContent === 'Turn off shared back');
    check('queue issue bar also offers Turn off shared back', !$('#btnTurnOffSharedBack').hidden);
    $('[data-fix-issue]').click();
    await waitFor(() => !S.settings.backs && latestPrintReview?.scopeKey === reviewKey() && !latestPrintReview.issues.some(i => i.type === 'back_image'));
    check('Turn off shared back clears backs and preflight warning', !S.settings.backs && !latestPrintReview.issues.some(i => i.type === 'back_image'));
    check('Turn off shared back offers Undo in toast', !$('#toastAction').hidden && $('#toastAction').textContent === 'Undo');
    $('#toastAction').click();
    check('Undo restores backs=true', S.settings.backs === true);
    $('#btnTurnOffSharedBack').click();
    check('queue Turn off shared back disables backs', S.settings.backs === false);

    // 2. Removing shared cardback in Printing settings turns off backs cleanly.
    S.settings.backs = true; S.settings.backImage = key; renderAll();
    $('[data-backclear]').click();
    await waitFor(() => !S.settings.backImage);
    check('removing shared cardback also turns off backs', S.settings.backs === false && !S.settings.backImage);

    // 3. Cut guides on in Silhouette mode offers direct Turn off cut guides button.
    S.settings = cleanSettings({...DEFAULTS, ...cameoPaperLayout('landscape'), pageSize:'letter', silhouette:true, scmCustomChosen:true, scmTemplate:'custom', guides:'both', backs:false});
    renderAll(); showPreflight();
    await waitFor(() => latestPrintReview?.scopeKey === reviewKey() && latestPrintReview.issues.some(i => i.type === 'guides_cameo'));
    check('guides_cameo offers Turn off cut guides button', $('[data-fix-issue]')?.textContent === 'Turn off cut guides');
    check('cameoStatus offers Turn off cut guides when guides are the only issue', $('#cameoGuidesOff')?.textContent === 'Turn off cut guides');
    $('[data-fix-issue]').click();
    await waitFor(() => S.settings.guides === 'none' && latestPrintReview?.scopeKey === reviewKey() && !latestPrintReview.issues.some(i => i.type === 'guides_cameo'));
    check('Turn off cut guides clears guides_cameo warning', S.settings.guides === 'none' && !latestPrintReview.issues.some(i => i.type === 'guides_cameo'));

    // 4. All positions skipped offers Clear skipped positions.
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'portrait', silhouette:true, scmTemplate:'standard', scmCustomChosen:false, guides:'none', backs:false, scmSkip:'1,2,3,4,5,6,7,8,9'});
    renderAll(); showPreflight();
    await waitFor(() => latestPrintReview?.scopeKey === reviewKey() && latestPrintReview.issues.some(i => i.type === 'scm_skip_all'));
    check('scm_skip_all offers Clear skipped positions', $('[data-fix-issue]')?.textContent === 'Clear skipped positions');
    $('[data-fix-issue]').click();
    await waitFor(() => S.settings.scmSkip === '' && latestPrintReview?.scopeKey === reviewKey() && !latestPrintReview.issues.some(i => i.type === 'scm_skip_all'));
    check('Clear skipped positions resolves scm_skip_all', S.settings.scmSkip === '');

    // 5. Registration marks clipped offers Fit marks on page.
    S.settings = cleanSettings({...DEFAULTS, ...cameoPaperLayout('landscape'), pageSize:'letter', silhouette:true, scmTemplate:'custom', scmCustomChosen:true, guides:'none', backs:false, regInset:0});
    renderAll(); showPreflight();
    await waitFor(() => latestPrintReview?.scopeKey === reviewKey() && latestPrintReview.issues.some(i => i.type === 'reg_clip'));
    check('reg_clip offers Fit marks on page', $('[data-fix-issue]')?.textContent === 'Fit marks on page');
    $('[data-fix-issue]').click();
    await waitFor(() => !regMarksClipped(layout(), S.settings) && latestPrintReview?.scopeKey === reviewKey() && !latestPrintReview.issues.some(i => i.type === 'reg_clip'));
    check('Fit marks on page fixes reg_clip', !regMarksClipped(layout(), S.settings));

    // 6. Invalid grid (trim_clip + settings inline warning) offers Auto-fit grid & keeps Review print setup.
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cols:10, rows:10, backs:false});
    renderAll(); showPreflight();
    await waitFor(() => latestPrintReview?.scopeKey === reviewKey() && latestPrintReview.issues.some(i => i.type === 'trim_clip'));
    check('trim_clip keeps Review print settings and adds Auto-fit grid', $('[data-review-issue]')?.textContent === 'Review print settings' && $('[data-fix-issue]')?.textContent === 'Auto-fit grid');
    check('settingsForm inline grid warning has Auto-fit cards button', !!$('#settingsForm [data-fix-fit]'));
    $('[data-fix-issue]').click();
    await waitFor(() => layout().fits && latestPrintReview?.scopeKey === reviewKey() && !latestPrintReview.issues.some(i => i.type === 'trim_clip'));
    check('Auto-fit grid fixes trim_clip', layout().fits && S.settings.cols === 0 && S.settings.rows === 0);

    // 7. Unfeedable paper size offers direct paper switch in both preflight and settingsForm.
    S.printer = 'mf753';
    S.settings = cleanSettings({...DEFAULTS, pageSize:'tabloid', orientation:'landscape', backs:false});
    [S.settings.pageW, S.settings.pageH] = PAGE_SIZES.tabloid;
    renderAll(); showPreflight();
    await waitFor(() => latestPrintReview?.scopeKey === reviewKey() && latestPrintReview.issues.some(i => i.type === 'feed'));
    check('feed warning offers Use Letter in preflight', $('[data-fix-issue]')?.textContent === 'Use Letter');
    check('feed warning in settingsForm offers Use Letter and Change printer', !!$('#settingsForm [data-fix-paper="letter"]') && !!$('#settingsForm [data-open-printer]'));
    $('[data-fix-issue]').click();
    await waitFor(() => S.settings.pageSize === 'letter' && latestPrintReview?.scopeKey === reviewKey() && !latestPrintReview.issues.some(i => i.type === 'feed'));
    check('Use Letter fixes feed warning', S.settings.pageSize === 'letter');

    // 8. Registration test toast offers Switch to Silhouette when silhouette is off.
    S.settings.silhouette = false; renderAll();
    exportRegistrationTest();
    check('exportRegistrationTest toast offers Switch to Silhouette', !$('#toastAction').hidden && $('#toastAction').textContent === 'Switch to Silhouette');

    // 9. Order review modal offers Download ZIP instead & Choose cardback.
    S.mode = 'order'; applyMode();
    d.entries = [
      {uid:uid(), name:'Online Card', qty:1, faces:[{name:'Online Card', drive:'abc123', file:'Online.png'}]},
      {uid:uid(), name:'Local Card', qty:1, custom:true, faces:[{name:'Local Card', custom:key}]}
    ];
    d.cardback = null; S.settings.backImage = null; renderAll();
    exportMpcXml();
    check('order XML review offers Download ZIP instead and Choose cardback', !!$('#orderReviewZip') && !!$('#orderReviewChooseBack'));
    closeModal(true);

    return fails.length ? {failed: fails} : true;
  } finally {
    Object.assign(S, saved);
    if (key) await removeImageIfUnused(key).catch(() => {});
    applyMode(); save(); renderAll();
  }
})();
