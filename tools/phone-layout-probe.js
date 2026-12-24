// Phone preview: messages use the full width, and the sheet keeps the space above the zoom controls.
(async () => {
  const fails = [], check = (name, ok) => { if (!ok) fails.push(name); };
  try {
    for (let i = 0; i < 100 && !deck(); i++) await sleep(50);   // decks may still be loading
    S.welcomed = true; closeModal(true); S.mode = 'print'; applyMode();
    const c = document.createElement('canvas'); c.width = 744; c.height = 1039; c.getContext('2d').fillRect(0, 0, 744, 1039);
    const key = await storeImage(await new Promise(r => c.toBlob(r, 'image/png')));
    deck().entries = [{uid:uid(), name:'Phone fixture', qty:9, faces:[{name:'Phone fixture', custom:key}]}];
    renderAll(); setWorkspaceView('proof'); await sleep(600);
    const box = s => $(s).getBoundingClientRect(), row = box('#previewSheetNav');
    check('sheet, side and guides controls share one row', ['#proofViewSeg', '#btnProofGuides'].every(s => Math.abs(box(s).top + box(s).height / 2 - row.top - row.height / 2) < 6));
    const zoom = box('#previewZoomControls'), bar = box('#mbar');
    check('zoom controls sit above the bottom bar', zoom.height > 0 && zoom.bottom <= bar.top && zoom.right <= innerWidth);
    toast('PDF downloaded for 2 sheets. Print at Actual size (100%).', 9000, {label:'Instructions', fn:() => {}}); await sleep(300);
    const t = box('#toast');
    check('a message uses the phone width', t.left <= 12 && t.right >= innerWidth - 12 && t.right <= innerWidth);
    check('a message leaves the zoom controls usable', t.bottom <= box('#previewZoomControls').top);
    check('a message stays short', t.height <= 90);
    check('its dismiss button is a full touch target', box('#toastClose').width >= 44 && box('#toastClose').height >= 44);
    $('#toastClose').click();
    // The question after a download and a selected card leave the sheet and zoom usable.
    const e = deck().entries[0]; setCopiesPrinted(e, [0], true);
    printedAsk = {deckId:deck().id, items:new Map([[e.uid, {art:JSON.stringify(printedArt(e)), copies:new Set([1, 2])}]])};
    renderAll(); selectCopy(e, 0); await sleep(600);
    check('the question replaces the printed switch', box('#printedAsk').height > 0 && !box('#printedSeg').height);
    check('zoom controls sit above the selected card', box('#previewZoomControls').bottom <= box('#cardSelection').top);
    check('the sheet stays readable', box('#pages .pg').width >= 120);
    selectedCopies.clear(); printedAsk = null; delete e.printed; renderAll(); await sleep(800);
    // A resize while decks are still loading must not throw.
    const decks = S.decks, id = S.deckId, temp = S.tempDeck, errors = [], onError = e => errors.push(e.message);
    addEventListener('error', onError);
    S.decks = []; S.tempDeck = null; S.deckId = null;
    dispatchEvent(new Event('resize')); await sleep(150);
    S.decks = decks; S.deckId = id; S.tempDeck = temp; removeEventListener('error', onError);
    check('resizing before decks load is ignored', !errors.length);
    return fails.length ? {failed:fails} : true;
  } catch (err) { return {failed:[...fails, err.stack || String(err)]}; }
})();
