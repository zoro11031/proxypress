// Probe for tools/console-check.js --probe. Runs inside the page.
//
// One print setup per account: every deck and Quick print use it, it saves as
// it changes, and Silhouette / hand cut each keep their own sheet and alignment.
(async () => {
  const original=structuredClone(S);const fails=[];const check=(name,value)=>{if(!value)fails.push(name);};
  const flush=async()=>{await sleep(400);await saveQueue;};
  const pick=id=>{$('#deckSel').value=id;$('#deckSel').dispatchEvent(new Event('change'));};
  try {
    await flush();
    // An account from before the setup: the numbers on screen and the profile in use become it.
    const legacySettings=cleanSettings({...DEFAULTS,pageSize:'letter',orientation:'landscape',brightness:107,offsetX:1.25,offsetY:0.5});
    const vanilla={id:'vanilla',name:'Vanilla',printer:'mf753',settings:{'letter/landscape':{...legacySettings,backOffsetX:-2.61,byDuplex:{'manual/long':{backOffsetX:-2.61,backOffsetY:-1.26}}}}};
    const legacy=[{id:'legacy-a',name:'Legacy A',entries:[],updated:2},{id:'legacy-b',name:'Legacy B',entries:[],updated:1,printSettings:cleanSettings({...DEFAULTS,pageSize:'a4',offsetX:9,brightness:50})}];
    await store.commit([['decks',legacy],['ui',{deckId:'legacy-a',settings:legacySettings,calibrationProfiles:[vanilla],calibrationProfileId:'vanilla',printer:'mf753',mpc:MPC_DEFAULTS,welcomed:true}]]);
    await load();renderAll();
    check('an old account gets a setup',S.setup?.v===1&&S.setup.cut==='hand');
    check('the numbers on screen are kept',S.settings.offsetX===1.25&&S.settings.offsetY===0.5&&S.settings.brightness===107);
    check('the profile in use carries into both sides',calSlotFor(setupProfile('silhouette'),{...legacySettings,duplexMethod:'manual',duplexFlip:'long'},{fallbackDuplex:true}).set?.backOffsetX===-2.61);
    check('old profiles are kept',S.calibrationProfiles.some(p=>p.id==='vanilla'));
    check('the active profile is the setup',activeProfile()?.id==='setup-hand');

    // The same setup in every deck: an old deck's stale copy does not win.
    pick('legacy-b');
    check('a deck with an old copy uses the setup',S.settings.offsetX===1.25&&S.settings.pageSize==='letter'&&S.settings.brightness===107);
    S.settings.pageSize='a4';[S.settings.pageW,S.settings.pageH]=PAGE_SIZES.a4;S.settings.brightness=119;save();
    pick('legacy-a');
    check('a change in one deck shows in the others',S.settings.pageSize==='a4'&&S.settings.brightness===119);
    openTempWorkspace();
    check('Quick print uses the same setup',S.settings.pageSize==='a4'&&S.settings.brightness===119);
    S.settings.backs=true;save();pick('legacy-a');
    check('card backs stay with the deck',S.settings.backs===false);

    // An alignment edit survives a sheet change and a reload.
    S.settings.pageSize='letter';[S.settings.pageW,S.settings.pageH]=PAGE_SIZES.letter;resolveAppliedCalibration();
    S.settings.offsetX=1.75;noteCalibration('front','manual');
    S.settings.pageSize='a4';[S.settings.pageW,S.settings.pageH]=PAGE_SIZES.a4;resolveAppliedCalibration();
    S.settings.pageSize='letter';[S.settings.pageW,S.settings.pageH]=PAGE_SIZES.letter;resolveAppliedCalibration();
    check('an edit comes back after a sheet change',S.settings.offsetX===1.75);
    save();await flush();await load();renderAll();
    check('reload keeps the setup',S.settings.offsetX===1.75&&S.settings.brightness===119&&S.setup.cut==='hand');

    // Each cut method keeps its own sheet and alignment.
    switchCut('silhouette');
    check('Silhouette starts from its own layout',S.settings.silhouette===true);
    S.settings.offsetY=0.7;noteCalibration('front','manual');
    const silPaper=S.settings.pageSize,silTemplate=S.settings.scmTemplate;
    switchCut('hand');
    check('hand cut comes back as it was',S.settings.silhouette===false&&S.settings.pageSize==='letter'&&S.settings.offsetX===1.75);
    switchCut('silhouette');
    check('Silhouette comes back as it was',S.settings.silhouette===true&&S.settings.pageSize===silPaper&&S.settings.scmTemplate===silTemplate&&S.settings.offsetY===0.7);
    switchCut('hand');

    // Sync and backups keep the nested alignment sets.
    const synced=cleanSetup(JSON.parse(JSON.stringify(buildAccountStatePayload({}).setup)));
    check('sync keeps per-sheet alignment',calSlots(synced.sides.hand.cal)['letter/landscape']?.offsetX===1.75);
    check('sync keeps per-duplex back alignment',Object.values(calSlots(synced.sides.silhouette.cal)).some(slot=>slot.byDuplex&&Object.values(slot.byDuplex).some(d=>d.backOffsetX===-2.61)));
    check('a broken setup is refused',cleanSetup({v:1,sides:'x'})===null&&cleanSetup(null)===null);

    const c=document.createElement('canvas');c.width=63;c.height=88;
    const art=await storeImage(await new Promise(r=>c.toBlob(r)));
    deck().entries=[{uid:uid(),name:'Local',qty:1,faces:[{name:'Front',custom:art}]}];
    const pack=await makePrintDeck();
    check('compact package has one layout source',!('printSettings' in pack.deck)&&!('orderSettings' in pack.deck)&&!!pack.settings);
    const cleaned=cleanDeck({...deck(),printSettings:{...S.settings,brightness:99999}});
    check('backup setup passes normal settings validation',cleaned.printSettings.brightness<=150);
    return fails.length?{failed:fails}:true;
  } finally {Object.assign(S,original);save();renderAll();}
})();
