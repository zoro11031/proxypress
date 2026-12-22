// Preview shortcuts preserve paper presets, calibration and keyboard actions.
(async () => {
  const original=JSON.parse(JSON.stringify(S)), oldPicker=openMpcPicker, oldRecommendations=cardRecommendations;
  const hadPreviewFocus=document.body.classList.contains('preview-focus');
  const fails=[], keys=[], eq=(name,got,want)=>{if(got!==want)fails.push(`${name}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`);};
  try {
    if(typeof syncPreviewControls!=='function')return {failed:['Preview shortcuts are missing']};
    closeModal(true);cardRecommendations=async()=>[];S.mode='print';applyMode();
    const chooseOrientation = async orientation => {
      $(`[data-orientation="${orientation}"]`).click();
      $('#askConfirmCancel')?.click();
      await Promise.resolve();
      syncPreviewControls();
    };
    for(const printer of ['et2800','mf753']) for(const cameo of [false,true]) {
      S.printer=printer;S.settings={...DEFAULTS,...(cameo ? {...cameoPaperLayout('portrait'), silhouette:true, scmCustomChosen:true, scmTemplate:'custom', guides:'none'} : {}),
        scaleX:99.5,offsetX:1.2,backOffsetX:2.25};renderAll();
      for(const paper of ['letter','a4']) for(const orientation of ['portrait','landscape']) {
        $('#quickPaper').value=paper;$('#quickPaper').dispatchEvent(new Event('change',{bubbles:true}));
        await chooseOrientation(orientation);
        const label=`${printer}/${cameo?'cameo':'rotary'}/${paper}/${orientation}`, L=layout();
        eq(label+' paper',S.settings.pageSize,paper);eq(label+' orientation',S.settings.orientation,orientation);
        eq(label+' capacity',L.per,orientation==='portrait'?9:8);eq(label+' fits',L.fits,true);
        if(cameo)eq(label+' marks clear',regConflict(L),false);
        eq(label+' scale preserved',S.settings.scaleX,99.5);eq(label+' calibration preserved',S.settings.offsetX,1.2);eq(label+' back alignment preserved',S.settings.backOffsetX,2.25);
        eq(label+' selected control',$(`[data-orientation="${orientation}"]`).getAttribute('aria-pressed'),'true');
      }
    }
    S.settings={...DEFAULTS,...scmSettings({...DEFAULTS,pageSize:'letter'},'standard'),pageSize:'letter'};
    renderAll();
    await chooseOrientation('portrait');
    // Portrait is what the sheet becomes: the borderless template is laid out that way.
    eq('portrait under Card Maker gives a portrait sheet', S.settings.orientation, 'portrait');
    eq('on the borderless template, nine upright cards', `${S.settings.scmTemplate} ${layout().per} ${layout().rot}`, 'borderless 9 0');
    eq('standard Card Maker registration marks clear', regConflict(layout()), false);

    S.settings={...DEFAULTS,pageSize:'custom',pageW:240,pageH:320,orientation:'portrait'};renderAll();syncPreviewControls();
    eq('custom paper remains available',$('#quickPaper').value,'custom');
    await chooseOrientation('landscape');eq('custom orientation keeps width',S.settings.pageW,240);eq('custom orientation keeps height',S.settings.pageH,320);
    const canvas=document.createElement('canvas');canvas.width=63;canvas.height=88;canvas.getContext('2d').fillRect(0,0,63,88);
    const key=await storeImage(await new Promise(r=>canvas.toBlob(r)));keys.push(key);
    const d={id:uid(),name:'Studio <deck> & art',entries:[{uid:uid(),name:'Keyboard card',qty:9,faces:[{name:'Keyboard card',custom:key}],tokens:[]}],updated:Date.now()};
    S.decks.push(d);S.deckId=d.id;S.settings={...DEFAULTS,pageSize:'letter',orientation:'portrait',bleed:0.75,cardRotation:'upright'};renderAll();switchTab('cards');await drawPreview();
    const before=JSON.stringify(S.settings), stage=$('#stage');
    setPreviewFocus(true);eq('focus hides sidebar',getComputedStyle($('main>aside')).display,'none');eq('focus keeps settings',JSON.stringify(S.settings),before);
    await drawPreview();eq('page label clears sticky controls',$('.pg .lbl').getBoundingClientRect().top>=$('.stage-controls').getBoundingClientRect().bottom,true);
    eq('focus button can restore sidebar',$('#toggleSidebar').getAttribute('aria-label'),'Show card list');
    const available=stage.clientHeight-$('.stage-controls').offsetHeight-56;
    eq('fit keeps portrait page within available height',layout().H*S.zoom<=available+1,true);
    eq('fit keeps portrait page within available width',layout().W*S.zoom<=stage.clientWidth-56,true);
    showPreflight();
    eq('export checks show above the sheet', !$('#preflight').hidden && !$('#overlay').classList.contains('on'), true);
    eq('export keeps the proof view', document.body.classList.contains('preview-focus'), true);
    closeModal(true);
    $('#toggleSidebar').click();
    eq('sidebar can be restored after review', getComputedStyle($('main>aside')).display !== 'none', true);
    switchTab('cards');let picks=0;openMpcPicker=async()=>{picks++;};
    const changeArt=$('#cardList [data-act="row-art"]');
    eq('change art is a native keyboard button',changeArt instanceof HTMLButtonElement && changeArt.tabIndex === 0,true);
    changeArt.click();eq('row action opens artwork picker once',picks,1);
  } catch(err){fails.push(err.stack || err.message);}
  finally {
    closeModal(true);setPreviewFocus(hadPreviewFocus);
    openMpcPicker=oldPicker;cardRecommendations=oldRecommendations;Object.assign(S,original);
    for(const key of keys)await removeImageIfUnused(key);
    applyMode();renderAll();
  }
  return fails.length?{failed:fails}:true;
})();
