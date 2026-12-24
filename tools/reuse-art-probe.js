// Artwork chosen in one deck is used for the same card in another: on import, on
// quick add, through Fill missing art and from the deck menu, with Undo.
// Runs inside the page through tools/console-check.js --probe.
(async () => {
  const saved = {decks:S.decks, deckId:S.deckId, settings:S.settings, mode:S.mode, activeSheet:S.activeSheet, setup:structuredClone(S.setup), tempDeck:S.tempDeck};
  const fails = [], eq = (name, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) fails.push(`${name}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`); };
  const keys = [], real = {resolveDeckImport, mpcBase, sf};
  const settled = async () => { for (let i = 0; i < 20; i++) await new Promise(r => setTimeout(r, 0)); };
  try {
    S.welcomed = true; closeModal(true); S.tempDeck = null;
    mpcBase = async () => null; // No art search: whatever gets artwork got it from another deck.
    const art = async color => {
      const c = document.createElement('canvas'); c.width = 500; c.height = 700;
      const x = c.getContext('2d'); x.fillStyle = color; x.fillRect(0, 0, 500, 700);
      const key = await storeImage(await new Promise(r => c.toBlob(r))); keys.push(key); return key;
    };
    const pixel = document.createElement('canvas').toDataURL();
    const [red, blue, green] = [await art('#a33'), await art('#33a'), await art('#3a3')];
    const plain = (name, qty = 1, more = {}) => ({uid:uid(), name, qty, scryId:'print-' + uid(), set:'tst', cn:'1', kind:'CARD', tokens:[], faces:[{name, png:pixel, normal:pixel}], ...more});
    const chosen = (name, custom, more = {}) => ({...plain(name), faces:[{name, png:pixel, normal:pixel, custom, manual:true, srcBleed:3, ...more}]});
    const deckOf = (name, updated, entries) => ({id:uid(), name, entries, updated, cardback:null});
    const start = (...decks) => {
      S.decks = decks; S.deckId = decks[0].id; S.mode = 'print'; S.activeSheet = 0;
      S.settings = cleanSettings({...DEFAULTS, pageSize:'letter', orientation:'landscape', cols:4, rows:2, dpi:100, silhouette:false});
      applyMode(); renderAll(); return decks[0];
    };
    const arts = d => d.entries.map(e => [e.name, ...e.faces.map(f => f.custom || f.drive || null)]);
    const bring = (...entries) => { resolveDeckImport = async () => ({resolved:entries, unresolved:[], fallbacks:[], rows:[]}); };

    // Import: the deck changed last wins, automatic picks and other cards are not passed on.
    const older = deckOf('Older', 1000, [chosen('Sol Ring', green), chosen('Counterspell', blue)]);
    const newer = deckOf('Newer', 2000, [chosen('Sol Ring', red), {...chosen('Island', blue), faces:[{name:'Island', custom:blue, auto:true}]}]);
    let d = start(deckOf('Target', 3000, []), older, newer);
    bring(plain('Sol Ring'), plain('Counterspell', 2), plain('Island'), plain('Forest'));
    await importList('cards', false); await settled();
    eq('import takes chosen art', arts(d), [['Sol Ring', red], ['Counterspell', blue], ['Island', null], ['Forest', null]]);
    eq('the message counts the copies', $('#toast').textContent.includes('Used your art from other decks for 3 cards.'), true);
    eq('the copy keeps how the image is trimmed', d.entries[0].faces[0].srcBleed, 3);
    eq('the copy is an automatic pick', [d.entries[0].faces[0].auto, d.entries[0].faces[0].manual], [true, undefined]);
    eq('so it is not passed on again', chosenDeckArt(older).get('counterspell'), undefined);
    eq('saving keeps it', cleanDeck(JSON.parse(JSON.stringify(d))).entries[0].faces[0].custom, red);
    $('#toastAction').click(); await settled();
    eq('undo removes the cards', d.entries.length, 0);
    eq('and leaves the image for the other deck', !!(await store.get('images', red)), true);

    // Replacing the deck.
    d.entries = [plain('Forest')];
    applyDeckReplacement(d, {resolved:[plain('Sol Ring')], unresolved:[]}, {keepUndo:true}); await settled();
    eq('replacement takes chosen art', arts(d), [['Sol Ring', red]]);
    undoDeckReplacement();
    eq('undo replacement', arts(d), [['Forest', null]]);

    // Quick add.
    sf = async () => ({id:'print-quick', name:'Counterspell', set:'tst', collector_number:'2', layout:'normal', image_uris:{png:pixel, normal:pixel}});
    d.entries = [];
    await quickAddSingleCard('Counterspell'); await settled();
    eq('quick add takes chosen art', arts(d), [['Counterspell', blue]]);
    eq('quick add says so', $('#toast').textContent.includes('Used your art from other decks for 1 card.'), true);

    // Fill missing art covers what is already in the deck.
    d.entries = [plain('Sol Ring')];
    const filled = await mpcAutofill();
    eq('fill missing art', [filled.total, filled.picked, arts(d)], [1, 1, [['Sol Ring', red]]]);

    // Tokens share names, so only the same printing counts.
    const token = (scryId, custom) => ({...(custom ? chosen('Soldier', custom) : plain('Soldier')), kind:'TOKEN', scryId});
    older.entries.push(token('soldier-one', green));
    d.entries = [token('soldier-two'), token('soldier-one')];
    await mpcAutofill({auto:true});
    eq('tokens match by printing', arts(d), [['Soldier', null], ['Soldier', green]]);

    // Deck menu: replaces automatic picks, keeps artwork chosen here and printed cards.
    const auto = name => ({...plain(name), faces:[{name, png:pixel, normal:pixel, drive:'automatic-pick-1', mpcDpi:800, auto:true}]});
    const printed = auto('Sol Ring'); setCopiesPrinted(printed, [0], true);
    d.entries = [auto('Sol Ring'), chosen('Counterspell', green), printed, auto('Forest')];
    renderAll();
    const open = async () => { $('#deckMenu').open = true; await new Promise(r => setTimeout(r, 50)); };
    await open();
    eq('menu item', [$('#btnReuseArt').hidden, $('#btnReuseArt').textContent], [false, 'Use art from other decks (1)']);
    const box = $('#deckMenu .menu-list').getBoundingClientRect();
    eq('the menu fits the screen', [box.left >= 0, box.right <= innerWidth], [true, true]);
    const before = JSON.stringify(d.entries);
    $('#btnReuseArt').click();
    eq('only the automatic pick changed', arts(d), [['Sol Ring', red], ['Counterspell', green], ['Sol Ring', 'automatic-pick-1'], ['Forest', 'automatic-pick-1']]);
    eq('nothing of the old pick is left', [d.entries[0].faces[0].drive, d.entries[0].faces[0].mpcDpi], [undefined, undefined]);
    await open(); eq('nothing left to offer', $('#btnReuseArt').hidden, true); $('#deckMenu').open = false;
    $('#toastAction').click();
    eq('undo restores the picks', JSON.stringify(d.entries), before);
    eq('the other decks are untouched', [arts(older)[0], arts(newer)[0]], [['Sol Ring', green], ['Sol Ring', red]]);

    // The replaced image is cleaned up once Undo is gone, but not after signing in or out,
    // when the decks that use it are not the ones loaded.
    const replaceImage = async () => {
      const old = await art('#777'); let cleanup;
      d = start(deckOf('Target', 3000, [{...plain('Sol Ring'), faces:[{name:'Sol Ring', custom:old, auto:true}]}]), older, newer);
      const later = window.setTimeout;
      window.setTimeout = (fn, ms, ...args) => ms === 10000 ? (cleanup = fn, 0) : later(fn, ms, ...args);
      try { reuseArtWithUndo(); } finally { window.setTimeout = later; }
      return {old, cleanup};
    };
    let {old, cleanup} = await replaceImage();
    const account = {...ACC};
    ACC.user = {id:'someone-else'}; ACC.suppressSync = true;
    try { cleanup(); await settled(); } finally { Object.assign(ACC, account); }
    eq('an image of the workspace that was left stays', !!(await store.get('images', old)), true);
    ({old, cleanup} = await replaceImage());
    cleanup(); await new Promise(r => setTimeout(r, 200));
    eq('an unused replaced image is removed', !!(await store.get('images', old)), false);

    if (fails.length) return {failed:fails};
    return true;
  } finally {
    ({resolveDeckImport, mpcBase, sf} = real); deckUndo = null; $('#deckMenu').open = false;
    Object.assign(S, saved); selectedCopies.clear();
    for (const key of keys) await store.del('images', key);
    applyMode(); renderAll(); hideToast(); closeModal(true);
  }
})();
