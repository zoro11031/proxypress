// Probe for tools/console-check.js --probe. Runs inside the page.
//
// Moving between signed-out decks and an account must not mix the two, and must
// not drop artwork or Quick print cards that exist only in this browser.
(async () => {
  const fails = [], check = (name, ok) => { if (!ok) fails.push(name); };
  const wait = async fn => { for (let i = 0; i < 150; i++) { if (await fn()) return true; await sleep(40); } return false; };
  const project = (id, name, face = {name}) => ({id, name, updated:1, entries:[{uid:uid(), qty:1, name, faces:[face], tokens:[]}], printSettings:cleanSettings(DEFAULTS), orderSettings:cleanOrderSettings(MPC_DEFAULTS)});
  const names = async key => ((await store.get('kv', key)) || []).map(d => d.name).join();
  const realRequest = accountRequest, realFetch = window.fetch, realConfirm = window.confirm;
  const serverNames = async () => (await realRequest('/account/state')).data.state?.decks.map(d => d.name).join();
  const settle = async () => { save(true); await saveQueue; await sleep(20); };
  const image = async color => {
    const c = document.createElement('canvas'); c.width = 60; c.height = 84;
    const x = c.getContext('2d'); x.fillStyle = color; x.fillRect(0, 0, 60, 84);
    return storeImage(await new Promise(r => c.toBlob(r)));
  };
  const hasImage = async key => !!(await store.get('images', key))?.size;
  const signedOut = () => {
    clearTimeout(accountSyncTimer);
    Object.assign(ACC, {user:null, expiredUserId:null, revision:0, dirty:false, syncStatus:'idle'});
    protectedGuestImageKeys.clear(); S.decks = []; S.presets = []; S.tempDeck = null; S.deckId = TEMP_DECK_ID; deck();
  };
  const register = async () => {
    const username = 'switch_' + Math.random().toString(36).slice(2, 9);
    const made = await accountRequest('/account/register', {username, password:'strongpass123', remember:true});
    ACC.user = made.data.user; ACC.revision = made.data.revision || 0; await refreshProtectedGuestImageKeys();
    return username;
  };
  const submitLogin = username => {
    openAuthModal('login');
    $('#acctUser').value = username; $('#acctPass').value = 'strongpass123';
    $('#acctLoginForm').dispatchEvent(new Event('submit', {bubbles:true, cancelable:true}));
  };
  try {
    S.welcomed = true; closeAllModals(); window.confirm = () => true;

    // Art added in Quick print, saved to an account deck, then opened signed out.
    signedOut(); await register();
    const mine = await image('#a33');
    S.decks = [project('mine', 'Mine', {name:'Mine', custom:mine})]; S.tempDeck = null; S.deckId = 'mine';
    await settle(); signedOut();
    const stray = await image('#111');
    await load(); await wait(async () => !await hasImage(stray));
    check('a signed-out start keeps art of a stored account deck', await hasImage(mine));
    check('and still removes art nothing uses', !await hasImage(stray));

    const back = await image('#33a');
    S.presets = [{id:'p', name:'Preset', settings:cleanSettings({...DEFAULTS, backs:true, backImage:back})}]; await settle();
    await load(); await sleep(200);
    check('a start keeps the card back of a preset', await hasImage(back));

    // The password is accepted, but the account's decks cannot be loaded.
    signedOut(); const username = await register();
    S.decks = [project('account', 'Account')]; S.tempDeck = null; S.deckId = 'account';
    await settle(); await syncAccountNow(); await signOutAccount();
    S.decks = [project('guest', 'Guest')]; activateDeck('guest'); await settle();
    for (const [label, answer] of [['fails', {ok:false, status:503, data:{message:'Busy'}}], ['is refused', {ok:false, status:401, data:{}}]]) {
      accountRequest = async (path, body, type) => path === '/account/state' && !body ? answer : realRequest(path, body, type);
      submitLogin(username);
      check(`a sign-in whose load ${label} says so`, await wait(() => $('#acctLoginErr')?.textContent));
      accountRequest = realRequest; closeAllModals();
      S.decks[0].name = `Guest ${label}`; await settle(); await syncAccountNow();
      check(`and leaves both workspaces alone when it ${label}`, accountStoreId() == null && await names('decks') === `Guest ${label}` && await serverNames() === 'Account');
    }

    // Artwork found in the background saves the signed-out deck during a sign-in.
    accountRequest = async (path, body, type) => {
      if (path === '/account/state' && !body) { S.decks[0].name = 'Guest art found'; save(); await sleep(400); save(true); await saveQueue; }
      return realRequest(path, body, type);
    };
    submitLogin(username); await wait(() => S.decks[0]?.name === 'Account' && !$('#acctLoginForm'));
    accountRequest = realRequest; closeAllModals(); await settle(); await syncAccountNow();
    check('a save during sign-in does not reach the account', S.decks.map(d => d.name).join() === 'Account' && await serverNames() === 'Account');

    check('and is kept with the signed-out decks', await names('decks') === 'Guest art found');

    // An image that fails to download is still the account's.
    const art = await image('#3a3');
    S.decks = [project('account', 'Account', {name:'Account', custom:art})]; S.deckId = 'account'; await settle(); await syncAccountNow();
    await store.del('images', art);
    window.fetch = async (url, options) => String(url).includes('/account/images/') ? new Response('', {status:503}) : realFetch(url, options);
    await pullAccountFromServer({reload:true, openSavedDeck:true});
    window.fetch = realFetch;
    S.decks[0].name = 'Edited'; await settle();
    check('an edit syncs while an image is missing', await syncAccountNow() && await serverNames() === 'Edited' && !await hasImage(art));
    await pullAccountFromServer({reload:true, openSavedDeck:true});
    check('and the image downloads later', await hasImage(art));

    // Quick print is not synced, so signing out would discard the only copy.
    let asked = ''; window.confirm = message => { asked = message; return false; };
    S.tempDeck = {...project(TEMP_DECK_ID, 'Quick print'), temp:true}; S.tempDeck.entries[0].qty = 3;
    await settle(); await syncAccountNow(); await signOutAccount();
    check('sign-out asks before discarding Quick print cards', /\b3 cards\b/.test(asked) && !!ACC.user && S.tempDeck.entries.length === 1);
    asked = ''; S.tempDeck.entries = []; await settle(); await signOutAccount();
    check('and does not ask when there are none', !asked && !ACC.user && S.decks[0]?.name.startsWith('Guest'));
    return fails.length ? {failed:fails} : true;
  } catch (err) { return {failed:[...fails, String(err?.stack || err)]}; }
  finally { accountRequest = realRequest; window.fetch = realFetch; window.confirm = realConfirm; ACC.switching = null; }
})();
