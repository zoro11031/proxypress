// The print settings panel is docked beside the sheet: every change is seen on the
// sheet as it is made, and nothing ever hides the preview on a desktop window.
(async () => {
  const original = structuredClone(S), failed = [];
  const originalCollapsed = document.body.classList.contains('settings-collapsed');
  const check = (label, pass) => { if (!pass) failed.push(label); };
  const visible = el => !!el?.getClientRects().length;
  const panel = $('#printSettingsView'), proof = $('#stage');
  const change = (selector, value) => {
    const el = $(selector);
    if (el.type === 'checkbox') el.checked = value; else el.value = value;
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
    check('Header stays put while scrolling', getComputedStyle($('.settings-panel-hdr')).position === 'sticky');
    check('Layout section is expanded', !$('#settingsBody-layout').hidden);

    change('#paperForm [data-k=pageSize]', 'a4');
    check('Paper edits the real setup', S.settings.pageSize === 'a4');
    check('Layout header shows the new paper at once', $('#secVal-layout').textContent.includes('A4'));
    check('Sheet keeps its place after a change', S.activeSheet === 1 && S.zoomMode === 'manual');

    $('#tabNav-cutting').click();
    check('Cutting section expands', !$('#settingsBody-cutting').hidden);
    $('#btnCutModeCameo').click();
    check('Cutting header follows the cutter', S.settings.silhouette && /Silhouette cutter/.test($('#secVal-cutting').textContent));
    $('#btnCutModeRotary').click();
    $('#tabNav-cutting').click();
    check('Cutting section collapses again', $('#settingsBody-cutting').hidden && $('#tabNav-cutting').getAttribute('aria-expanded') === 'false');

    $('#tabNav-color').click();
    change('#num-brightness', 110);
    check('Color edits the real brightness', S.settings.brightness === 110);
    check('Color header says the colors are adjusted', $('#secVal-color').textContent === 'Standard · adjusted');

    if (!phone) {
      $('#btnCloseSetup').click();
      check('Hide collapses the panel and gives the sheet the room', !visible(panel) && visible($('#btnShowPrintSetup')));
      $('#btnShowPrintSetup').click();
      check('Show settings brings it back', visible(panel) && !visible($('#btnShowPrintSetup')));
    } else {
      $('[data-mview=proof]').click(); await sleep(700);
      check('Phone Preview tab leaves settings', !visible(panel) && visible(proof));
    }

    S.mode = 'order'; applyMode(); renderAll();
    if (!phone) check('Order mode keeps the panel for order settings', visible(panel) && visible($('#oStock')));
    check('Order mode hides every print section', ['layout','cutting','printer','alignment','color'].every(page => !visible($('#settingsPage-' + page))));
    check('Panel is titled for the order', $('#settingsViewTitle').textContent === 'Order settings');
    return failed.length ? {failed} : true;
  } finally {
    document.body.classList.toggle('settings-collapsed', originalCollapsed);
    Object.assign(S, original); applyMode(); renderAll();
  }
})();
