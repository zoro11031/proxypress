(async () => {
  const savedDecks = structuredClone(S.decks), savedDeckId = S.deckId, savedSettings = structuredClone(S.settings);
  const fails = [];
  const check = (name, ok) => { if (!ok) fails.push(name); };
  const waitFor = async (fn, ms = 4000) => {
    const end = Date.now() + ms;
    while (Date.now() < end) { if (fn()) return true; await sleep(40); }
    return false;
  };
  let key;
  try {
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    const origDeck = deck();
    const origCount = S.decks.length;
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cols:4, rows:2, brightness:112, backs:false});
    save(true); await saveQueue;

    // 1. Open Quick print via deck selector.
    $('#deckSel').value = TEMP_DECK_ID;
    $('#deckSel').dispatchEvent(new Event('change'));
    await waitFor(() => isTempDeck() && $('#pages').textContent.includes('Quick print'));
    check('selecting Quick print activates temp deck', isTempDeck() && S.deckId === TEMP_DECK_ID);
    check('quick print inherits current print settings', S.settings.brightness === 112 && S.settings.orientation === 'landscape');
    check('quick print is NOT added to S.decks', S.decks.length === origCount && !S.decks.some(d => d.id === TEMP_DECK_ID));
    check('saveStatus shows Not saved with is-temp class', $('#saveStatus').textContent === 'Not saved' && $('#saveStatus').classList.contains('is-temp'));
    check('empty quick print hides header Save as deck button', $('#btnSaveTempDeck').hidden);
    check('deckMenu shows quick print actions and hides Rename/Duplicate/Delete', !$('#deckSaveTemp').hidden && !$('#deckCloseTemp').hidden && $('#deckCloseTemp').textContent === 'Exit quick print' && $('#deckTemp').hidden && $('#deckRename').hidden && $('#deckDup').hidden && $('#deckDel').hidden);
    check('empty workspace explains quick print mode', $('#pages').textContent.includes('Quick print'));

    // 2. Add a card + custom image and trigger durable save: quick print must NOT persist to kv:decks or kv:ui.deckId.
    const c = document.createElement('canvas'); c.width = 744; c.height = 1039;
    const ctx = c.getContext('2d'); ctx.fillStyle = '#446688'; ctx.fillRect(0, 0, c.width, c.height);
    key = await storeImage(await new Promise(r => c.toBlob(r, 'image/png')));
    deck().entries.push({uid:uid(), name:'Quick Proxy', qty:3, faces:[{name:'Quick Proxy', custom:key}]});
    S.settings.brightness = 125;
    save(true); await saveQueue;
    renderAll();
    const storedDecks = await store.get('kv', 'decks');
    const storedUi = await store.get('kv', 'ui');
    check('header Save as deck button appears once quick print has cards', !$('#btnSaveTempDeck').hidden);
    check('populated quick print menu says Discard quick print', $('#deckCloseTemp').textContent === 'Discard quick print');
    check('saveStatus remains Not saved after save()', $('#saveStatus').textContent === 'Not saved' && $('#saveStatus').classList.contains('is-temp'));
    check('durable decks never include quick print', storedDecks.length === origCount && !storedDecks.some(d => d.id === TEMP_DECK_ID));
    check('durable ui.deckId stays on saved deck', storedUi.deckId === origDeck.id);
    check('editing settings in quick print does not mutate saved deck', origDeck.printSettings.brightness === 112);

    // 3. Switching to saved deck keeps quick print cards in memory for this session and shows count in selector.
    $('#deckSel').value = origDeck.id;
    $('#deckSel').dispatchEvent(new Event('change'));
    await waitFor(() => !isTempDeck() && $(`#deckSel option[value="${TEMP_DECK_ID}"]`)?.textContent === 'Quick print (3)');
    const tempOpt = $(`#deckSel option[value="${TEMP_DECK_ID}"]`);
    check('switching back restores saved deck and shows quick print count', S.deckId === origDeck.id && tempOpt?.textContent === 'Quick print (3)');

    // 4. Re-enter via #deckTemp menu item and close with Undo.
    $('#deckTemp').click();
    await waitFor(() => isTempDeck());
    check('re-entering temp preserves session cards', deck().entries.length === 1 && deck().entries[0].qty === 3);
    $('#deckCloseTemp').click();
    await waitFor(() => !isTempDeck() && S.deckId === origDeck.id);
    check('closing temp returns to last saved deck', S.deckId === origDeck.id && !S.tempDeck);
    check('closing non-empty temp offers Undo', !$('#toastAction').hidden && $('#toastAction').textContent === 'Undo');
    $('#toastAction').click();
    await waitFor(() => isTempDeck() && deck().entries.length === 1);
    check('Undo restores closed temp workspace', isTempDeck() && deck().entries[0].name === 'Quick Proxy');

    // 5. Promote temp workspace via Save as deck.
    const origAskText = askText;
    askText = async () => 'Promoted Quick Print';
    try {
      await saveTempAsDeck();
    } finally { askText = origAskText; }
    await saveQueue;
    check('Save as deck promotes temp into S.decks and clears tempDeck', !isTempDeck() && !S.tempDeck && S.decks.length === origCount + 1 && deck().name === 'Promoted Quick Print' && deck().entries.length === 1);
    check('saveStatus returns to Saved after promoting', $('#saveStatus').textContent === 'Saved' && $('#saveStatus').classList.contains('is-saved'));

    return fails.length ? {failed: fails} : true;
  } finally {
    S.tempDeck = null;
    S.decks = savedDecks;
    S.deckId = savedDeckId;
    S.lastSavedDeckId = savedDeckId;
    S.settings = savedSettings;
    if (key) await removeImageIfUnused(key).catch(() => {});
    try { localStorage.removeItem(TEMP_ORPHANS_KEY); } catch {}
    save(true); await saveQueue;
    renderAll();
  }
})();
