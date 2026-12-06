(async () => {
  const commit=store.commit, origDecks=structuredClone(S.decks), origDeckId=S.deckId;
  const pause=()=>new Promise(r=>setTimeout(r,500));
  try {
    const d={id:uid(),name:'Save status fixture',entries:[],updated:Date.now()};
    S.decks.push(d);activateDeck(d.id);renderDeckSel();
    save();await pause();
    if($('#saveStatus').textContent!=='Saved')return {failed:['Durable transaction did not report Saved']};
    store.commit=async()=>{throw new Error('Injected quota failure');};
    save();await pause();
    if(!$('#saveStatus').textContent.startsWith('Save failed'))return {failed:['Storage failure reported as saved']};
    store.commit=commit;save();await pause();
    if($('#saveStatus').textContent!=='Saved')return {failed:['Retry did not recover']};
    const data=await store.get('kv','decks');
    if(JSON.stringify(data)!==JSON.stringify(S.decks))return {failed:['Durable project differs from current project']};
    return true;
  } finally {store.commit=commit;S.decks=origDecks;S.deckId=origDeckId;save(true);renderDeckSel();}
})();
