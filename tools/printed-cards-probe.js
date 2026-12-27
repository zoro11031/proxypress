// Printed marks: asking after a download, leaving printed cards off the sheets, and
// what new artwork, a new decklist, orders, copies and restores do to the marks.
// Runs inside the page through tools/console-check.js --probe.
(async () => {
  const saved = {decks:S.decks, deckId:S.deckId, settings:S.settings, mode:S.mode, activeSheet:S.activeSheet, exportSheet:S.exportSheet, showBacks:S.showBacks, setup:structuredClone(S.setup)};
  const fails = [], eq = (name, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) fails.push(`${name}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`); };
  const Real = window.jspdf.jsPDF, outputs = [], keys = [], autofill = mpcAutofill;
  window.jspdf = {...window.jspdf, jsPDF:function (...args) { const doc = new Real(...args); doc.save = name => outputs.push({name, pages:doc.internal.pages.length - 1}); return doc; }};
  mpcAutofill = async () => ({total:0, picked:0, local:0, missed:[]});
  try {
    S.welcomed = true; closeModal(true);
    const art = async color => {
      const c = document.createElement('canvas'); c.width = 1000; c.height = 1400;
      const x = c.getContext('2d'); x.fillStyle = color; x.fillRect(0, 0, 1000, 1400);
      const key = await storeImage(await new Promise(r => c.toBlob(r))); keys.push(key); return key;
    };
    const [red, blue, green] = [await art('#a33'), await art('#33a'), await art('#3a3')];
    const card = (id, name, qty, ...faces) => ({uid:id, name, qty, scryId:`printing-${id}`, set:'tst', cn:'1', kind:'CARD', tokens:[], faces:faces.map((custom, i) => ({name:i ? `${name} back` : name, custom}))});
    const start = entries => {
      const d = {id:uid(), name:'Printed fixture', entries, updated:Date.now(), cardback:null};
      S.decks = [d]; S.deckId = d.id; S.mode = 'print'; S.showBacks = false; S.activeSheet = 0; printedAsk = null;
      S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cols:4, rows:2, dpi:100, silhouette:false});
      $('#exportScope').value = 'all'; $('#exportSides').value = 'both'; applyMode(); setWorkspaceView('proof'); renderAll();
      return d;
    };
    const names = () => buildPrintJob().slots.map(slot => slot.e.name + slot.copy);
    const skipButton = on => $(`#printedSeg [data-skip-printed="${on ? 1 : 0}"]`);
    const visible = el => !!el.getClientRects().length;

    // A download asks, and marks nothing by itself.
    let d = start([card('a', 'Alpha', 6, red), card('b', 'Beta', 4, blue)]);
    eq('no bar before anything is printed', $('#printedBar').hidden, true);
    await exportPDF(true);
    eq('two sheets downloaded', outputs.at(-1), {name:'Printed fixture.pdf', pages:2});
    eq('nothing marked by the download', printedTotals(), {total:10, printed:0});
    eq('asks about the downloaded cards', [visible($('#printedAsk')), $('#printedBarText').textContent], [true, 'Did the 10 downloaded cards print well?']);
    $('#printedAskNo').click();
    eq('dismissed', $('#printedBar').hidden, true);

    // One sheet of two: only its copies are marked.
    S.activeSheet = 0; await exportOneSheet();
    $('#printedAskYes').click();
    eq('one sheet marks its own copies', d.entries.map(printedCopies), [6, 2]);
    delete d.entries[0].printed; syncPrintedBar();
    eq('an answered question stays answered', $('#printedAsk').hidden, true);
    setCopiesPrinted(d.entries[0], [0, 1, 2, 3, 4, 5], true); renderAll();
    eq('row tags', $$('#cardList .printed-tag').map(tag => [tag.title, visible(tag)]), [['Printed', visible($('#cardList'))], ['2 of 4 printed', visible($('#cardList'))]]);
    eq('sheets still hold every card', names().length, 10);
    $('#toastAction').click();
    eq('undo clears the marks', printedTotals().printed, 0);
    S.activeSheet = 0; await exportOneSheet(); $('#printedAskYes').click();

    // Leaving printed cards out repacks the sheets.
    skipButton(true).click(); await drawPreview();
    eq('only the rest is laid out', names(), ['Beta2', 'Beta3']);
    eq('the preview shows the same cards', $$('#pages img[data-copy]').map(im => im.dataset.uid + im.dataset.copy), ['b2', 'b3']);
    eq('switch label', skipButton(true).textContent, 'Not printed (2)');
    await exportPDF(true);
    eq('the PDF holds only the rest', outputs.at(-1), {name:'Printed fixture-not-printed.pdf', pages:1});
    eq('asks about those cards only', $('#printedBarText').textContent, 'Did the 2 downloaded cards print well?');
    $('#printedAskYes').click(); await drawPreview();
    eq('nothing left', [names().length, !!$('#printedShowAll'), $('#btnExport').disabled], [0, true, true]);

    // Orders are never thinned out.
    S.mode = 'order'; applyMode();
    eq('order keeps every card', [buildSlots().length, buildMpcOrder(true).slot], [10, 10]);
    S.mode = 'print'; applyMode(); renderAll();

    // Sheets can be marked in any order: copies on two sheets are each counted once.
    d = start([card('a', 'Alpha', 6, red), card('b', 'Beta', 4, blue)]);
    S.activeSheet = 1; await exportOneSheet(); $('#printedAskYes').click();
    eq('the second sheet marks its own copies', d.entries.map(e => [...markedCopies(e)]), [[], [2, 3]]);
    setSkipPrinted(true);
    eq('the first sheet is what is left', names(), ['Alpha0', 'Alpha1', 'Alpha2', 'Alpha3', 'Alpha4', 'Alpha5', 'Beta0', 'Beta1']);
    eq('and what can be selected', deck().entries.flatMap(sheetCopyKeys).slice(6), ['b:0', 'b:1']);
    setSkipPrinted(false);
    eq('stored marks keep which copies', [...markedCopies(cleanDeck(JSON.parse(JSON.stringify(d))).entries[1])], [2, 3]);
    eq('copies that make no sense fall back to the count', [[2, 2], [2], [-1, 3], ['2', 3], 'x'].map(at => [...markedCopies(cleanDeck({entries:[{...d.entries[1], printed:{...d.entries[1].printed, at}}]}).entries[0])]), Array(5).fill([0, 1]));
    d.entries[1].qty = 3; eq('one copy fewer keeps the count', printedCopies(d.entries[1]), 2); d.entries[1].qty = 4;
    openCtx(50, 50, d.entries[1], 0, 0); eq('an unprinted copy before printed ones', $('#ctx [data-c="printed"]').textContent, 'Mark as printed');
    openCtx(50, 50, d.entries[1], 0, 3); eq('a printed copy after unprinted ones', $('#ctx [data-c="printed"]').textContent, 'Mark as not printed'); closeCtx();
    S.activeSheet = 0; await exportOneSheet();
    eq('the first sheet asks about all of its copies', $('#printedBarText').textContent, 'Did the 8 downloaded cards print well?');
    $('#printedAskYes').click();
    eq('both sheets add up', printedTotals(), {total:10, printed:10});

    // Deleting chosen copies removes their marks and leaves the others.
    d = start([card('b', 'Beta', 4, blue)]);
    setCopiesPrinted(d.entries[0], [1, 3], true);
    selectCardCopy('b', 1, 0); await removeSelectedCopiesWithUndo();
    eq('a deleted printed copy takes its mark along', [d.entries[0].qty, [...markedCopies(d.entries[0])]], [3, [2]]);
    $('#toastAction').click();
    eq('undo brings it back', [deck().entries[0].qty, [...markedCopies(deck().entries[0])]], [4, [1, 3]]);
    d = start([card('a', 'Alpha', 6, red), card('b', 'Beta', 4, blue)]);
    $('#btnMarkAllPrinted').click(); setSkipPrinted(true);

    // More copies and new artwork are due; the old artwork brings the mark back.
    d.entries[0].qty = 7;
    eq('an added copy is due', names(), ['Alpha6']);
    d.entries[0].qty = 6;
    // Lowering a quantity does not unprint cards that are already on paper.
    d.entries[0].qty = 2; eq('fewer copies', printedCopies(d.entries[0]), 2); d.entries[0].qty = 6;
    eq('the printed copies are still printed', printedCopies(d.entries[0]), 6);
    await applyArtChoice({e:d.entries[1], deckId:d.id, copies:[{uid:'b', copies:[1]}]}, 0, face => { face.custom = green; });
    eq('one copy with new artwork is due', buildSlots().map(slot => slot.front.custom), [green]);
    eq('the other copies stay printed', printedTotals(), {total:10, printed:9});
    d.entries.find(e => e.faces[0].custom === green).faces[0].custom = blue;
    eq('old artwork is printed again', names().length, 0);

    // Matching one copy to another card splits the row; no part may claim marks it did not have.
    d = start([card('a', 'Alpha', 4, red)]);
    setCopiesPrinted(d.entries[0], [0, 1, 2], true);
    const pixel = document.createElement('canvas').toDataURL(), image = {png:pixel, normal:pixel};
    await applyCardMatch({deckId:d.id, e:d.entries[0], copy:0}, {id:'printing-other', name:'Other', set:'tst', collector_number:'9', layout:'normal', image_uris:image}, false);
    eq('a rematched copy is due, and so is the unprinted one', d.entries.map(e => [e.name, e.qty, printedCopies(e)]), [['Other', 1, 0], ['Alpha', 3, 2]]);

    // The card menu marks one copy, a row or the selection.
    d = start([card('a', 'Alpha', 3, red), card('b', 'Beta', 1, blue)]);
    openCtx(50, 50, d.entries[0], 0, 0); eq('one copy', $('#ctx [data-c="printed"]').textContent, 'Mark as printed');
    $('#ctx [data-c="printed"]').click(); eq('one copy marked', printedCopies(d.entries[0]), 1);
    openCtx(50, 50, d.entries[0], 0); eq('a row', $('#ctx [data-c="printed"]').textContent, 'Mark 3 cards as printed');
    $('#ctx [data-c="printed"]').click(); eq('row marked', printedCopies(d.entries[0]), 3);
    $('#selectAllCards').click(); openCtx(50, 50, d.entries[0], 0, 0);
    $('#ctx [data-c="printed"]').click(); eq('selection marked', printedTotals(), {total:4, printed:4});
    openCtx(50, 50, d.entries[0], 0, 0); eq('unmark', $('#ctx [data-c="printed"]').textContent, 'Mark 4 cards as not printed'); closeCtx();
    selectedCopies.clear(); syncCardSelection();

    // Deleting the selection must not reach printed cards that are off the sheets.
    d = start([card('a', 'Alpha', 3, red), card('b', 'Beta', 2, blue)]);
    $('#selectAllCards').click(); eq('select all takes every card', selectedCopies.size, 5);
    setCopiesPrinted(d.entries[0], [0, 1, 2], true); setSkipPrinted(true);
    eq('printed cards leave the selection with the sheets', [...selectedCopies], ['b:0', 'b:1']);
    selectedCopies.clear(); syncCardSelection(); $('#selectAllCards').click();
    eq('select all takes what is on the sheets', [...selectedCopies], ['b:0', 'b:1']);
    openCtx(50, 50, d.entries[1], 0, 0); $('#ctx [data-c="printed"]').click();
    eq('marking the selection clears it from the sheets', selectedCopies.size, 0);
    d = start([card('a', 'Alpha', 3, red), card('b', 'Beta', 1, blue)]);
    setCopiesPrinted(d.entries[0], [0, 1, 2], true); setCopiesPrinted(d.entries[1], [0], true);

    // Copies of the deck start unprinted; saved data keeps the marks and drops junk.
    d.skipPrinted = true;
    eq('a duplicate starts unprinted', [printedTotals(duplicateSavedDeck(d, false)).printed, printedTotals(d).printed], [0, 4]);
    const shared = await makePrintDeck();
    eq('a shared copy has no marks', [shared.deck.skipPrinted, shared.deck.entries.some(e => e.printed)], [undefined, false]);
    const clean = cleanDeck(JSON.parse(JSON.stringify(d)));
    eq('stored marks survive', [clean.skipPrinted, printedTotals(clean).printed], [true, 4]);
    eq('bad marks are dropped', [{n:-1, art:[]}, {n:'2', art:[]}, {n:2}, 'x'].map(mark => cleanDeck({entries:[{...d.entries[0], printed:mark}]}).entries[0].printed), [undefined, undefined, undefined, undefined]);
    const images = {}; for (const key of [red, blue]) images[key] = await blobToData(await store.get('images', key));
    const restored = await prepareBackupRestore({decks:[JSON.parse(JSON.stringify(d))], images, settings:S.settings});
    keys.push(...restored.decks[0].entries.flatMap(e => e.faces.map(f => f.custom)));
    eq('a restored backup keeps the marks', printedTotals(restored.decks[0]).printed, 4);

    const opened = await importPrintDeck({app:'proxy-press', type:'print-deck', version:1, deck:JSON.parse(JSON.stringify(d)), settings:S.settings, images}, false, {linkedArt:true});
    keys.push(...opened.entries.flatMap(e => e.faces.map(f => f.custom)));
    eq('a deck opened from a backup file keeps the marks', printedTotals(opened).printed, 4);

    // A new decklist keeps printed cards and their artwork.
    d = start([card('a', 'Alpha', 2, red), card('b', 'Beta', 1, blue), card('c', 'Gamma', 1, green)]);
    $('#btnMarkAllPrinted').click();
    const incoming = (id, name, qty) => ({...card(id, name, qty, 'other-art'), uid:uid()});
    const plain = {resolved:[incoming('a', 'Alpha', 3), incoming('z', 'Beta', 1), incoming('n', 'New card', 1)], unresolved:[]};
    const carried = carryPrinted(d.entries, plain);
    eq('kept and new cards', [carried.kept, carried.entries.map(e => [e.name, e.qty, printedCopies(e)])], [3, [['Alpha', 3, 2], ['Beta', 1, 1], ['New card', 1, 0]]]);
    eq('kept artwork', carried.entries.map(e => e.faces[0].custom), [red, blue, 'other-art']);
    const asked = {...plain, rows:[{set:'new', outcome:'Resolved', entry:{scryId:'printing-z'}}]};
    eq('a requested printing is due', carryPrinted(d.entries, asked).entries.map(printedCopies), [2, 0, 0]);
    applyDeckReplacement(d, plain, {keepUndo:true});
    eq('replacing the deck carries the marks', printedTotals(), {total:5, printed:3});
    undoDeckReplacement();
    eq('undo restores the old deck and marks', printedTotals(), {total:4, printed:4});

    // Double-sided: fronts alone do not count, backs finish the card.
    d = start([card('d', 'Double', 2, red, blue)]);
    renderGuideTab(); $('#exportSides').value = 'fronts'; await exportPDF(true);
    eq('fronts alone do not ask', $('#printedBar').hidden, true);
    $('#exportSides').value = 'backs'; await exportPDF(true);
    eq('backs ask', visible($('#printedAsk')), true);
    // Artwork changed after the download is not on the printed sheet.
    d.entries[0].faces[0].custom = green; syncPrintedBar();
    eq('changed artwork is not asked about', $('#printedBar').hidden, true);
    $('#exportSides').value = 'both';

    if (fails.length) return {failed:fails};
    return true;
  } finally {
    mpcAutofill = autofill; window.jspdf = {...window.jspdf, jsPDF:Real}; printedAsk = null; deckUndo = null; closeCtx();
    Object.assign(S, saved); $('#exportScope').value = 'all'; $('#exportSides').value = 'both'; selectedCopies.clear();
    for (const key of keys) await store.del('images', key);
    applyMode(); renderAll(); hideToast();
  }
})();
