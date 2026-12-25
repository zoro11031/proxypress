// Copy selection, bulk delete + undo, and single-copy artwork regression checks for tools/console-check.js.
(async () => {
  const original = JSON.parse(JSON.stringify(S)), originalSelection = [...selectedCopies], originalDeck = selectionDeck, originalAnchor = selectionAnchor;
  const api = mpcApi, search = mpcSearch, cards = mpcCards, index = [...localIndex], created = new Set(), fails = [];
  const originalSf = sf;
  const eq = (name, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) fails.push(`${name}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`); };
  const waitFor = async fn => { for (let i = 0; i < 100; i++) { if (fn()) return; await sleep(30); } throw new Error('Timed out waiting for selection UI'); };
  try {
    closeModal(true); closeCtx(); sf = async () => ({data:[], has_more:false});
    const c = document.createElement('canvas'); c.width = 900; c.height = 1260;
    c.getContext('2d').fillRect(0, 0, 900, 1260);
    const blob = await new Promise(r => c.toBlob(r)), key = await storeImage(blob); created.add(key);
    const entry = {uid:uid(), name:'Repeated card', qty:4, faces:[{name:'Front', custom:key}, {name:'Back', custom:key}]};
    const other = {uid:uid(), name:'Other card', qty:1, faces:[{name:'Other', custom:key}]};
    const d = {id:uid(), name:'Selection test', entries:[entry, other], updated:Date.now()};
    S.decks.push(d); S.deckId = d.id; S.mode = 'print'; S.showBacks = false; S.settings = {...DEFAULTS, dfcMode:'duplex'};
    applyMode(); renderAll(); await drawPreview();

    eq('a bulk change-art button, off until cards are selected', $('#changeSelectedArt')?.disabled, true);

    // Multi-select via Shift range and Ctrl toggle on sheet
    const copy = q => $(`#pages img[data-uid="${entry.uid}"][data-copy="${q}"]`);
    copy(0).click();
    eq('single selection shows change-art', $('#changeSelectedArt').disabled, false);
    eq('single selection delete button label', $('#deleteSelectedCards').textContent, 'Delete 1 card');
    copy(2).dispatchEvent(new MouseEvent('click', {bubbles:true, shiftKey:true}));
    eq('shift selects inclusive range', selectedCopies.size, 3);
    copy(1).dispatchEvent(new MouseEvent('click', {bubbles:true, ctrlKey:true}));
    eq('ctrl removes one copy', selectedCopies.size, 2);
    eq('partial row selection', $('#cardList [data-act="select"]').indeterminate, true);
    eq('selection actions visible', $('#cardSelection').hidden, false);
    eq('delete button shows selected count', $('#deleteSelectedCards').textContent, 'Delete 2 cards');
    eq('multi-select offers change-art for the selection', `${$('#changeSelectedArt').disabled} ${$('#changeSelectedArt').textContent}`, 'false Change art (2)');

    // Context menu on a multi-selected card offers single-card art + bulk delete
    openCtx(100, 100, entry, 0, 0);
    eq('ctx art label is single card', $('#ctx [data-c="art"]')?.textContent, 'Change art…');
    eq('ctx bulk delete label', $('#ctx [data-c="del-selected"]')?.textContent, 'Delete 2 selected cards');
    closeCtx();

    // Partial copy deletion via #deleteSelectedCards + Undo
    $('#deleteSelectedCards').click();
    await waitFor(() => buildSlots().length === 3);
    eq('partial bulk delete trims qty', d.entries.find(e => e.uid === entry.uid)?.qty, 2);
    eq('partial bulk delete clears selection', selectedCopies.size, 0);
    eq('undo toast visible after bulk delete', $('#toastAction').hidden, false);
    $('#toastAction').click();
    await waitFor(() => buildSlots().length === 5);
    eq('undo restores full qty', d.entries.find(e => e.uid === entry.uid)?.qty, 4);

    // Single-copy art change via proof footer still splits cleanly
    mpcApi = async () => ({languages:[]}); mpcSearch = async () => new Map(); mpcCards = async () => [];
    localIndex.splice(0, localIndex.length, {file:new File([blob], 'Front.png', {type:'image/png'}), key:normName('Front'), words:new Set(['front'])});
    copy(0).click();
    $('#changeSelectedArt').click();
    await waitFor(() => !!$('[data-src-tab=local]')); $('[data-src-tab=local]').click();
    await waitFor(() => !!$('#localArt figure[data-local]'));
    $('#localArt figure[data-local]').click();
    $('#btnApplyCandidate').click();
    await waitFor(() => buildSlots()[0].front.custom !== key);
    const slots = buildSlots();
    slots.forEach(s => created.add(s.front.custom));
    eq('single copy art edit preserves card count', slots.length, 5);
    eq('single copy art edit changes only chosen copy', slots.map(s => s.front.custom === key), [false, true, true, true, true]);
    eq('other face stays intact', slots.slice(0, 4).every(s => s.back.custom === key), true);
    eq('all entries retain distinct ids', new Set(d.entries.map(e => e.uid)).size, d.entries.length);
    eq('split quantities survive saved-data validation', cleanDeck(d).entries.reduce((n, e) => n + e.qty, 0), 5);

    // Select all across different cards + bulk delete + Undo
    $('#selectAllCards').click();
    eq('select all selects every copy across all entries', selectedCopies.size, 5);
    eq('select all disables when everything selected', $('#selectAllCards').disabled, true);
    $('#deleteSelectedCards').click();
    await waitFor(() => d.entries.length === 0);
    eq('bulk delete empties deck when all selected', buildSlots().length, 0);
    $('#toastAction').click();
    await waitFor(() => buildSlots().length === 5);
    eq('undo restores all deleted entries', d.entries.length, 3);

    // Filter-scoped Select all (art issues filter)
    const liveOther = d.entries.find(e => e.uid === other.uid);
    const savedOtherFace = liveOther.faces[0].custom;
    liveOther.faces[0].custom = null;
    S.filterNeedsArt = true;
    applyDeckFilter();
    $('#selectAllCards').click();
    eq('filtered select all selects only matching cards', selectedCopies.size, 1);
    eq('filtered select all picks Other card', selectedCopies.has(copyKey(liveOther, 0)), true);
    liveOther.faces[0].custom = savedOtherFace;
    S.filterNeedsArt = false;
    applyDeckFilter();

    // Delete key works even while focused on a .card-select checkbox, and Undo restores
    const cb = $$('#cardList [data-act="select"]').at(-1);
    cb.focus();
    cb.dispatchEvent(new KeyboardEvent('keydown', {key:'Delete', bubbles:true, cancelable:true}));
    await waitFor(() => buildSlots().length === 4);
    eq('Delete key deletes selected card from checkbox focus', d.entries.some(e => e.uid === other.uid), false);
    $('#toastAction').click();
    await waitFor(() => buildSlots().length === 5);

    // Escape clears selection
    $('#selectAllCards').click();
    eq('selection populated before Escape', selectedCopies.size, 5);
    document.dispatchEvent(new KeyboardEvent('keydown', {key:'Escape', bubbles:true, cancelable:true}));
    eq('Escape clears selection', selectedCopies.size, 0);

    // A card chosen in the list is focused on its sheet even when the sheet is drawn
    // again meanwhile, and keeps that focus through later redraws.
    const focused = () => [document.activeElement?.closest('#pages') ? 'sheet' : 'elsewhere', document.activeElement?.dataset.uid === other.uid];
    revealQueueCard(other); await sleep(0); drawPreview(); await sleep(0); drawPreview();
    await sleep(700);
    eq('a redraw does not cancel focusing a card', focused(), ['sheet', true]);
    await drawPreview();
    eq('a redraw keeps the focused card', focused(), ['sheet', true]);
    selectedCopies.clear(); document.activeElement.blur(); syncCardSelection();

    // Order gallery range selection & deck switch cleanup
    S.mode = 'order'; applyMode(); renderAll(); await drawPreview();
    eq('order gallery shows each copy', $$('#pages .tile').length, 5);
    const gallery = $$('#pages img[data-copy][data-face="0"]');
    gallery[0].click(); gallery[2].dispatchEvent(new MouseEvent('click', {bubbles:true, shiftKey:true}));
    eq('order gallery supports range selection', selectedCopies.size, 3);
    S.deckId = original.deckId; renderAll();
    eq('switching decks clears selection', selectedCopies.size, 0);
  } catch (err) { fails.push(`${err.message}\n${err.stack}`); }
  finally {
    closeModal(true); closeCtx(); sf = originalSf; mpcApi = api; mpcSearch = search; mpcCards = cards; localIndex.splice(0, localIndex.length, ...index);
    S.filterNeedsArt = false;
    Object.assign(S, original); selectedCopies = new Set(originalSelection); selectionDeck = originalDeck; selectionAnchor = originalAnchor;
    applyMode(); renderAll(); await drawPreview();
    await sleep(50);
    for (const key of created) await removeImageIfUnused(key);
    save();
  }
  return fails.length ? {failed:fails} : true;
})();
