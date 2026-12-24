// Probe for tools/console-check.js --probe. Runs inside the page.
//
// Deleting the open deck must leave every other deck's settings alone, one deck
// can be imported from a full backup, and automatic art covers a deck whose
// search results outnumber the art detail cache.
(async () => {
  const fails = [], check = (name, ok) => { if (!ok) fails.push(name); };
  const original = structuredClone(S), realFetch = window.fetch, realRender = renderAll, realDraw = drawPreview, realBase = mpcBaseP, realSources = mpcSources;
  const canvas = document.createElement('canvas'); canvas.width = 63; canvas.height = 88;
  const image = canvas.toDataURL();
  const link = 'https://cards.scryfall.io/png/front/a/a/fixture.png';
  const entry = (name, face = {png:link}) => ({uid:uid(), qty:1, name, faces:[{name, ...face}], tokens:[]});
  const project = (id, backImage, dfcMode, stock) => ({id, name:id, updated:1, entries:[entry(id)],
    printSettings:cleanSettings({...DEFAULTS, backs:true, backImage, dfcMode}), orderSettings:{stock, foil:false}});
  const temp = () => ({id:TEMP_DECK_ID, name:'Quick print', temp:true, updated:1, entries:[entry('Temp')], cardback:null,
    printSettings:cleanSettings(DEFAULTS), orderSettings:{stock:MPC_STOCKS[0], foil:false}});
  try {
    S.welcomed = true;
    // The fixtures name remote art, so nothing here may draw it.
    renderAll = () => {}; drawPreview = async () => {};

    for (const quick of [null, temp()]) for (const at of [0, 1, 2]) {
      const label = `${quick ? 'with' : 'without'} quick print, position ${at}`;
      const kept = [project('kept-one', 'back-one', 'front', MPC_STOCKS[0]), project('kept-two', 'back-two', 'front', MPC_STOCKS[1])];
      const gone = project('gone', 'back-gone', 'separate', MPC_STOCKS[3]);
      S.decks = [...kept]; S.decks.splice(at, 0, gone); S.tempDeck = quick && structuredClone(quick);
      S.deckId = gone.id; S.settings = cleanSettings(gone.printSettings); Object.assign(S.mpc, gone.orderSettings);
      deleteSavedDeckWithUndo(gone);
      clearTimeout(deletedDeckUndoTimer);
      check(`other decks keep their settings (${label})`, kept.every((d, i) => d.printSettings.backImage === ['back-one', 'back-two'][i]
        && d.printSettings.dfcMode === 'front' && d.orderSettings.stock === MPC_STOCKS[i]));
      check(`quick print keeps its settings (${label})`, !quick || S.tempDeck.printSettings.backImage === null && S.tempDeck.orderSettings.stock === MPC_STOCKS[0]);
      check(`the next deck opens with its own back (${label})`, kept.includes(deck()) && S.settings.backImage === deck().printSettings.backImage);
      $('#toastAction').click();
      check(`undo restores the deck (${label})`, S.decks.indexOf(gone) === at && deck() === gone && S.settings.backImage === 'back-gone');
    }
    const only = project('only', 'back-only', 'front', MPC_STOCKS[0]);
    S.decks = [only]; S.tempDeck = temp(); S.deckId = only.id; S.settings = cleanSettings(only.printSettings);
    deleteSavedDeckWithUndo(only); clearTimeout(deletedDeckUndoTimer); deletedDeckUndo = null;
    check('deleting the last deck opens quick print unchanged', isTempDeck() && !S.decks.length && S.lastSavedDeckId === null && S.settings.backImage === null);

    // One deck out of a full backup, where online art is a link and not an image.
    const wanted = {...project('wanted', null, 'duplex', MPC_STOCKS[0]), cardback:{name:'Card back', custom:'own-back'}, entries:[entry('Linked'), entry('Uploaded', {custom:'upload'})]};
    const backup = {app:'proxy-press', version:1, decks:[wanted], settings:{...DEFAULTS, backImage:'other-back'}, images:{upload:image, 'own-back':image, 'other-back':image}};
    await openPrintDeckFile(new File([JSON.stringify(backup)], 'backup.json', {type:'application/json'}));
    await $('#backupDeckImport').onclick();
    const got = S.decks.find(d => d.name === 'wanted');
    check('a deck with linked art imports from a backup', got?.entries.length === 2 && got.entries[0].faces[0].png === link && !!await store.get('images', got.entries[1].faces[0].custom));
    check('it keeps its own card back', got?.cardback?.custom && got.cardback.srcBleed === undefined);
    const file = {app:'proxy-press', type:'print-deck', version:1, deck:{name:'file', entries:[entry('Uploaded', {custom:'upload'})]}, settings:{...DEFAULTS, backImage:'back', backImageBleed:1.5}, images:{upload:image, back:image}};
    check('a shared back keeps its measured bleed', (await importPrintDeck(structuredClone(file), false)).cardback.srcBleed === 1.5);
    let refused = false;
    try { await importPrintDeck({...file, deck:{name:'file', entries:[entry('Linked')]}}, false); } catch { refused = true; }
    check('a deck file still needs every image', refused);

    // 100 cards with 40 results each need 4,000 details; the cache keeps 2,500.
    const json = data => new Response(JSON.stringify(data), {headers:{'Content-Type':'application/json'}});
    window.fetch = async (url, opts) => {
      url = String(url);
      if (url.includes('2/editorSearch/')) {
        const results = {};
        for (const q of JSON.parse(opts.body).queries) (results[q.query] ??= {})[q.cardType] = Array.from({length:40}, (_, i) => `${q.query.replaceAll(' ', '_')}-${i}`);
        return json({results});
      }
      if (url.includes('2/cards/')) return json({results:Object.fromEntries(JSON.parse(opts.body).cardIdentifiers.map(id => [id, {identifier:id, name:id.split('-')[0].replaceAll('_', ' '), dpi:800, extension:'png', sourceName:'Fixture'}]))});
      return /\/mpc\//.test(url) ? json({results:{}}) : realFetch(url, opts);
    };
    mpcSources = {}; mpcBaseP = null; mpcDetails.clear();
    const letters = i => String.fromCharCode(97 + i % 26) + String.fromCharCode(97 + Math.floor(i / 26));
    const big = {...project('big', null, 'duplex', MPC_STOCKS[0]), entries:Array.from({length:100}, (_, i) => entry('Fixture ' + letters(i)))};
    S.decks = [big]; S.deckId = big.id;
    const filled = await mpcAutofill({auto:true});
    check(`automatic art covers a large deck (${filled.picked} of ${filled.total})`, filled.total === 100 && filled.picked === 100 && !filled.missed.length);
    await mpcCards(['fixture_new-1']);
    check('the art detail cache shrinks back', mpcDetails.size <= 2500);
    return fails.length ? {failed:fails} : true;
  } catch (err) { return {failed:[...fails, String(err?.stack || err)]}; }
  finally {
    window.fetch = realFetch; mpcBaseP = realBase; mpcSources = realSources; mpcDetails.clear(); clearTimeout(mpcSaveTimer);
    Object.assign(S, original); renderAll = realRender; drawPreview = realDraw; closeModal(true); hideToast(); save(); renderAll();
  }
})();
