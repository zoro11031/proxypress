// Redesign regression probe: verifies header collision-free geometry, Fit zoom
// full-sheet visibility, floating grouped preflight non-displacement, tabbed
// inspector (Sheet/Printing/Align/Color) with pinned summary footer, Duplex
// Wizard SVG colors, and mobile preview above-the-fold visibility.
(async () => {
  const original = structuredClone(S), failed = [];
  const check = (name, ok) => { if (!ok) failed.push(name); };
  const visible = el => !!el && el.getClientRects().length > 0;
  const overlaps = (a, b) => a && b && a.right > b.left + 1 && a.left < b.right - 1 && a.bottom > b.top + 1 && a.top < b.bottom - 1;
  try {
    S.welcomed = true; closeModal(true);
    const keys = [];
    for (let i = 0; i < 6; i++) {
      const canvas = document.createElement('canvas'); canvas.width = 400; canvas.height = 560;
      const ctx = canvas.getContext('2d'); ctx.fillStyle = `hsl(${i * 55}, 40%, 35%)`; ctx.fillRect(0, 0, 400, 560);
      keys.push(await storeImage(await new Promise(r => canvas.toBlob(r, 'image/jpeg', 0.9))));
    }
    deck().name = 'A Long Commander Deck Name For Overlap Testing';
    deck().entries = keys.map((key, i) => ({
      uid: uid(), name: `Card ${i + 1}`, set: 'TST', cn: String(i + 1), qty: i === 0 ? 4 : 1,
      faces: [{name: `Card ${i + 1}`, custom: key}]
    }));
    S.mode = 'print';
    S.settings = cleanSettings({...DEFAULTS, pageSize: 'letter', orientation: 'portrait', cols: 0, rows: 0, backs: true, backImage: null});
    S.zoomMode = 'fit';
    applyMode();
    renderAll();
    await drawPreview();
    await sleep(300);

    // 1. Header collision check across all visible header controls
    const hdrControls = ['#modeSeg', '#deckPicker > summary', '#deckMenu > summary', '#btnSaveTempDeck', '#btnShare', '#btnAccount', '#appMenu > summary', '#exportSplit']
      .map(s => $(s)).filter(visible).map(el => ({id: el.id || el.parentElement.id, r: el.getBoundingClientRect()}));
    for (let i = 0; i < hdrControls.length; i++) {
      for (let j = i + 1; j < hdrControls.length; j++) {
        check(`Header controls do not overlap (${hdrControls[i].id} vs ${hdrControls[j].id})`, !overlaps(hdrControls[i].r, hdrControls[j].r));
      }
    }

    // 2. Preflight stays closed by default on warnings (even after empty boot!)
    check('Preflight popover closed by default when only warnings exist', $('#preflightBody').hidden);

    // 3. Sheet preview at Fit zoom fits completely inside #stage on desktop & visible above fold on mobile
    if (innerWidth <= 820) {
      setWorkspaceView('proof');
      await drawPreview();
      const pgRect = $('#pages .pg')?.getBoundingClientRect();
      check('Mobile preview sheet is visible above the fold', !!pgRect && pgRect.top < innerHeight - 160 && pgRect.height > 100);
    } else {
      const stRect = $('#stage').getBoundingClientRect();
      const pgRect = $('#pages .pg')?.getBoundingClientRect();
      const lblRect = $('#pages .pg .lbl')?.getBoundingClientRect();
      check('Fit zoom keeps full sheet and bottom label inside stage viewport', !!pgRect && !!lblRect && lblRect.bottom <= stRect.bottom + 2);
      check('Zoom readout always shows numeric percentage (never Fit)', /^\d+%$/.test($('#zoomValue').textContent.trim()));

      // Opening preflight popover must NOT shift the sheet
      const topBefore = pgRect.top;
      $('#btnPreflightToggle').click();
      await sleep(50);
      check('Preflight popover opens without shifting the sheet', !$('#preflightBody').hidden && Math.abs($('#pages .pg').getBoundingClientRect().top - topBefore) < 1);
      check('Repetitive low-res warnings are grouped in a collapsible summary', !!$('#exportReview details.issue-group'));
      $('#btnPreflightClose').click();
      check('Closing preflight popover hides it', $('#preflightBody').hidden);

      // 4. Tabbed Inspector checks
      openPrintSettings('layout');
      check('Sheet tab active', visible($('#settingsPage-layout')) && !visible($('#settingsPage-alignment')));
      $('#tabNav-alignment').click();
      check('Align tab opens calibration directly with no sticky overlap', visible($('#calibrateView')) && getComputedStyle($('.cal-save')).position === 'static');
      check('Pinned inspector footer visible', visible($('#inspectorFoot')) && $('#footPrimary').textContent.includes('Letter'));
      $('#tabNav-layout').click();
    }

    // 5. Duplex wizard SVG uses amber feed line (no lavender)
    openDuplexWizard();
    const wizHtml = $('#duplexWizardChoices').innerHTML;
    check('Duplex diagram uses yellow/amber feed edge, not lavender', wizHtml.includes('#eed98a') && !wizHtml.includes('#ad9ff2'));
    closeModal(true);

    // 6. Zero horizontal document overflow
    check('No horizontal overflow', document.documentElement.scrollWidth <= innerWidth);

    return failed.length ? {failed} : true;
  } finally {
    closeModal(true);
    Object.assign(S, original);
    applyMode();
    renderAll();
  }
})();
