(async () => {
  S.welcomed = true; closeModal(true);
  const fails = [], check = (name, ok) => { if (!ok) fails.push(name); };
  const c = document.createElement('canvas'); c.width = 744; c.height = 1039;
  const paint = color => {
    const x = c.getContext('2d'), g = x.createLinearGradient(0, 0, 744, 1039);
    g.addColorStop(0, color); g.addColorStop(1, '#f2ead0');
    x.fillStyle = g; x.fillRect(0, 0, 744, 1039);
    return new Promise(r => c.toBlob(r, 'image/png'));
  };
  const keys = [];
  for (const color of ['#223344', '#884422', '#336633']) keys.push(await storeImage(await paint(color)));
  deck().entries = Array.from({length:60}, (_, i) => ({uid:'row' + i, name:'Card ' + i, qty:1, faces:[{name:'Card ' + i, custom:keys[i % 3]}]}));
  S.settings = cleanSettings({...DEFAULTS, dpi:300, backs:false});
  renderAll(); await sleep(400); renderAll();

  // Editing one card keeps the other rows, and what is on screen matches the deck.
  const rows = () => $$('#cardList .card'), order = () => rows().map(r => r.dataset.uid).join();
  const inDeck = () => deck().entries.map(e => e.uid).join();
  const before = rows();
  $('[data-act="inc"]', before[4]).click();
  const after = rows();
  check('a quantity change rebuilds only its own row', after.filter((row, i) => row !== before[i]).length === 1 && after[4] !== before[4]);
  check('the changed row shows the new quantity', $('[data-act="qty"]', after[4]).value === '2');
  moveDeckEntry('row0', 10); renderCards();
  check('rows follow the deck order after a move', order() === inDeck());
  deck().entries.splice(3, 2); renderCards();
  check('cards taken out of the deck leave the list', order() === inDeck() && rows().length === 58);
  $('[data-act="qty"]', rows()[1]).value = '9'; renderCards();
  check('an unsaved number does not stay in a kept row', $('[data-act="qty"]', rows()[1]).value === '1');
  const art = deck().entries[5].faces[0], kept = art.custom;
  art.custom = null; refreshArtworkIssues();
  check('a missing image adds its badge', !!$('.missing_art', rows()[5]));
  art.custom = kept; renderCards();
  check('a restored image clears its badge', !$('.missing_art', rows()[5]) && $('.queue-card-issues', rows()[5]).hidden);
  check('the deck total stays last', $('#cardList').lastElementChild.classList.contains('decklist-total'));

  // Workers and the page produce the same JPEG for every card orientation.
  const RealWorker = window.Worker, same = (a, b) => a.length === b.length && a.every((v, i) => v === b[i]);
  const bytes = url => Uint8Array.from(atob(url.split(',')[1]), ch => ch.charCodeAt(0));
  const foil = cleanSettings({...S.settings, ...DEFAULT_FOIL_COLORS, stock:'foil'}), face = {name:'Card', custom:keys[1]};
  for (const [label, s] of [['standard', S.settings], ['foil', foil]]) for (const rot of [0, 90, 180]) for (const shared of [false, true]) {
    const encoder = printFaceEncoder(s), jpeg = await encoder.encode(face, rot, shared, shared);
    encoder.stop();
    const page = bytes((await renderFace(face, s.dpi, true, rot, s, shared, shared)).toDataURL('image/jpeg', s.jpeg / 100));
    const what = `${label} ${shared ? 'shared back' : 'card'} at ${rot} degrees`;
    check(`${what} comes from a worker`, jpeg instanceof Uint8Array);
    check(`${what} matches the page`, jpeg instanceof Uint8Array && same(jpeg, page));
  }

  // White base masks come out of a worker the same as on the page.
  for (const whiteBase of ['smart', 'uniform']) for (const rot of [0, 90]) {
    const s = cleanSettings({...foil, whiteBase, whiteBaseStrength:60});
    const encoder = printFaceEncoder(s, {dpi:200, quality:0.95, whiteMask:true}), jpeg = await encoder.encode(face, rot, false);
    encoder.stop();
    const page = bytes((await renderWhiteMaskFace(face, 200, rot, s)).toDataURL('image/jpeg', 0.95));
    check(`${whiteBase} white base at ${rot} degrees matches the page`, jpeg instanceof Uint8Array && same(jpeg, page));
  }

  // A blocked or failing worker must not lose the export.
  try {
    window.Worker = function () { throw new Error('blocked'); };
    check('export still encodes when workers are blocked', typeof await printFaceEncoder(foil).encode(face, 0, false) === 'string');
    const mask = {...foil, whiteBase:'smart'};
    check('white base still encodes when workers are blocked', await printFaceEncoder(mask, {dpi:200, quality:0.95, whiteMask:true}).encode(face, 0, false)
      === (await renderWhiteMaskFace(face, 200, 0, mask)).toDataURL('image/jpeg', 0.95));
    window.Worker = class {
      constructor() { setTimeout(() => this.onerror({preventDefault() {}}), 5); }
      postMessage() {}
      terminate() {}
    };
    const encoder = printFaceEncoder(foil);
    const cards = await Promise.all(Array.from({length:6}, () => encoder.encode(face, 0, false)));
    check('export still encodes when workers fail to start', cards.every(card => typeof card === 'string'));
  } finally { window.Worker = RealWorker; }
  return fails.length ? {failed:fails} : true;
})();
