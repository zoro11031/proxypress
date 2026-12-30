// Run through shares-check.py --browser against a public, password-free link.
(async()=>{
  const failed=[],eq=(name,a,b)=>{if(a!==b)failed.push(`${name}: got ${JSON.stringify(a)} want ${JSON.stringify(b)}`);};
  // With site access, the share link opens in the full app and the account works.
  if(!SHARE_TOKEN){
    const until=async fn=>{for(let i=0;i<150&&!fn();i++)await sleep(40);return !!fn();};
    eq('share link opens in the full app',location.pathname+location.search,'/?share='+OPEN_SHARE_TOKEN);
    eq('account button is available',ACC.available&&!$('#btnAccount').hidden,true);
    eq('share dialog is open',!!$('#serverShareOpen'),true);
    S.settings={...S.settings,pageSize:'a4',offsetX:2,backOffsetX:-1.8};save(true);await saveQueue;
    $('#serverShareSignIn').click();$('#acctTabReg').click();
    $('#acctRegUser').value='share_'+Math.random().toString(36).slice(2,8);
    $('#acctRegPass').value=$('#acctRegPass2').value='strongpass123';
    $('#acctRegForm').dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}));
    eq('account signs in from a share link',await until(()=>ACC.user&&!$('#acctRegForm')),true);
    await sleep(1000);closeAllModals();
    S.settings={...S.settings,pageSize:'a4',offsetX:2,backOffsetX:-1.8};save(true);await saveQueue;
    eq('account settings are saved',await syncAccountNow(),true);
    S.settings={...S.settings,pageSize:'letter',offsetX:0,backOffsetX:0};
    await pullAccountFromServer();
    eq('shared deck is still offered after signing in',$('#sharedDeckBanner').hidden,false);
    $('#sharedDeckBannerSave').click();
    eq('signed-in dialog has no sign-in button',!!$('#serverShareSignIn'),false);
    await $('#serverShareOpen').onclick();
    eq('shared deck opens in the account',deck().entries.reduce((n,e)=>n+e.qty,0),100);
    eq('account print settings apply',[S.settings.pageSize,S.settings.offsetX,S.settings.backOffsetX].join(),'a4,2,-1.8');
    eq('saved deck syncs to the account',await syncAccountNow(),true);
    eq('handled share leaves the address',location.search,'');
    return failed.length?{failed}:true;
  }
  eq('guest can sign in from a share link',!$('#btnAccount').hidden&&!!$('#serverShareSignIn'),true);
  eq('public URL sets capability token',/^[A-Za-z0-9_-]{32}$/.test(SHARE_TOKEN||''),true);
  eq('public URL has no login form',!!$('input[type="password"]'),false);
  eq('opening shared deck asks before importing',!!$('#serverShareOpen'),true);
  eq('saving a local copy is explicit',$('#serverShareOpen')?.textContent,'Save to my decks');
  eq('shared print settings are opt-in',$('#serverShareLayout')?.checked,false);
  const existing=S.decks.map(d=>d.id);
  S.settings={...S.settings,pageSize:'a4',orientation:'landscape',offsetX:2,scaleX:99};S.printer='mf753';
  // Quick print opens the deck without saving it, and Undo restores the cards it replaced.
  openTempWorkspace();
  S.tempDeck.entries.push({uid:uid(),name:'Earlier card',qty:3,faces:[{name:'Earlier card'}],tokens:[]});
  S.settings={...S.settings,pageSize:'a4',orientation:'landscape',offsetX:2,scaleX:99};
  const shared=pendingShareDeck;showSharedDeckModal();
  eq('dialog warns that Quick print cards are replaced',$('#modal .hint').textContent.includes('has 3 cards'),true);
  await $('#serverShareQuick').onclick();
  eq('shared deck opens in Quick print',[isTempDeck(),deck().entries.reduce((n,e)=>n+e.qty,0)].join(),'true,100');
  eq('Quick print does not add a saved deck',S.decks.map(d=>d.id).join(),existing.join());
  eq('Quick print uses my print settings',[S.settings.pageSize,S.settings.orientation,S.settings.offsetX,S.settings.scaleX].join(),'a4,landscape,2,99');
  eq('Quick print stores the artwork',!!(await store.get('images',deck().entries[0].faces[0].custom)),true);
  await saveQueue;save(true);await saveQueue;
  eq('Quick print keeps the deck after a reload',(await store.get('kv',kvKey('quick')))?.entries[0].qty,100);
  $('#toastAction').click();
  eq('Undo restores the earlier Quick print cards',[deck().entries[0].name,S.settings.offsetX].join(),'Earlier card,2');
  pendingShareDeck=shared;showSharedDeckModal();
  if($('#serverShareOpen'))await $('#serverShareOpen').onclick();
  eq('shared 100-card deck opens',deck().entries.reduce((n,e)=>n+e.qty,0),100);
  eq('copied artwork is stored locally',!!(await store.get('images',deck().entries[0].faces[0].custom)),true);
  eq('existing local decks remain',existing.every(id=>S.decks.some(d=>d.id===id)),true);
  eq('saved copy has its own card ids',deck().entries[0].uid!=='test',true);
  eq('saved copy keeps paper size',S.settings.pageSize,'a4');
  eq('saved copy keeps orientation',S.settings.orientation,'landscape');
  eq('saved copy keeps printer',S.printer,'mf753');
  eq('saved copy keeps calibration',S.settings.offsetX,2);
  await sleep(400);
  eq('copy persists in local decks',(await store.get('kv','decks')).some(d=>d.id===S.deckId),true);
  const face=deck().entries[0].faces[0], image=await store.get('images',face.custom);
  const data={app:'proxy-press',type:'print-deck',version:1,deck:deck(),settings:{pageSize:'letter'},images:{[face.custom]:await blobToData(image)}};
  await openPrintDeckFile(new File([JSON.stringify(data)],'shared-deck.json',{type:'application/json'}));
  eq('offline shared settings are also opt-in',$('#printDeckLayout')?.checked,false);
  eq('offline copy action is explicit',$('#printDeckConfirm')?.textContent,'Save to my decks');
  closeModal(true);
  eq('share management unavailable to guests',$('#manageShares').hidden,true);
  eq('guest cannot create share links',$('#shareDeckLink').hidden,true);
  eq('guest server routes stay within shared namespace',serverPath('/assets/manifest.json'),'/share/'+SHARE_TOKEN+'/assets/manifest.json');
  await drawPreview();
  eq('shared deck produces sheets',$$('#pages .pg').length>0,true);
  return failed.length?{failed}:true;
})()
