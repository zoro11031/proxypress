(async () => {
  const savedDecks = structuredClone(S.decks), savedDeckId = S.deckId, savedSettings = structuredClone(S.settings);
  const savedStdDef = S.standardColorDefaults ? {...S.standardColorDefaults} : null, savedFoilDef = S.foilColorDefaults ? {...S.foilColorDefaults} : null;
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

    // 1. Fresh load starts in Quick print by default (never mutating saved decks or spawning a zombie "My deck").
    check('fresh load starts in Quick print by default', isTempDeck() && S.deckId === TEMP_DECK_ID);
    check('deck picker shows Quick print, without the temporary warning while it is empty', $('#deckPickerName').textContent === 'Quick print' && !$('#deckPicker').classList.contains('is-temp'));
    check('an empty Quick print shows no save status', $('#saveStatus').hidden && !$('#saveStatus').classList.contains('is-temp'));
    check('empty Quick print hides header Save as deck button', $('#btnSaveTempDeck').hidden);

    // 2. Create a saved deck inline via the Deck Picker popover (no modal) and configure non-default settings.
    $('#deckPicker').open = true;
    $('#dpNewBtn').click();
    $('#dpNewInput').value = 'Configured Deck';
    $('#dpNewForm').dispatchEvent(new Event('submit', {cancelable: true}));
    await waitFor(() => !isTempDeck() && deck()?.name === 'Configured Deck');
    const cfgDeck = deck();
    const c = document.createElement('canvas'); c.width = 744; c.height = 1039;
    const ctx = c.getContext('2d'); ctx.fillStyle = '#446688'; ctx.fillRect(0, 0, c.width, c.height);
    key = await storeImage(await new Promise(r => c.toBlob(r, 'image/png')));
    S.printer = 'mf753';
    S.presets = [{id:'pr-test', name:'Foil Cameo', settings:{...DEFAULTS, orientation:'landscape', pageSize:'letter'}}];
    S.activePreset = 'pr-test';
    S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', silhouette:true, scmTemplate:'standard', stock:'foil', ...DEFAULT_FOIL_COLORS, whiteBase:'smart', whiteBaseStrength:80, backs:true, backImage:key, offsetX:1.2, offsetY:-0.5});
    cfgDeck.cardback = {name:'Shared Back', custom:key};
    cfgDeck.calibrationState = {front:{kind:'measured', scope:calibrationScope(S.settings, S.printer, false), values:{offsetX:1.2, offsetY:-0.5, scaleX:100, scaleY:100, printRotate:0}}};
    save(true); await saveQueue; renderAll();

    // 3. Switch from Configured Deck into Quick print: inherits workshop preferences (cutting, color, alignment, stock, printer, preset), NOT deck cardback.
    $('#deckPicker').open = true;
    $(`[data-dp-pick="${TEMP_DECK_ID}"]`).click();
    await waitFor(() => isTempDeck() && !!$('[data-open-deck]'));
    check('entering Quick print preserves alignment, color, cutting tool, stock, and printer', S.settings.silhouette === true && S.settings.stock === 'foil' && S.settings.whiteBase === 'smart' && S.settings.brightness === DEFAULT_FOIL_COLORS.brightness && S.settings.offsetX === 1.2 && S.printer === 'mf753' && S.activePreset === 'pr-test' && deck().calibrationState?.front?.kind === 'measured');
    check('entering Quick print does NOT inherit deck-specific cardback', S.settings.backs === false && !S.settings.backImage && !deck().cardback);
    check('empty Quick print shows recent saved deck shortcut on canvas', !!$('[data-open-deck]') && $('#pages').textContent.includes('Configured Deck'));

    // 4. Add temporary cards & tweak print settings in Quick print, then simulate reload (await load()):
    //    the cards and print settings both stay, and S.decks stays untouched!
    deck().entries.push({uid:uid(), name:'Quick Proxy', qty:3, faces:[{name:'Quick Proxy', custom:key}]});
    S.settings.midtones = 128;
    save(true); await saveQueue; renderAll();
    const storedDecks = await store.get('kv', 'decks');
    check('header Save as deck button appears once Quick print has cards', !$('#btnSaveTempDeck').hidden);
    check('durable decks never include Quick print', !storedDecks.some(d => d.id === TEMP_DECK_ID));

    await load(); renderAll();
    check('reload opens in Quick print with its cards kept', isTempDeck() && deck().entries.length === 1 && deck().entries[0].name === 'Quick Proxy' && deck().entries[0].qty === 3);
    check('the kept card still has its uploaded art', !!(await store.get('images', key)));
    check('reload preserves print settings changed in Quick print', S.settings.midtones === 128 && S.settings.stock === 'foil' && S.settings.silhouette === true && S.printer === 'mf753');
    check('saved deck remains intact after reload', S.decks.some(d => d.id === cfgDeck.id && d.name === 'Configured Deck'));

    // 4b. Only Discard clears the cards, its Undo survives a reload, and the other account space's cards keep their art.
    const quickKey = await storeImage(await (await store.get('images', key)).slice()), otherKey = await storeImage(await (await store.get('images', key)).slice());
    deck().entries.push({uid:uid(), name:'Second Proxy', qty:1, faces:[{name:'Second Proxy', custom:quickKey}]});
    await store.set('kv', 'acct:77:quick', {id:TEMP_DECK_ID, entries:[{uid:uid(), name:'Other', qty:1, faces:[{name:'Other', custom:otherKey}]}]});
    save(true); await saveQueue; await load(); await sleep(200);
    check('images in a kept Quick print survive startup cleanup', !!(await store.get('images', quickKey)) && !!(await store.get('images', otherKey)));
    await store.del('kv', 'acct:77:quick');
    discardQuickPrint(false); save(true); await saveQueue;
    check('Discard clears the stored cards', !(await store.get('kv', 'quick')));
    $('#toastAction').click(); save(true); await saveQueue; await load();
    check('Undo after Discard is stored too', deck().entries.length === 2);
    discardQuickPrint(false); save(true); await saveQueue; await load(); renderAll();
    check('discarded cards stay gone after a reload', isTempDeck() && deck().entries.length === 0);

    // 5. Manage saved decks directly inside the Deck Picker without switching into them (Rename, Copy, Delete + Undo).
    $('#deckPicker').open = true;
    $(`[data-dp-rename="${cfgDeck.id}"]`).click();
    const renForm = $(`[data-dp-rename-form="${cfgDeck.id}"]`);
    $('input', renForm).value = 'Renamed Deck';
    renForm.dispatchEvent(new Event('submit', {bubbles: true, cancelable: true}));
    check('inline rename updates deck without switching away from Quick print', isTempDeck() && S.decks.find(d => d.id === cfgDeck.id)?.name === 'Renamed Deck');

    $(`[data-dp-dup="${cfgDeck.id}"]`).click();
    check('duplicate creates a copy without switching', isTempDeck() && S.decks.some(d => d.name === 'Renamed Deck (copy)'));

    const copyDeck = S.decks.find(d => d.name === 'Renamed Deck (copy)');
    $(`[data-dp-del="${copyDeck.id}"]`).click();
    check('delete removes deck with Undo toast', !S.decks.some(d => d.id === copyDeck.id) && !$('#toastAction').hidden && $('#toastAction').textContent === 'Undo');
    $('#toastAction').click();
    check('Undo restores deleted deck', S.decks.some(d => d.id === copyDeck.id));

    // 6. Deleting the last saved deck drops cleanly into Quick print without creating a zombie "My deck".
    for (const d of [...S.decks]) deleteSavedDeckWithUndo(d);
    check('deleting all saved decks leaves S.decks empty and active in Quick print', S.decks.length === 0 && isTempDeck());

    // 7. Promote Quick print via Save as deck.
    deck().entries.push({uid:uid(), name:'Promoted Bolt', qty:4, faces:[{name:'Promoted Bolt', custom:key}]});
    renderAll();
    const origAskText = askText;
    askText = async () => 'Promoted Quick Print';
    try { await saveTempAsDeck(); } finally { askText = origAskText; }
    await saveQueue;
    check('Save as deck promotes Quick print into S.decks', !isTempDeck() && S.decks.length === 1 && deck().name === 'Promoted Quick Print' && deck().entries.length === 1);
    check('saveStatus returns to Saved after promoting', $('#saveStatus').textContent === 'Saved' && $('#saveStatus').classList.contains('is-saved'));

    // 8. Colours are part of the one setup: every deck and Quick print use them, and each stock keeps its own.
    const customDeck = {id:uid(), name:'Custom Color Deck', entries:[], updated:Date.now(), cardback:null, printSettings:cleanSettings({...DEFAULTS, stock:'standard', midtones:132})};
    S.decks.push(customDeck);
    S.settings = cleanSettings({...S.settings, stock:'standard', brightness:104, midtones:118, shadows:15, saturation:120, contrast:106, foilTint:0});
    save(true); await saveQueue;
    activateDeck(customDeck.id);
    check('a deck with its own old colours uses the setup colours', S.settings.midtones === 118 && S.settings.shadows === 15 && S.settings.saturation === 120);
    $('#stockFoil').click();
    check('foil has its own colours', S.settings.stock === 'foil' && S.settings.midtones !== 118);
    S.settings.midtones = 131; save();
    $('#stockStandard').click();
    check('back to standard brings its colours back', S.settings.stock === 'standard' && S.settings.midtones === 118);
    $('#stockFoil').click();
    check('and foil remembers its own', S.settings.midtones === 131);
    $('#stockStandard').click();
    save(true); await saveQueue;
    await load(); renderAll();
    check('reloading into Quick print keeps the setup colours', isTempDeck() && S.settings.midtones === 118 && S.settings.shadows === 15 && S.settings.saturation === 120);

    // 9. Signed-in account boot and login always start in Quick print (never auto-opening the last saved deck).
    const origAccountRequest = accountRequest;
    const savedAcc = {...ACC};
    try {
      const serverDeck = {id:'acct-saved-1', name:'Account Saved Deck', entries:[], updated:Date.now(), cardback:null, printSettings:cleanSettings({...DEFAULTS, stock:'standard'})};
      accountRequest = async path => {
        if (path === '/account/me') return {ok:true, status:200, data:{accountsEnabled:true, authenticated:true, hasData:true, revision:3, updated:Date.now(), user:{id:42, username:'justin', created:Date.now()}}};
        if (path === '/account/state') return {ok:true, status:200, data:{revision:3, updated:Date.now(), state:{version:1, decks:[serverDeck], presets:[], images:{}, deckId:serverDeck.id, settings:cleanSettings({...DEFAULTS, stock:'standard'})}}};
        return {ok:false, status:404, data:{}};
      };
      const boot = await initAccount();
      await load({openSavedDeck: boot.openSavedDeck});
      renderAll();
      check('authenticated boot opens in Quick print instead of last saved deck', boot.authenticated && !boot.openSavedDeck && isTempDeck() && S.decks.some(d => d.id === serverDeck.id));
      await pullAccountFromServer({reload:true});
      check('pullAccountFromServer default stays in Quick print on login', isTempDeck() && S.decks.some(d => d.id === serverDeck.id));
    } finally {
      accountRequest = origAccountRequest;
      await Promise.all([
        store.del('kv', 'acct:42:decks'),
        store.del('kv', 'acct:42:ui'),
        store.del('kv', 'acct:42:presets')
      ]).catch(() => {});
      Object.assign(ACC, savedAcc);
    }

    return fails.length ? {failed: fails} : true;
  } catch (err) {
    return {failed: [...fails, err.stack || err.message || String(err)]};
  } finally {
    S.tempDeck = null;
    S.decks = savedDecks;
    S.deckId = savedDeckId;
    S.lastSavedDeckId = savedDeckId;
    S.settings = savedSettings;
    S.standardColorDefaults = savedStdDef;
    S.foilColorDefaults = savedFoilDef;
    if (key) await removeImageIfUnused(key).catch(() => {});
    try { localStorage.removeItem(TEMP_ORPHANS_KEY); } catch {}
    save(true); await saveQueue;
    renderAll();
  }
})();
