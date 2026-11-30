// Probe for tools/console-check.js --probe tools/workspace-probe.js
// Tests the 3-column workspace layout, live sheet proof view toggles, card queue,
// print setup inspector, and persistent export bar against the reference redesign.
(async () => {
  const fails = [];
  const eq = (name, got, want) => {
    if (got !== want) fails.push(`${name}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`);
  };

  try {
    // 1. Verify 3-column layout structure
    const main = $('main');
    const cs = getComputedStyle(main);
    const cols = cs.gridTemplateColumns.split(/\s+/);
    eq('main has 3 columns in desktop print mode', cols.length, 3);
    eq('left queue column exists', !!$('main>aside'), true);
    eq('center proof stage exists', !!$('#stage'), true);
    eq('right settings column exists', !!$('#printSettingsView').getClientRects().length, true);

    // 2. Add sample cards to deck to verify queue & proof integration
    const d = deck();
    const samplePng = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';
    d.entries = [
      {uid: 'c1', name: 'Black Lotus', qty: 1, faces: [{name: 'Black Lotus', custom: null, scryArt: samplePng, normal: samplePng}]},
      {uid: 'c2', name: 'Mox Diamond', qty: 1, faces: [{name: 'Mox Diamond', custom: null, scryArt: samplePng, normal: samplePng}]}
    ];
    S.settings.pageSize = 'letter';
    S.settings.orientation = 'landscape';
    S.settings.cols = 4;
    S.settings.rows = 2;
    S.welcomed = true; closeModal(true);
    S.showBacks = false;
    S.showCuts = false;
    renderAll();
    await drawPreview();

    // 3. Verify Card Queue elements
    const queueHd = $('.queue-hd');
    eq('queue header visible', !!queueHd && getComputedStyle(queueHd).display !== 'none', true);
    eq('queue copy count displays 2 copies', $('#queueCopyCount').textContent, '2 copies');
    eq('queue ready status populated', $('#queueReadyStatus').textContent.length > 0, true);

    const cards = $$('#cardList .card');
    eq('two card rows rendered', cards.length, 2);
    const copyBadge = cards[0].querySelector('.copy-badge');
    eq('card row has one visible quantity editor', cards[0].querySelectorAll('input[data-act=qty]').length, 1);
    eq('duplicate quantity badge is hidden', getComputedStyle(copyBadge).display, 'none');

    // 4. Verify Center Proof Stage and View Controls
    eq('sheet picker shows Sheet 1 of 1', $('#sheetJumpSel').selectedOptions[0]?.textContent, 'Sheet 1 of 1');
    eq('proof front button on', $('#btnProofFront').classList.contains('on'), true);
    eq('proof back button off', $('#btnProofBack').classList.contains('on'), false);
    eq('proof guides button off', $('#btnProofGuides').classList.contains('on'), false);

    // Click Back view button
    S.settings.backs = true; S.settings.backImage = samplePng; await drawPreview();
    $('#btnProofBack').click();
    eq('showBacks enabled via proof toggle', S.showBacks, true);
    eq('proof back button now on', $('#btnProofBack').classList.contains('on'), true);

    // Click Front view button; guides are front-only, so toggle them there
    $('#btnProofFront').click();
    eq('showBacks disabled via front button', S.showBacks, false);
    $('#btnProofGuides').click();
    eq('showCuts enabled via proof toggle', S.showCuts, true);
    eq('proof guides button now on', $('#btnProofGuides').classList.contains('on'), true);
    S.settings.backs = false; S.settings.backImage = null; await drawPreview();

    // 5. Verify Card Detail Footer
    eq('proof card footer hidden without selection', $('#proofCardFooter').style.display, 'none');
    selectCardCopy('c1', 0);
    eq('proof card name populated', $('#proofCardName').textContent, 'Black Lotus');
    eq('proof card trim dimensions displayed', $('#proofCardTrim').textContent.includes('63 × 88 mm trim'), true);

    // 6. Verify Right Inspector Summaries
    const layoutVal = $('#secVal-layout');
    eq('layout header names Letter landscape', /Letter/.test(layoutVal.textContent) && /landscape/i.test(layoutVal.textContent), true);
    eq('layout header shows 4 × 2', layoutVal.textContent.includes('4 × 2'), true);
    eq('layout header says nothing about sides when single-sided', /2-sided/.test(layoutVal.textContent), false);
    eq('cutting header shows the hand-cut guides', /cut lines|brackets|outlines|ticks|No guides/i.test($('#secVal-cutting').textContent), true);
    eq('alignment header populated', $('#secVal-alignment').textContent.length > 0, true);

    // 7. Verify Persistent Bottom Export Bar
    const bar = $('#workspaceBar');
    eq('workspace export bar exists', !!bar, true);
    eq('workspace export bar has ready status', /Checking|Ready|Review warnings|Blocked/.test($('#barStatus').textContent), true);
    eq('workspace review export button exists', !!$('#btnReviewExport'), true);

    // 8. A double-faced card never makes the job double-sided silently
    eq('no sides notice for single-faced deck', $('#inspSidesNote').hidden, true);
    S.settings.dfcMode = 'duplex'; S.settings.dfcChosen = false;
    d.entries.push({uid: 'c3', name: 'Delver of Secrets', qty: 1, faces: [{name: 'Delver of Secrets', custom: null, scryArt: samplePng, normal: samplePng}, {name: 'Insectile Aberration', custom: null, scryArt: samplePng, normal: samplePng}]});
    renderAll(); await drawPreview();
    eq('sides notice shown after a double-faced card', $('#inspSidesNote').hidden, false);
    eq('layout value marked as changed', $('#secVal-layout').classList.contains('changed'), true);
    $('#dfcSeparate').click(); await drawPreview();
    eq('separate choice sets dfcMode', S.settings.dfcMode, 'separate');
    eq('sides notice cleared after choosing', $('#inspSidesNote').hidden, true);
    eq('job is single-sided after separate choice', /2-sided/.test($('#secVal-layout').textContent), false);

    // 9. Verify missing-art thumbnail placeholder (never broken empty src)
    eq('missing-art thumb returns inline svg placeholder', thumbSrcSync({}).startsWith('data:image/svg+xml,'), true);

    // 10. Verify Add Cards live decklist summary, Clear button, and Quick Add single card
    openDeckImport();
    $('#listIn').value = '4 Lightning Bolt\n1 Sol Ring (CMM) 410';
    $('#listIn').dispatchEvent(new Event('input', {bubbles: true}));
    eq('live decklist summary counts 5 cards', $('#listInCount').textContent, '5 cards');
    eq('clear button visible when listIn has text', $('#btnClearListIn').hidden, false);
    $('#listIn').value = 'https://moxfield.com/decks/abc123';
    $('#listIn').dispatchEvent(new Event('input', {bubbles: true}));
    eq('live decklist summary detects Moxfield link', $('#listInCount').textContent, 'Moxfield link');
    $('#btnClearListIn').click();
    eq('clear button empties listIn and hides pill', $('#listIn').value === '' && $('#listInCount').hidden, true);

    const origSf = sf;
    try {
      sf = async () => ({id: 'bolt-id', name: 'Lightning Bolt', set: 'lea', collector_number: '161', image_uris: {png: samplePng, normal: samplePng}, type_line: 'Instant', color_identity: ['R']});
      await quickAddSingleCard('Lightning Bolt', 2);
      const bolt = d.entries.find(x => x.scryId === 'bolt-id');
      eq('quickAddSingleCard adds requested copies', bolt?.qty, 2);
    } finally { sf = origSf; }

    // 11. Verify Community Art comparison displays reported card.dpi (e.g. 810 DPI), not thumbnail ~108 DPI
    const fakeId = 'fake-mpc-810dpi-id';
    mpcDetails.set(fakeId, {identifier: fakeId, name: 'Toxic Deluge (b)', sourceName: 'WillieTanner', dpi: 810, size: 5800000});
    openMpcPicker({e: d.entries[0], i: 0});
    await sleep(60);
    const commGrid = $('#mpcGrid');
    if (commGrid) {
      commGrid.innerHTML = `<figure data-id="${fakeId}" aria-pressed="false"><img src="${samplePng}" alt=""><figcaption>Toxic Deluge (b)</figcaption></figure>`;
      commGrid.querySelector('figure').click();
      await sleep(60);
      const dpiTxt = $('#cmpCandidateDpi')?.textContent || '';
      eq('community art comparison shows 810 DPI without Low resolution warning', dpiTxt.includes('810 DPI') && !/Low resolution/i.test(dpiTxt), true);
    }
    closeModal(true);

    // 12. Verify upgraded frontend caching: true LRU, slim cardCache + O(1) index + TTL, blob previewCache (no sessionStorage thrashing)
    const lru = new Map();
    boundedCacheSet(lru, 'a', 1, 2); boundedCacheSet(lru, 'b', 2, 2);
    eq('boundedCacheGet refreshes recency', boundedCacheGet(lru, 'a'), 1);
    boundedCacheSet(lru, 'c', 3, 2);
    eq('true LRU evicts least-recently-used key b, keeping a', lru.has('a') && !lru.has('b') && lru.has('c'), true);

    cacheCard({id: 'slim-1', name: 'Slim Test', set: 'tst', collector_number: '42', prices: {usd: '99'}, legalities: {vintage: 'legal'}, image_uris: {png: samplePng, art_crop: 'ignored'}});
    const slimHit = lookupCachedCard({name: 'Slim Test'});
    eq('lookupCachedCard finds card via O(1) name index and strips bloated fields', slimHit?.id === 'slim-1' && slimHit.prices === undefined && slimHit.legalities === undefined && slimHit.image_uris?.art_crop === undefined, true);
    const setCnHit = lookupCachedCard({set: 'tst', collector_number: '42'});
    eq('lookupCachedCard finds card via O(1) set|cn index', setCnHit?.id, 'slim-1');
    slimHit._ts = Date.now() - CARD_CACHE_TTL_MS - 1000;
    eq('lookupCachedCard respects TTL expiry', lookupCachedCard({id: 'slim-1'}), null);
    cardCache.delete('slim-1');

    const sessBefore = Object.keys(sessionStorage).filter(k => k.startsWith('pp_p_')).length;
    const pUrl = await previewUrl(d.entries[0].faces[0]);
    const sessAfter = Object.keys(sessionStorage).filter(k => k.startsWith('pp_p_')).length;
    eq('previewUrl uses blob URL without writing pp_p_ entries into sessionStorage', typeof pUrl === 'string' && (pUrl.startsWith('blob:') || pUrl.startsWith('data:')) && sessAfter === sessBefore, true);

    if (fails.length) return {failed: fails};
    return true;
  } catch (err) {
    return {failed: [`Unexpected error: ${err.message}\n${err.stack}`]};
  }
})();
