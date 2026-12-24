// The print settings panel is docked beside the sheet: every change is seen on the
// sheet as it is made, and nothing ever hides the preview on a desktop window.
// The print sections stay open, in the order a job is decided, and a direction
// is the one the sheet gets, with or without a Card Maker template.
(async () => {
  const original = structuredClone(S), failed = [];
  const originalCollapsed = document.body.classList.contains('settings-collapsed');
  const check = (label, pass) => { if (!pass) failed.push(label); };
  const visible = el => !!el?.getClientRects().length;
  const panel = $('#printSettingsView'), proof = $('#stage');
  const change = (selector, value) => {
    const el = $(selector);
    if (el.type === 'checkbox' || el.type === 'radio') el.checked = value; else el.value = value;
    el.dispatchEvent(new Event('change',{bubbles:true}));
  };
  const phone = innerWidth <= 820;
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cols:4, rows:2});
    const canvas = document.createElement('canvas'); canvas.width = 630; canvas.height = 880;
    const image = await storeImage(await new Promise(resolve=>canvas.toBlob(resolve)));
    deck().entries = [{uid:uid(), name:'Print settings fixture', qty:20, faces:[{name:'Front', custom:image}]}];
    S.activeSheet = 1; S.showBacks = false; S.zoomMode = 'manual';
    renderAll(); setWorkspaceView('proof'); await drawPreview();

    check('No quick-setup popover or separate inspector remain', !$('#quickSetup') && !$('#workspaceInspector'));
    openPrintSettings('layout');
    await sleep(100);
    check('Settings panel is shown', visible(panel));
    if (phone) check('Phone shows settings as its own view', document.body.dataset.workspaceView === 'setup' && !visible(proof));
    else {
      check('Sheet stays visible beside the panel', visible(proof) && visible($('#pages .pg')));
      const p = panel.getBoundingClientRect(), st = proof.getBoundingClientRect();
      check('Panel sits to the right of the sheet', p.left >= st.right - 1);
      if (innerWidth > 1100) check('Card list stays visible too', visible($('#tab-cards')));
      else check('Narrow windows give the card list\'s room to settings', !visible($('#tab-cards')));
    }
    check('Panel has no horizontal scroll', panel.scrollWidth <= panel.clientWidth + 1);
    check('Header stays pinned above scrolling tab body', $('.settings-panel-hdr').getBoundingClientRect().bottom <= $('.settings-pages-wrap').getBoundingClientRect().top + 1);
    check('Tabbed inspector shows active tab and hides inactive tabs', visible($('#settingsPage-layout')) && !visible($('#settingsPage-printer')) && !visible($('#settingsPage-alignment')) && !visible($('#settingsPage-color')));
    check('Pinned summary footer stays visible across tabs', visible($('#inspectorFoot')) && $('#footPrimary').textContent.length > 0);
    check('Preset save has an explicit button and foot save state', !!$('#btnSavePreset') && visible($('#footSaveState')) && $('#footSaveState').textContent === 'Settings saved');
    $('#btnSavePreset').click();
    check('Saving preset exposes the live save state', $('#footSaveState').textContent === 'Saving…' || $('#footSaveState').textContent === 'Settings saved');
    $('#tabNav-color').click();
    check('Clicking Color tab reveals Color controls and hides Sheet', visible($('#settingsPage-color')) && !visible($('#settingsPage-layout')));
    $('#tabNav-layout').click();
    check('No profile or layout pickers, one paper size', $$('#panelProfile, #alignProfile, #calProfileSel, #layoutPresetSel, #colorMenu').length === 0 && !$('#cameoPaperSize'));
    check('Cut with is the first control and says it saves', !!$('#setupTop #btnCutModeCameo') && /save automatically/.test($('#setupSavedNote').textContent));

    change('#paperForm [data-k=pageSize]', 'a4');
    check('Paper edits the real setup', S.settings.pageSize === 'a4');
    check('Sheet header shows the count at once', $('#secVal-layout').textContent.startsWith(`${layout().per} cards · ${layout().cols} × ${layout().rows}`));
    check('Sheet keeps its place after a change', S.activeSheet === 1 && S.zoomMode === 'manual');

    $('#btnCutModeCameo').click();
    check('Silhouette keeps a landscape sheet on the standard template', S.settings.silhouette && S.settings.scmTemplate === 'standard' && S.settings.orientation === 'landscape');
    change('#setting-orientation-portrait', true);
    check('Portrait picks the borderless template: a portrait page, 9 upright cards',
      S.settings.scmTemplate === 'borderless' && S.settings.orientation === 'portrait' && layout().W < layout().H && layout().per === 9 && layout().rot === 0);
    check('The direction buttons say what the sheet is', $('#paperForm label.on input')?.value === 'portrait');
    change('#scmTemplate', 'standard');
    check('Choosing a template sets the direction it is laid out in', S.settings.orientation === 'landscape' && $('#paperForm label.on input')?.value === 'landscape');
    $('#btnCutModeRotary').click();
    check('By hand turns the cutter off', !S.settings.silhouette && visible($('#rotarySection')) && !visible($('#cameoSection')));

    change('#num-brightness', 110);
    check('Color edits the real brightness', S.settings.brightness === 110);
    check('A changed color offers its reset', !$('#resetColors').hidden && !$('[data-reset-k=brightness]').disabled);

    if (!phone) {
      $('#btnCloseSetup').click();
      check('Hide collapses the panel and gives the sheet the room', !visible(panel) && visible($('#btnShowPrintSetup')));
      $('#btnShowPrintSetup').click();
      check('Show settings brings it back', visible(panel) && $('#btnShowPrintSetup').getAttribute('aria-expanded') === 'true');
    } else {
      $('[data-mview=proof]').click(); await sleep(700);
      check('Phone Preview tab leaves settings', !visible(panel) && visible(proof));
    }

    S.mode = 'order'; applyMode(); renderAll();
    if (!phone) check('Order mode keeps the panel for order settings', visible(panel) && visible($('#oStock')));
    check('Order mode hides every print section', ['layout','printer','alignment','color'].every(page => !visible($('#settingsPage-' + page))));
    check('Panel is titled for the order', $('#settingsViewTitle').textContent === 'Order settings');
    return failed.length ? {failed} : true;
  } finally {
    document.body.classList.toggle('settings-collapsed', originalCollapsed);
    Object.assign(S, original); applyMode(); renderAll();
  }
})();
