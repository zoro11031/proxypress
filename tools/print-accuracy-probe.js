// What reaches the paper: the auto grid, the artwork's trim edge on every card
// size, and the white base PDF lining up with the fronts it goes under.
(async () => {
  const failed = [], original = {decks:S.decks, deckId:S.deckId, settings:S.settings, mode:S.mode}, oldDoc = newDoc, scope = $('#exportScope').value, oldFetch = window.fetch;
  const images = [];
  const check = (name, ok, detail = '') => { if (!ok) failed.push(detail ? `${name}: ${detail}` : name); };
  try {
    // Cards that fill the space exactly must not lose a row to floating point.
    const poker = layout({...DEFAULTS, cardPreset:'poker', cardW:63.5, cardH:88.9, bleed:0, gap:0, margin:6.35, cardRotation:'upright'});
    check('poker cards fill Letter 3x3 at a 6.35 mm margin', poker.cols === 3 && poker.rows === 3, `${poker.cols}x${poker.rows}`);
    const tight = layout({...DEFAULTS, cardPreset:'poker', cardW:63.5, cardH:88.9, bleed:0, gap:0, margin:6.36, cardRotation:'upright'});
    check('a margin 0.01 mm too wide still drops the row', tight.rows === 2, `${tight.cols}x${tight.rows}`);

    // Blue bleed around a red card: the red has to start and end on the trim.
    const art = async (w, h, bleed) => {
      const sc = 10, c = document.createElement('canvas'), g = c.getContext('2d');
      c.width = Math.round((w + 2*bleed)*sc); c.height = Math.round((h + 2*bleed)*sc);
      g.fillStyle = '#0000ff'; g.fillRect(0, 0, c.width, c.height);
      g.fillStyle = '#ff0000'; g.fillRect(bleed*sc, bleed*sc, w*sc, h*sc);
      const key = await storeImage(await new Promise(r => c.toBlob(r))); images.push(key);
      return {name:'Trim test', custom:key, srcBleed:bleed};
    };
    const mtg = await art(63, 88, MPC_BLEED), dpi = 300, mm = 25.4/dpi;
    const trimError = async (face, s) => {
      const cv = await renderFace(face, dpi, true, 0, s), copy = document.createElement('canvas'), B = cardBleed(s);
      copy.width = cv.width; copy.height = cv.height;
      const g = copy.getContext('2d', {willReadFrequently:true}); g.drawImage(cv, 0, 0);
      const red = (d, i) => d[i*4] > 128 && d[i*4+2] < 128;
      const edges = (d, n) => { let a = n >> 1, b = a; while (a > 0 && red(d, a-1)) a--; while (b < n-1 && red(d, b+1)) b++; return [a*mm, (b+1)*mm]; };
      const [l, r] = edges(g.getImageData(0, cv.height >> 1, cv.width, 1).data, cv.width);
      const [t, b] = edges(g.getImageData(cv.width >> 1, 0, 1, cv.height).data, cv.height);
      return Math.max(Math.abs(l - B.x), Math.abs(r - B.x - s.cardW), Math.abs(t - B.y), Math.abs(b - B.y - s.cardH));
    };
    for (const [cardPreset, [cardW, cardH]] of Object.entries(CARD_SIZES)) {
      const s = {...DEFAULTS, cardPreset, cardW, cardH}, err = await trimError(mtg, s);
      check(`MTG artwork is trimmed at its edge on ${cardPreset}`, err < 0.2, `${err.toFixed(2)} mm off`);
    }
    for (const cardPreset of ['mini', 'tarot', 'jumbo', 'business']) {
      const [cardW, cardH] = CARD_SIZES[cardPreset], err = await trimError(await art(cardW, cardH, MPC_BLEED), {...DEFAULTS, cardPreset, cardW, cardH});
      check(`artwork made for ${cardPreset} keeps its own bleed`, err < 0.2, `${err.toFixed(2)} mm off`);
    }

    // The picker outlines the trim the PDF will use, for both kinds of artwork.
    // The picker searches for art as it opens; keep that off the network.
    window.fetch = async () => new Response('{}', {status:200, headers:{'Content-Type':'application/json'}});
    S.mode = 'print'; applyMode();
    const [mw, mh] = CARD_SIZES.mini;
    for (const [name, face, bw] of [['artwork made for mini', await art(mw, mh, MPC_BLEED), MPC_BLEED], ['MTG artwork on mini', mtg, MPC_BLEED * mw / 63]]) {
      const e = {uid:uid(), qty:1, name, faces:[face], tokens:[]}, pick = {id:uid(), name, entries:[e], updated:Date.now()};
      S.decks = [pick]; S.deckId = pick.id; S.settings = {...DEFAULTS, cardPreset:'mini', cardW:mw, cardH:mh}; renderAll();
      openMpcPicker({e, i:0});
      const want = bw / (mw + 2*bw) * 100, side = () => parseFloat($('#cmpCurrentCrop .card-trim-overlay')?.style.inset.split(' ')[1]);
      for (let t = 0; t < 100 && !(Math.abs(side() - want) < 0.02 && $('#cmpCurrentImg')?.naturalWidth); t++) await sleep(20);
      check(`picker outlines the trim of ${name}`, Math.abs(side() - want) < 0.02, `${side()}% want ${want.toFixed(2)}%`);
      closeModal(true);
    }
    await sleep(300); window.fetch = oldFetch;

    // The white base goes under the fronts, so both PDFs place every card alike.
    const placed = [];
    newDoc = (...args) => {
      const doc = oldDoc(...args), add = doc.addImage, out = {name:'', cards:[]};
      doc.addImage = function(...a) { out.cards.push(a.slice(2, 6).map(v => +v.toFixed(6)).join()); return add.apply(this, a); };
      doc.save = name => { out.name = name; placed.push(out); };
      return doc;
    };
    S.mode = 'print'; applyMode();
    const d = {id:uid(), name:'White base check', entries:[{uid:uid(), qty:5, name:'Trim test', faces:[mtg], tokens:[]}], updated:Date.now()};
    S.decks = [d]; S.deckId = d.id;
    S.settings = {...DEFAULTS, dpi:300, stock:'foil', whiteBase:'smart', offsetX:0.8, offsetY:-0.4};
    renderAll(); $('#exportScope').value = 'all';
    await exportPDF(true); closeModal(true);
    await exportWhiteBasePDF();
    check('white base PDF downloads', placed.length === 2 && placed[1].name === 'White base check-white-base.pdf', JSON.stringify(placed.map(p => p.name)));
    check('white base covers every front', placed[1]?.cards.length === 5 && placed[1].cards.join('|') === placed[0].cards.join('|'));
  } catch (e) { failed.push(e.stack || e.message); }
  finally {
    newDoc = oldDoc; window.fetch = oldFetch; closeModal(true); Object.assign(S, original); $('#exportScope').value = scope;
    for (const key of images) await removeImageIfUnused(key);
    applyMode(); renderAll();
  }
  return failed.length ? {failed} : true;
})()
