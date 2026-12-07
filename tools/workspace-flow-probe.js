// Run with node tools/console-check.js --offline-fixtures --probe tools/workspace-flow-probe.js
// Repeat with --width 390 to exercise the mobile queue and settings.
(async () => {
  const failures = [];
  const check = (condition, message) => { if (!condition) failures.push(message); };
  const waitFor = async predicate => {
    for (let attempt = 0; attempt < 50; attempt++) {
      if (await predicate()) return true;
      await sleep(20);
    }
    return false;
  };
  const click = selector => $(selector)?.click();
  const press = (selector, key) => {
    const event = new Event('keydown', {bubbles:true, cancelable:true});
    Object.defineProperty(event, 'key', {value:key});
    $(selector)?.dispatchEvent(event);
  };
  const select = (selector, value) => {
    const control = $(selector);
    control.value = value;
    control.dispatchEvent(new Event('change', {bubbles:true}));
  };
  const pickDirection = orientation => { const radio = $('#setting-orientation-' + orientation); radio.checked = true; radio.dispatchEvent(new Event('change',{bubbles:true})); };
  const type = (selector, value) => {
    const input = $(selector);
    input.value = value;
    input.dispatchEvent(new Event('input', {bubbles:true}));
  };
  const visible = selector => !!$(selector)?.getClientRects().length;

  setPreviewFocus(false);
  setWorkspaceView('cards');
  if (isTempDeck()) {
    const seed = {id:uid(), name:'My deck', entries:[], updated:Date.now()};
    S.decks.push(seed);
    activateDeck(seed.id);
  }
  deck().entries = [];
  S.settings = {...DEFAULTS,orientation:'landscape',cardRotation:'upright',bleed:0.625};
  renderAll();
  await drawPreview();
  check($('#previewSheetNav')?.hidden && $('#previewZoomControls')?.hidden, 'An empty preview should show import actions without sheet or zoom controls.');
  check($('#btnExport').disabled && visible('#btnAddCards') && visible('#quickAddCard') && !$('#importDrawer').closest('#tab-cards') && $('#btnTokens').hidden, 'Empty deck sidebar should keep the consistent card-list header and Quick Add without teleporting the import drawer.');
  if (innerWidth <= 820) setWorkspaceView('proof'); else setPreviewFocus(true);
  await drawPreview();
  check(visible('.empty-add'), 'The empty preview should offer Add cards.');
  click('.empty-add');
  check(!!$('#importDrawer').closest('#modal') && document.activeElement === $('#listIn'), 'Add cards in the empty preview should open the Add cards dialog and focus the decklist.');
  closeModal();
  if (innerWidth <= 820) setWorkspaceView('cards'); else setPreviewFocus(false);
  deck().importDraft = {format:'order-xml', text:'<order></order>'};
  syncImportDrawer();
  check(visible('#btnResumeImport') && $('#btnResumeImport').textContent === 'Resume order import', 'An order draft should be resumable from an empty deck.');
  delete deck().importDraft;
  syncImportDrawer();
  check($('#proofViewSeg').getAttribute('aria-label') === 'Preview side', 'Screen-reader labels should call this Preview.');
  if (innerWidth > 820) {
    click('#toggleSidebar');
    check($('#toggleSidebar').getAttribute('aria-expanded') === 'false', 'The card list toggle should announce when the list is hidden.');
    click('#toggleSidebar');
    check($('#toggleSidebar').textContent === 'Hide card list' && $('#toggleSidebar').getAttribute('aria-expanded') === 'true', 'Showing the card list again should update its toggle.');
  }
  check($('#preflight').hidden, 'An empty deck has nothing to check, so the check line stays hidden.');
  openPrintSettings('layout');
  await waitFor(()=>visible('#printSettingsView'));
  check(visible('#btnExport') && (innerWidth <= 820 || visible('#stage')), 'Download and the sheet should stay visible with settings open.');
  backToProof();
  setWorkspaceView('cards');
  if (innerWidth > 820 && document.body.classList.contains('preview-focus')) setPreviewFocus(false);

  const fixture = document.createElement('canvas');
  fixture.width = 744; fixture.height = 1039;
  const custom = await storeImage(await new Promise(resolve=>fixture.toBlob(resolve)));
  const front = {name:'Fixture front',custom};
  const back = {name:'Fixture back',custom};
  const entry = {uid:'workspace-fixture',name:'Fixture',qty:10,kind:'CARD',faces:[front,back]};
  deck().entries = [entry];
  renderAll();
  await drawPreview();
  check(!$('#btnExport').disabled && !$('#btnTokens').hidden, 'Download and token actions should become available after adding cards.');
  check(!$('#deckFilter') && visible('#quickAddCard') && !!$('#quickAddCard').closest('#tab-cards .deck-manage'), 'Sidebar should show Quick add a card directly in the card list header instead of a filter box.');
  $('#btnAddCards').focus();
  click('#btnAddCards');
  check(!!$('#importDrawer').closest('#modal') && document.activeElement === $('#listIn'), 'Add cards should open the import dialog at the decklist box.');
  check(!!$('#importNote').closest('#modal'), 'Unmatched card warnings and suggestions should render inside the Add cards dialog, not behind it.');
  check(!$('#importDrawer').closest('#tab-cards'), 'With cards in the deck, the sidebar holds only the list.');
  check(visible('#importLocal') && $$('.add-tabs [data-add-tab]').length === 3, 'Add cards dialog should offer 3 unified tabs and inline file import.');
  click('.add-tabs [data-add-tab="images"]');
  check(visible('#addImagesDropZone') && visible('#btnUpload') && visible('#btnMaker'), 'Images & custom tab should show upload dropzone and card maker.');
  click('.add-tabs [data-add-tab="extras"]');
  check(visible('#addTokensCard') && visible('#suggestionDrawer'), 'Tokens & ideas tab should show needed tokens and deck suggestions.');
  click('.add-tabs [data-add-tab="list"]');
  closeModal();
  check(!$('#importDrawer').closest('#modal') && document.activeElement === $('#btnAddCards'), 'Closing the import dialog should return focus to Add cards.');

  // Quick Add MTG syntax parsing, multi-line paste handoff, inline miss recovery, and inline typo fixing in Review.
  {
    const savedSf = sf, savedAutofill = mpcAutofill, savedResolve = resolveDeckImport;
    const savedEntries = structuredClone(deck().entries);
    try {
      const boltCard = {id:'bolt-qa-id', name:'Lightning Bolt', set:'lea', collector_number:'161', layout:'normal', type_line:'Instant', mana_cost:'{R}', image_uris:{png:fixture.toDataURL(), normal:fixture.toDataURL()}};
      const jaceCard = {id:'jace-qa-id', name:'Jace, the Mind Sculptor', set:'wwk', collector_number:'31', layout:'normal', type_line:'Legendary Planeswalker — Jace', mana_cost:'{2}{U}{U}', image_uris:{png:fixture.toDataURL(), normal:fixture.toDataURL()}};
      sf = async url => {
        if (url.includes('named?exact=Lightning%20Bolt')) return boltCard;
        if (url.includes('named?fuzzy=Jace%20the%20Mind%20Sculptor') || url.includes('named?exact=Jace%2C%20the%20Mind%20Sculptor')) return jaceCard;
        if (url.includes('autocomplete')) return {data:['Jace, the Mind Sculptor', 'Lightning Bolt']};
        throw new Error('Not found');
      };
      mpcAutofill = async () => ({});
      await quickAddSingleCard('4x Lightning Bolt', 1);
      const addedBolt = deck().entries.find(e => e.scryId === 'bolt-qa-id');
      check(addedBolt && addedBolt.qty === 4, 'Quick Add should parse leading quantity syntax like "4x Lightning Bolt".');
      // Multi-line paste into Quick Add should open Add cards modal with list pre-filled.
      const pasteEv = new Event('paste', {bubbles:true, cancelable:true});
      Object.defineProperty(pasteEv, 'clipboardData', {value:{getData:() => '1 Sol Ring\n1 Arcane Signet'}});
      $('#quickAddCard').dispatchEvent(pasteEv);
      check(!!$('#importDrawer').closest('#modal') && $('#listIn').value === '1 Sol Ring\n1 Arcane Signet', 'Pasting a multi-line decklist into Quick Add should hand off to the Add cards dialog.');
      closeModal(true);
      deck().importDraft = null; $('#listIn').value = ''; syncImportDrawer();
      // Inline miss popover when exact & fuzzy fail, with clickable autocomplete recovery.
      await quickAddSingleCard('ZzzNotARealCard', 2);
      check(await waitFor(() => !$('#quickAddMiss').hidden && !!$('#quickAddMiss [data-qmiss]')), 'Quick Add miss should display inline typo suggestions right below the input.');
      $('#quickAddMiss [data-qmiss]').click();
      check(await waitFor(() => deck().entries.some(e => e.scryId === 'jace-qa-id' && e.qty === 2)), 'Clicking an inline Quick Add suggestion should add the card with requested quantity.');
      // Single-step inline typo recovery inside Review modal.
      const stagedMixed = {
        resolved: [toEntry(boltCard, 1)],
        unresolved: [{qty:1, name:'Jace the Mind Sculptor', sourceLine:'1 Jace the Mind Sculptor'}],
        fallbacks: [],
        rows: [{sourceLine:'1 Lightning Bolt', qty:1, outcome:'Resolved', entry:toEntry(boltCard, 1)}, {sourceLine:'1 Jace the Mind Sculptor', qty:1, outcome:'Not found', entry:null}]
      };
      resolveDeckImport = async () => stagedMixed;
      const reviewRun = importList('1 Lightning Bolt\n1 Jace the Mind Sculptor', false);
      check(await waitFor(() => !!$('[data-review-fix]')), 'Import review should fetch inline suggestions for unresolved cards instead of a dead-end textarea.');
      $('[data-review-fix]').click();
      check(await waitFor(() => !!$('[data-review-unfix]') && stagedMixed.unresolved.length === 0), 'Clicking Include in review should resolve the typo inline before committing.');
      $('#btnReviewConfirm').click();
      await reviewRun;
      check(!$('#importDrawer').closest('#modal') && !$('#listIn').value, 'Committing after fixing all typos inline should finish in one step without reopening the dialog.');
    } finally {
      sf = savedSf; mpcAutofill = savedAutofill; resolveDeckImport = savedResolve;
      closeModal(true);
      deck().entries = savedEntries; deck().importDraft = null; $('#listIn').value = '';
      clearQuickAddMiss();
      renderAll();
    }
  }
  const cardOptions = $('#cardList [data-act="more"]');
  cardOptions.focus();
  $('circle:nth-child(2)', cardOptions).dispatchEvent(new MouseEvent('click', {bubbles:true}));
  check($('#ctx').classList.contains('on'), 'Clicking the center dot should open the card options menu.');
  $('#ctx').dispatchEvent(new Event('scroll'));
  check($('#ctx').classList.contains('on'), 'Scrolling inside card options should keep the menu open.');
  closeCtx(true);
  check(document.activeElement === cardOptions, 'Closing card options should return focus to its button.');
  const touch = (type, target) => target.dispatchEvent(new PointerEvent(type, {
    pointerType:'touch', pointerId:7, detail:type === 'click' ? 1 : 0, bubbles:true, cancelable:true
  }));
  touch('pointerdown', $('#cardList'));
  await sleep(550);
  touch('pointerup', $('#cardList'));
  touch('click', cardOptions);
  check($('#ctx').classList.contains('on'), 'Holding blank list space should leave the next click available.');
  closeCtx(true);
  const cardName = $('#cardList [data-act="jump"]');
  touch('pointerdown', cardName);
  await sleep(550);
  touch('pointerup', cardName);
  check($('#ctx').classList.contains('on') && !touch('click', cardName), 'A long press on a card should open its menu and consume the matching release click.');
  closeCtx(true);

  const deckCountBeforeConfirm = S.decks.length;
  click('#deckDel');
  check(document.activeElement === $('#askConfirmCancel'), 'A destructive confirmation should focus its safe action.');
  click('#askConfirmCancel');
  check(S.decks.length === deckCountBeforeConfirm, 'Keeping the deck should leave it intact.');
  openTour();
  $('[data-tour="next"]').focus();
  click('[data-tour="next"]');
  check(document.activeElement === $('#modalTitle') && $('#modalTitle').textContent === 'Add cards', 'Advancing the tour should focus the new step heading.');
  closeModal();

  const undoResolver = resolveDeckImport, undoAutofill = mpcAutofill;
  const unedited = {...entry, uid:'undo-unedited', scryId:'undo-merge', qty:3, faces:structuredClone(entry.faces)};
  const updated = {...entry, uid:'undo-updated', scryId:'undo-updated', qty:3, faces:structuredClone(entry.faces)};
  const added = {...entry, uid:'undo-added', scryId:'undo-added', qty:1, faces:structuredClone(entry.faces)};
  const edited = {...entry, uid:'undo-edited', scryId:'undo-edited', qty:1, faces:structuredClone(entry.faces)};
  deck().entries.push(unedited, updated);
  resolveDeckImport = async () => ({resolved:[{...unedited,qty:2},{...updated,qty:2},added,edited],unresolved:[],rows:[]});
  mpcAutofill = async ({onArtApplied}) => {
    const before = JSON.stringify(added);
    added.faces[0].auto = true;
    onArtApplied(added, before);
  };
  try {
    await importList('1 Undo fixture', false);
    entry.qty = 11;
    updated.qty = 6;
    edited.faces[0].name = 'Edited artwork';
    click('#toastAction');
    check(unedited.qty === 3 && !deck().entries.includes(added), 'Undo should reverse untouched import changes, including rows with automatic artwork.');
    check(entry.qty === 11 && updated.qty === 6 && deck().entries.includes(edited), 'Undo should preserve later quantity and artwork edits.');
  } finally {
    resolveDeckImport = undoResolver;
    mpcAutofill = undoAutofill;
    entry.qty = 10;
    deck().entries = [entry];
    renderAll();
  }
  const nextEntry = {...entry, uid:'workspace-next', qty:1};
  deck().entries.push(nextEntry);
  renderCards();
  click('#cardList [data-uid="workspace-next"] [data-act="jump"]');
  check(await waitFor(()=>document.activeElement.dataset.uid === nextEntry.uid) && S.activeSheet === 1, 'Clicking a card should focus it on its own preview sheet.');
  deck().entries.pop();
  renderCards();
  await showSheet(0, 'front');

  setWorkspaceView('cards');
  click('#btnReplace');
  $('#listIn').value = '2 Fixture';
  $('#listIn').dispatchEvent(new Event('input', {bubbles:true}));
  check(deck().importDraft?.replace && $('#btnImport').textContent === 'Review replacement', 'Editing a replacement draft should preserve its intended action.');
  const savedDraft = await waitFor(async () => (await store.get('kv','decks'))?.find(d=>d.id === deck().id)?.importDraft?.replace);
  check(savedDraft, 'The replacement action should be saved with the decklist.');
  $('#listIn').value = '';
  if (typeof restoreDeckImport === 'function') restoreDeckImport();
  check($('#listIn').value === '2 Fixture', 'The saved decklist should return to the import box.');
  closeModal();
  check($('#btnResumeImport').textContent === 'Resume replacement' && visible('#btnResumeImport'), 'A closed replacement draft should have a clearly labeled resume action.');
  click('#btnResumeImport');
  const originalResolver = resolveDeckImport;
  try {
    resolveDeckImport = async () => ({resolved:[{...entry,qty:2}],unresolved:[],rows:[]});
    click('#btnImport');
    check(await waitFor(()=>$('#btnReviewConfirm')) && $('#btnReviewConfirm').textContent === 'Replace deck', 'A resumed draft should open replacement confirmation.');
    closeModal();
    check(entry.qty === 10, 'Closing replacement review should preserve the deck.');
  } finally {
    resolveDeckImport = originalResolver;
  }
  click('#btnAddInstead');
  check($('#btnImport').textContent === 'Add to deck' && $('#listIn').value === '2 Fixture' && !deck().importDraft?.replace, 'Add instead should retain the list and exit replacement mode.');
  const clipboardProperty = Object.getOwnPropertyDescriptor(navigator,'clipboard');
  try {
    Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async () => { throw new Error('Clipboard unavailable'); }}});
    click('#btnCopyList');
    check(await waitFor(()=>$('#decklistCopyText')) && $('#listIn').value === '2 Fixture', 'When clipboard access fails, show a copyable decklist without replacing the import draft.');
    closeModal();
  } finally {
    if (clipboardProperty) Object.defineProperty(navigator,'clipboard',clipboardProperty);
    else delete navigator.clipboard;
  }
  $('#listIn').value = '';
  $('#listIn').dispatchEvent(new Event('input', {bubbles:true}));

  click('#btnProofBack');
  check($('#btnProofGuides').disabled, 'Front guide controls should be disabled on the back preview.');
  renderGuideTab();
  select('#exportScope','current');
  select('#exportSheet','1');
  check(S.exportSheet === 1 && S.activeSheet === 0, 'Exporting one sheet should leave the preview sheet alone.');
  check(/2 cards · 1 sheet/.test($('#guideJobSummary').textContent), 'The review should summarize the selected sheet.');
  closeModal();

  entry.qty = 1;
  entry.faces = [front];
  renderAll();
  await drawPreview();
  check($('#exportScope').value === 'all', 'A removed sheet should reset the review scope.');
  check(!$('#btnProofBack').disabled && !!$('#proofBackEmpty'), 'Removing the backs while viewing backs should show the add-cardbacks prompt.');
  click('#proofBackToFronts');
  check(!S.showBacks, 'Back to fronts should return the preview to the front.');
  S.settings.cols = 100;
  renderAll();
  showPreflight();
  await waitFor(()=>$('[data-review-issue]'));
  check($('[data-review-issue]')?.textContent === 'Review print setup', 'The invalid grid should link to Layout.');
  check(!$('#preflightBody').hidden && !$('#overlay').classList.contains('on'), 'Checks should open above the sheet, not in a dialog.');
  click('[data-review-issue]');
  check(sectionOpen('layout') && visible('#printSettingsView'), 'The Layout link should open Layout in the settings panel.');

  openPrintSettings('color');
  check(visible('#stockSel') && $('#stockSel').value === 'standard', 'Color & stock should open with a Stock choice set to Standard.');
  check(!$('#stockPresetGrid') && !visible('#btnInspFoilPreview'), 'Color & stock should not carry its own layouts, and foil tools stay hidden for standard stock.');
  select('#stockSel','foil');
  check(S.settings.stock === 'foil' && matchesPrintColors(DEFAULT_FOIL_COLORS), 'Choosing Foil should apply the foil colors.');
  check(visible('#btnInspFoilPreview') && $('#resetColors').hidden, 'Foil stock should show its tools, at its own default.');
  const customFoil = {brightness:118, midtones:100, shadows:10, saturation:143, contrast:108, foilTint:4};
  Object.assign(S.settings, customFoil);
  renderColorSliders();
  check($('#saveStockColors').textContent === 'Save as foil default', 'Color settings should offer to save a foil default.');
  check($$('#btnInspFoilPreview').length === 1 && $$('#btnInspFoilTestSheet').length === 1, 'Foil actions should appear once.');
  const brightness = $('#setting-brightness');
  brightness.focus();
  select('#setting-brightness','122');
  check(document.activeElement === brightness && $('#setting-brightness') === brightness && +$('#num-brightness').value === 122, 'Committing a range adjustment should keep the same focused control and update its number.');
  type('#num-brightness','');
  check(S.settings.brightness === 122, 'Clearing the number while editing should keep the last valid brightness.');
  select('#num-brightness','');
  check(+$('#num-brightness').value === 122, 'Leaving an empty brightness field should restore its last value.');
  select('#setting-brightness',String(customFoil.brightness));
  check(!$('#resetColors').hidden && $('#resetColors').textContent === 'Reset to foil default', 'Changed colors should offer a reset to the foil default.');
  click('#saveStockColors');
  check(await waitFor(async()=> (await store.get('kv','ui'))?.foilColorDefaults?.brightness === customFoil.brightness), 'The foil default should save with browser settings.');
  check($('#resetColors').hidden && $('#saveStockColors').disabled, 'Saved colors should read as the stock default.');
  select('#stockSel','standard');
  check(S.settings.stock === 'standard' && matchesPrintColors(DEFAULTS), 'Standard stock should apply neutral colors.');
  select('#stockSel','foil');
  check(matchesPrintColors(customFoil), 'Foil stock should apply the saved foil values.');
  openPrintSettings('layout');
  for (const [paper, direction] of [['letter','landscape'],['letter','portrait'],['a4','landscape'],['a4','portrait']]) {
    select('#setting-pageSize', paper); pickDirection(direction);
    check(S.settings.stock === 'foil' && matchesPrintColors(customFoil) && $('#paperForm label.on input')?.value === direction, `${paper} ${direction} should keep foil stock and its saved colors.`);
  }
  openPrintSettings('color');
  const restored = await prepareBackupRestore({foilColorDefaults:customFoil});
  check(restored.foilColorDefaults?.foilTint === customFoil.foilTint, 'Backups should restore the foil default.');
  click('#resetStockColors');
  check(matchesPrintColors(customFoil), 'Resetting the default should preserve current deck colors.');
  select('#stockSel','standard');
  select('#stockSel','foil');
  check(matchesPrintColors(DEFAULT_FOIL_COLORS), 'Reset should restore the original foil defaults.');

  const customStandard = {brightness:100, midtones:128, shadows:0, saturation:100, contrast:100, foilTint:0};
  select('#stockSel','standard');
  Object.assign(S.settings, customStandard);
  renderColorSliders();
  check($('#saveStockColors').textContent === 'Save as standard default' && $('#resetStockColors').hidden, 'Color settings should offer to save a standard default.');
  click('#saveStockColors');
  check(await waitFor(async()=> (await store.get('kv','ui'))?.standardColorDefaults?.midtones === customStandard.midtones), 'The standard default should save with browser settings.');
  check(!$('#resetStockColors').hidden && $('#resetStockColors').textContent === 'Reset standard default', 'A saved standard default should be resettable.');
  select('#stockSel','foil');
  select('#stockSel','standard');
  check(matchesPrintColors(customStandard), 'Standard stock should apply the saved standard values.');
  check($('#resetColors').hidden, 'Saved standard colors should read as the standard default.');
  const restoredStandard = await prepareBackupRestore({standardColorDefaults:customStandard});
  check(restoredStandard.standardColorDefaults?.midtones === customStandard.midtones, 'Backups should restore the standard default.');
  click('#resetStockColors');
  check(matchesPrintColors(customStandard), 'Resetting the standard default should preserve current deck colors.');
  select('#stockSel','foil');
  select('#stockSel','standard');
  check(matchesPrintColors(DEFAULTS), 'Reset should restore neutral standard colors.');
  check(cleanSettings({foilTint:6}).stock === 'foil' && cleanSettings({}).stock === 'standard' && cleanSettings({stock:'bogus'}).stock === 'standard', 'Older projects with foil tint should load as foil stock.');

  openPrintSettings('cutting');
  pickDirection('landscape');
  click('#btnCutModeCameo');
  check(!$('#cameoPaperSize') && layout().scm === 'a4-standard-v5.studio3', 'A4 should use the A4 stock template, with the paper chosen once, under Sheet.');
  openPrintSettings('layout');
  pickDirection('portrait');
  check(S.settings.scmTemplate === 'borderless' && layout().scm === 'borderless/a4-standard-borderless-v2.studio3' && layout().per === 9, 'A4 portrait should use the borderless Card Maker template with 9 cards.');
  check(S.settings.orientation === 'portrait' && layout().W < layout().H && layout().rot === 0, 'The borderless sheet should be a portrait page with upright cards, as it goes on the mat.');
  check($('#secVal-layout').textContent === '9 cards · 3 × 3', 'The Sheet header should say 9 cards, 3 by 3.');
  pickDirection('landscape');
  check(S.settings.scmTemplate === 'standard' && layout().scm === 'a4-standard-v5.studio3' && layout().per === 8, 'A4 landscape should go back to the standard template with 8 cards.');
  check(!$('#setting-orientation-portrait').disabled && $('#paperForm label.on input')?.value === 'landscape', 'The direction stays a choice with a template, and shows the one in use.');
  select('#setting-pageSize','letter');
  check(layout().scm === 'letter-standard-v6.studio3' && S.settings.pageSize === 'letter', 'Choosing Letter should change the template and the print paper together.');
  check(/0\.68 mm bleed/.test($('#secVal-layout').title) && /Card Maker/.test($('#scmTemplate').selectedOptions[0].textContent), 'Show the stock bleed and the template in use.');
  S.settings.guides = 'all';
  renderCutStatus();
  check(!$('#cameoStatus').textContent.includes('cut guides are on'), 'Cameo status must ignore stale guides for stock templates.');
  const stock = layout();
  check(cachedGuideLines(stock,stock.per,S.settings).length === 0, 'The stock preview must omit stale printed guides.');
  S.settings.guides = 'none';
  check(cleanSettings({silhouette:true,scmTemplate:'custom',orientation:'landscape'}).scmTemplate === 'standard', 'Older landscape Cameo projects should use the standard template by default.');
  check(cleanSettings({silhouette:true,scmTemplate:'custom',orientation:'portrait'}).scmTemplate === 'borderless', 'Older portrait Cameo projects should use the portrait template.');
  check(cleanSettings({silhouette:true,scmTemplate:'custom',regPattern:4}).scmTemplate === 'custom', 'Older Cameo projects with custom registration marks should keep their layout.');
  select('#scmTemplate','custom');
  check(cleanSettings(S.settings).scmTemplate === 'custom', 'Explicit custom layouts should survive reload.');
  Object.assign(S.settings,{regInset:13.5,regLen:7.5});
  select('#cameoRegPattern','4');
  select('#setting-pageSize','a4');
  check(S.settings.regInset === 13.5 && S.settings.regLen === 7.5 && S.settings.regPattern === 4, 'Changing the paper should preserve the custom registration settings.');
  pickDirection('portrait');
  check(S.settings.orientation === 'portrait' && S.settings.scmTemplate === 'custom', 'Custom layouts should let users change sheet direction.');
  select('#setting-pageSize','letter');
  check(S.settings.pageSize === 'letter' && S.settings.regInset === 13.5 && S.settings.regLen === 7.5, 'Changing the paper should keep the custom registration settings.');
  pickDirection('landscape');
  openPrintSettings('cutting');
  select('#scmTemplate','standard');
  select('#setting-pageSize','legal');
  select('#scmTemplate','borderless');
  check(S.settings.orientation === 'landscape', 'Legal borderless is laid out landscape, and the direction follows it.');
  select('#setting-pageSize','arch_b');
  check(S.settings.scmTemplate === 'standard', 'Paper with no borderless template should use its standard template.');
  select('#setting-pageSize','custom');
  check(S.settings.scmTemplate === 'custom', 'Unsupported paper should fall back to Proxy Press marks.');
  select('#setting-pageSize','letter');
  check(layout().scm === 'letter-standard-v6.studio3', 'Returning to supported paper should restore the stock layout.');

  backToProof();
  entry.qty = 9;
  renderAll();
  await drawPreview();
  renderGuideTab();
  const studio = $('#btnExportStudio3Tab');
  check($('#btnExport').textContent === 'Download PDF', 'A cutting-machine job still downloads the PDF by default.');
  renderExportMenu();
  check($('#exportMenuList [data-export-act]')?.dataset.exportAct === 'studio' && ['dxf','svg','regtest'].every(act=>$(`#exportMenuList [data-export-act=${act}]`)) && !$('#exportMenuList [data-export-act=zip]'), 'The download menu should lead with the Studio cut file, then the other cut files.');
  check(await waitFor(()=>!studio.disabled), 'A stock Letter job should offer a native Studio download for its full sheet.');
  check(/1 of 2 sheets/.test($('#cutFileHint').textContent), 'The check should explain which sheets have Studio files.');
  const originalDownload = download;
  let studioDownload;
  try {
    download = (blob,name) => { studioDownload = {size:blob.size,name}; };
    S.activeSheet = 0;
    click('#exportMenuList [data-export-act=studio]');
    check(await waitFor(()=>studioDownload?.size === 76004 && studioDownload.name.endsWith('sheet-1.studio3')), 'The menu should deliver the Studio file for the sheet on screen.');
  } finally {
    download = originalDownload;
  }
  check(/Silhouette Card Maker/.test($('#cameoJobHint').textContent), 'The job should name the active layout.');
  select('#exportScope','current');
  select('#exportSheet','1');
  check(await waitFor(()=>/partial/.test($('#cutFileHint').textContent)), 'A partial sheet without a matching Studio file should point to DXF.');
  check($('#btnExportStudio3Tab').disabled && !$('#btnExportDxfTab').disabled, 'DXF should stay available for the partial sheet.');
  openPrintSettings('cutting');
  select('#scmTemplate','borderless');
  check(visible('#scmTemplateHint') && $('#scmTemplateHint').textContent.includes('3.5 mm'), 'Show the borderless inset for the selected template.');
  select('#exportScope','all');
  check(await waitFor(()=>!$('#btnExportStudio3Tab').disabled), 'The full borderless Letter sheet should offer a native Studio download.');
  check(/borderless/.test($('#cameoJobHint').textContent), 'The job should name the new layout.');

  entry.qty = 10;
  renderAll();
  openPrintSettings('layout');
  check(sectionOpen('layout') && visible('#btnExport'), 'Download should stay reachable from the settings panel.');
  openPrintSettings('cutting');
  select('#scmTemplate','standard');
  check($('#scmFit').value === 'crop' && $('#scmFitBack').value === 'same', 'Center crop should be the default for both sides.');
  check(cleanSettings({scmFit:'stretch',scmFitBack:'stretch'}).scmFit === 'crop', 'Projects with the old front default should switch to crop.');
  check(cleanSettings({scmFitBack:'stretch'}).scmFitBack === 'stretch', 'An explicit back fit should survive migration.');
  select('#scmFit','stretch');
  check(cleanSettings(S.settings).scmFit === 'stretch', 'Choosing stretch should preserve that choice on reload.');
  select('#scmFit','crop');
  select('#setting-pageSize','a4');
  openPrintSettings('color');
  select('#stockSel','foil');
  openPrintSettings('layout');
  select('#setting-pageSize','letter');
  check(layout().scm === 'letter-standard-v6.studio3' && S.settings.stock === 'foil' && matchesPrintColors(DEFAULT_FOIL_COLORS), 'A Letter layout on foil stock should use the Letter stock template and foil colors.');
  select('#stockSel','standard');
  openPrintSettings('alignment');
  S.settings.offsetX = 2;
  deck().calibrationState = {front:{kind:'measured',scope:'another printer',values:Object.fromEntries(FRONT_CAL_KEYS.map(k=>[k,S.settings[k]]))}};
  refreshAlignmentPage();
  check(visible('#input-offsetX') && !visible('#input-scaleX') && !visible('#input-printRotate') && !visible('#btnCal'), 'A stock layout keeps the page offset and locks size, rotation and the front test.');
  check(getCalibrationStatus().values.includes('Front: whole page X 2'), 'Stock alignment status should say the front offset moves the whole page.');
  const review = buildPrintJob();
  const report = await runPreflight({settings:review.settings,deck:review.project,layout:review.layout,slots:review.slots,
    printer:review.printer,calibration:review.calibration,hasBacks:review.hasBacks});
  check(!report.warnings.some(issue=>issue.type === 'cal_estimated_front'), 'The stock layout should not warn about an unused front correction.');
  const before = makeT(layout(),false).x(25);
  check(!$('#btnApplyAlignment') && !$('#btnResetAlignment'), 'Alignment applies as it is entered, with no separate Apply step.');
  $('#input-offsetX').value = '2';
  select('#input-backOffsetX','125');
  check($('#input-backOffsetX').getAttribute('aria-invalid') === 'true' && $('#alignmentInputError').textContent.includes('extra back offset x'), 'An invalid alignment should identify the field and allowed range.');
  type('#input-backOffsetX','1.25');
  check(S.settings.backOffsetX !== 1.25, 'Typing alone should not apply until the field is committed.');
  select('#input-backOffsetX','1.25');
  check(S.settings.offsetX === 2 && S.settings.backOffsetX === 1.25, 'Only back inputs should be applied in stock mode.');
  check(makeT(layout(),false).x(25) === before && makeT(layout(),true).x(25) === before + 1.25, 'Back correction should move the backs only.');
  type('#input-backOffsetX','3.75');
  type('#input-backScaleX','101');
  click('#btnDuplexWizard');
  check(!$('#duplexWizardChoices [data-flip="short"]'), 'The stock template should offer its supported flip only.');
  check(!$('#modal .bd').textContent.includes('check the front first'), 'The stock wizard should direct the user to align the backs.');
  const wizardBackX = 1.25 + (backPageRot(layout()) === 180 ? -0.5 : 0.5);
  const setRead=(id,x,y)=>{for(const [ax,v] of [['x',x],['y',y]]){const el=document.querySelector(`#duplexWizardPoints input[data-id="${id}"][data-ax="${ax}"]`);el.value=v;el.dispatchEvent(new Event('input',{bubbles:true}));}};
  setRead('1E', '0.5', '0');
  click('#duplexWizardApply');
  check(S.settings.backOffsetX === wizardBackX && S.settings.offsetX === 2, 'Wizard readings should adjust only the back.');
  closeModal();
  check(+$('#input-backOffsetX').value === wizardBackX && +$('#input-backScaleX').value === 101 && S.settings.backScaleX === 100,
    'Wizard readings should replace old offset edits while preserving unrelated draft values.');
  select('#input-backScaleX','101');
  check(S.settings.backScaleX === 101, 'Committing a held edit should apply it.');
  select('#input-backScaleX','100');
  check(S.settings.backScaleX === 100 && +$('#input-backScaleX').value === 100, 'Committing the old value should restore it.');

  openPrintSettings('cutting');
  click('#btnCutModeRotary');
  openPrintSettings('alignment');
  check(visible('#alignFrontCol') && visible('#btnCal') && $('#input-offsetX').value === '2', 'Hand cutting should restore the stored front alignment.');
  openPrintSettings('cutting');
  click('[data-guide="margin"]');
  check(S.settings.guides === 'margin' && $('[data-guide="none"]').getAttribute('aria-pressed') === 'false', 'Margin marks should be selectable from the guide buttons.');
  click('[data-guide="corners"]');
  check(S.settings.guides === 'corners', 'Choosing corners should replace margin-only guides.');
  backToProof();

  const originalSf = sf;
  const file = new Blob([await store.get('images',custom)], {type:'image/png'});
  Object.defineProperty(file, 'name', {value:'Fixture front.png'});
  const localImage = {file, key:'fixture front', words:new Set(['fixture','front'])};
  localIndex.push(localImage);
  try {
    let failSearch = true;
    sf = async () => {
      if (failSearch) throw new Error('Test Scryfall connection error');
      return {data:[{name:'Fixture front', set_name:'Test Set', collector_number:'9',
        image_uris:{png:'https://cards.scryfall.io/test.png'}}]};
    };
    openMpcPicker({e:entry, i:0});
    const apply = $('#btnApplyCandidate');
    check(apply.disabled && apply.closest('.art-picker-footer') && !apply.closest('.bd'), 'Apply should stay in the footer outside the scrolling comparison.');
    check($('#artSource-community')?.getAttribute('aria-selected') === 'true' && $('#tabPanelPrintings').hidden && !$('#tabPanelCommunity').hidden, 'Community art should open first, with other sources hidden.');
    click('#artSource-printings');
    check($('#artSource-printings')?.getAttribute('aria-selected') === 'true' && $('#tabPanelCommunity').hidden, 'Choosing Scryfall printings should show it and hide the rest.');
    check(await waitFor(()=>visible('#btnRetrySf')) && $('#sfStatus')?.textContent.includes('could not load'), 'An unavailable source should show a retry beside its own results.');
    failSearch = false;
    click('#btnRetrySf');
    check(await waitFor(()=>$('[data-scryfall]')) && $('#btnRetrySf').hidden, 'Retry should replace an error with results.');
    press('#artSource-printings', 'ArrowRight');
    check(document.activeElement === $('#artSource-community') && $('#tabPanelPrintings').hidden && !$('#tabPanelCommunity').hidden, 'Arrow keys should focus and activate the next artwork source.');
    press('#artSource-community', 'End');
    check($('#artSource-local')?.getAttribute('aria-selected') === 'true' && $('#artSource-printings')?.getAttribute('tabindex') === '-1', 'Only the selected source should be in the tab sequence.');
    press('[data-local="0"]', 'Enter');
    check(!apply.disabled && document.activeElement === apply && $('[data-local="0"]')?.getAttribute('aria-pressed') === 'true', 'Selecting a result with Enter should preview it and focus Apply.');
    check(entry.faces[0].custom === custom, 'Previewing artwork should leave the current card untouched.');
    click('#btnCmpCurrent');
    check($('#cmpGrid').classList.contains('show-current') && $('#btnCmpCurrent').getAttribute('aria-pressed') === 'true' && visible('#btnApplyCandidate') && !apply.disabled, 'Comparing the current artwork should keep Apply available.');
    click('#btnApplyCandidate');
    check(await waitFor(()=>!$('#overlay').classList.contains('on')) && entry.faces[0].localName === file.name, 'Apply from Current art should save the chosen image.');
  } finally {
    sf = originalSf;
    localIndex.splice(localIndex.indexOf(localImage),1);
    closeModal();
  }

  click('[data-mode=order]');
  await waitFor(()=>S.mode === 'order');
  S.orderShowBacks = true;
  const printSheet = S.activeSheet;
  click('#cardList [data-act="jump"]');
  check(await waitFor(()=>document.activeElement.dataset.uid === entry.uid) && !S.orderShowBacks && S.activeSheet === printSheet, 'A card name in Order should reveal its front in the gallery without changing the print sheet.');
  showPreflight();
  check($('#orderSummary').textContent.includes('Included in ZIP') && $('#oChooseMissingBack') && !$('#preflightBody').hidden, 'Order checks should show the ZIP count and a cardback action above the gallery.');
  openPrintSettings('order');
  check(visible('#oStock') && sectionOpen('order'), 'Order settings live in the side panel.');
  check($('#oXml').disabled && $('#xmlSummary').textContent.includes('Use ZIP to include uploads'), 'XML should explain where to get a deck with uploaded artwork.');
  const previousStock = S.mpc.stock;
  S.mpc.foil = true;
  select('#oStock','(P10) Plastic');
  check($('#oFoil').disabled && visible('#oFoilHint'), 'Plastic should explain why foil is unavailable.');
  check(mpcXml(reviewedOrderSnapshots.zip,()=>({id:'test',name:'test',query:'test'})).includes('<foil>false</foil>'), 'Plastic should export without foil even when a foil preference is saved.');
  select('#oStock',previousStock);
  check(!$('#oFoil').disabled && $('#oFoil').checked && !visible('#oFoilHint'), 'Switching back to paper should restore the foil choice.');
  S.mpc.foil = false;
  renderOrder();
  check(visible('#stockGuide summary'), 'Compare cardstock should sit beside the stock choice.');
  click('#oChooseMissingBack');
  check(!!$('#modal') && $('#overlay').classList.contains('on'), 'Choosing a missing back opens the cardback picker.');
  check(!visible('.source-nav-tabs') && visible('#tabPanelCommunity') && visible('#pickerCardbackUpload'), 'A cardback should show community artwork and upload without tabs that go nowhere.');
  closeModal();
  check(!$('#overlay').classList.contains('on') && visible('#oStock'), 'Closing the cardback picker should leave the order settings in place.');

  const missingFront = {uid:'fixture-missing-front',name:'Missing front fixture',qty:2,kind:'CARD',faces:[{name:'Missing front fixture'}]};
  const missingBack = {uid:'fixture-missing-back',name:'Missing back fixture',qty:1,kind:'CARD',faces:[entry.faces[0],{name:'Missing back art'}]};
  deck().entries.push(missingFront,missingBack);
  renderOrder();
  check($('#orderSummary').textContent.includes('2 copies need print-ready front art') && $('#orderSummary').textContent.includes('1 copy needs print-ready back art'), 'Order review should distinguish missing fronts from missing backs.');
  check(!$('#oAttach'), 'An ordinary deck should not be sent to the imported-order attachment flow.');
  const fixBack = '[data-fix-order-art="back"]';
  if ($(fixBack)) {
    click(fixBack);
    check($('#modalTitle')?.textContent.includes('editing Back (Missing back art)'), 'Fix back art should open the correct side of the affected card.');
    closeModal();
  } else check(false, 'Order review should offer a direct Fix back art action.');
  click('#oZip');
  check($('#modalTitle')?.textContent === 'Place your order' && !!$('#oStepsDownload'), 'Download order should show how to place the order first.');
  click('#oStepsDownload');
  check($('#modalTitle')?.textContent === 'Review ZIP download' && $('#modal .bd').textContent.includes('3 left out'), 'ZIP review should show how many copies will be left out.');
  closeModal();
  deck().entries.splice(-2);
  renderOrder();

  const originalShareRequest = shareRequest, originalImageJsonBlob = imageJsonBlob, downloadDeckFile = download;
  const uploaded = await store.get('images',entry.faces[0].custom);
  let shareRequests = 0, packaged;
  try {
    shareRequest = async () => { shareRequests++; return {}; };
    imageJsonBlob = async (key, image) => {
      check(image.size === uploaded.size && image.type === uploaded.type, 'The deck file should include the original artwork.');
      return new Blob([JSON.stringify(key) + ':"data:image/png;base64,AA=="']);
    };
    download = blob => { packaged = blob; };
    await $('#printDeckOut').onclick();
    const data = packaged && JSON.parse(await packaged.text());
    check(shareRequests === 0 && data?.images?.[entry.faces[0].custom] && !data.originalShare, 'Downloading a deck file should embed artwork without creating a share.');
  } finally {
    shareRequest = originalShareRequest;
    imageJsonBlob = originalImageJsonBlob;
    download = downloadDeckFile;
  }
  closeModal();

  click('#btnSettings');
  const deckId = S.deckId, originalDeckCount = S.decks.length, originalBrightness = S.settings.brightness;
  const backupData = {app:'proxy-press',version:1,decks:[{id:deckId,name:'Backup fixture',entries:[]}],settings:{brightness:137},images:{}};
  const backupBlob = new Blob([JSON.stringify(backupData)],{type:'application/json'});
  await openPrintDeckFile(backupBlob,{fromBackup:true});
  check($('#modalTitle')?.textContent === 'Import backup' && $('#modal .bd').textContent.includes('1 deck') && S.decks.length === originalDeckCount, 'Project files should preview the backup before adding decks.');
  check($('#restoreBackupSettings') && !$('#restoreBackupSettings').checked, 'Backup settings should be opt-in.');
  closeModal();
  check($('#modalTitle')?.textContent === 'Backups & data' && S.decks.length === originalDeckCount, 'Closing the backup preview should return to backups & data and preserve existing decks.');
  await openPrintDeckFile(backupBlob,{fromBackup:true});
  if ($('#confirmBackupRestore')) {
    await $('#confirmBackupRestore').onclick();
    check(S.decks.length === originalDeckCount + 1 && S.decks.some(d=>d.id !== deckId && d.name === 'Backup fixture (imported)') && S.deckId === deckId, 'Importing a backup should add a copy and keep the current deck active.');
    check(S.settings.brightness === originalBrightness, 'Importing decks alone should keep the current print settings.');
  } else check(false, 'The backup preview should provide an explicit import action.');
  if ($('#modalTitle')?.textContent !== 'Backups & data') closeModal();
  await openPrintDeckFile(new Blob([JSON.stringify({...backupData,decks:[]})],{type:'application/json'}),{fromBackup:true});
  if ($('#confirmBackupRestore')) {
    $('#restoreBackupSettings').checked = true;
    await $('#confirmBackupRestore').onclick();
    check(S.settings.brightness === 137, 'Selecting the restore option should apply the backup print settings.');
  }
  if ($('#modalTitle')?.textContent !== 'Backups & data') closeModal();
  closeModal();

  if (innerWidth <= 820) {
    setWorkspaceView('cards');
    if (!S.multiSelect) click('#btnMultiSelect');
    click('#cardList [data-act="select"]');
    check(visible('#deleteSelectedCards'), 'Order mode should show bulk actions in the mobile Cards view.');
    setWorkspaceView('proof');
    check(visible('#deleteSelectedCards') && $('#cardSelection').parentElement === $('#stage'), 'Order mode should carry bulk actions into the mobile Gallery.');
    setWorkspaceView('cards');
    click('#btnMultiSelect');
  }
  deck().entries = [];
  renderAll();
  setWorkspaceView('proof');
  await drawPreview();
  check(visible('#orderQueueToggle'), 'The empty Order gallery should offer access to the queue.');
  const listWasHidden = document.body.classList.contains('preview-focus');
  click('#orderQueueToggle');
  if (innerWidth <= 820) {
    check(document.body.dataset.workspaceView === 'cards', 'The mobile gallery should return to Cards.');
  } else {
    check(document.body.classList.contains('preview-focus') !== listWasHidden, 'The gallery toggle should show or hide the card list.');
    await waitFor(()=>$('#orderQueueToggle')?.textContent === (listWasHidden ? 'Hide card list' : 'Show card list'));
    check(visible('#orderQueueToggle'), 'The toggle should stay visible either way.');
    click('#orderQueueToggle');
    check(document.body.classList.contains('preview-focus') === listWasHidden, 'A second click should put the card list back.');
  }

  if (failures.length) return {failures};
  console.log('PASS workspace flows: import, preview, print settings, artwork, order downloads, and project files');
  return true;
})()
