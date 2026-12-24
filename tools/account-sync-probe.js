// Probe for tools/console-check.js --probe. Runs inside the page.
//
// Account edits that have not reached the server must survive a reload, an
// expired session and a failed sign-out, and must never replace the decks this
// browser keeps for signed-out use.
(async () => {
  const fails = [], check = (name, ok) => { if (!ok) fails.push(name); };
  const wait = async fn => { for (let i = 0; i < 150; i++) { if (await fn()) return true; await sleep(40); } return false; };
  const project = (id, name) => ({id, name, updated:1, entries:[{uid:uid(), qty:1, name, faces:[{name}], tokens:[]}], printSettings:cleanSettings(DEFAULTS), orderSettings:cleanOrderSettings(MPC_DEFAULTS)});
  const names = async key => ((await store.get('kv', key)) || []).map(d => d.name).join();
  const serverNames = async () => (await accountRequest('/account/state')).data.state?.decks.map(d => d.name).join();
  const realRequest = accountRequest, realConfirm = window.confirm;
  const settle = async () => { save(true); await saveQueue; await sleep(20); };
  // Saved in this browser, but the page closed before the sync ran.
  const editWithoutSync = async name => { S.decks[0].name = name; await settle(); clearTimeout(accountSyncTimer); };
  const reopen = async () => {
    Object.assign(ACC, {user:null, revision:0, dirty:false, syncStatus:'idle'}); S.decks = [];
    const boot = await initAccount(); await load({reloadOnly:true, openSavedDeck:boot.openSavedDeck});
  };
  const login = async name => {
    openAuthModal('login');
    $('#acctUser').value = name; $('#acctPass').value = 'strongpass123';
    $('#acctLoginForm').dispatchEvent(new Event('submit', {bubbles:true, cancelable:true}));
    return wait(() => ACC.user && !$('#acctLoginForm'));
  };
  try {
    S.welcomed = true; closeAllModals();
    S.decks = [project('guest-deck', 'Guest')]; activateDeck('guest-deck'); await settle();
    const username = 'sync_' + Math.random().toString(36).slice(2, 9);
    const made = await accountRequest('/account/register', {username, password:'strongpass123', remember:true});
    ACC.user = made.data.user; ACC.revision = made.data.revision || 0; await refreshProtectedGuestImageKeys();
    S.decks = [project('account-deck', 'One')]; activateDeck('account-deck'); await settle(); await syncAccountNow();
    const id = ACC.user.id, saved = `acct:${id}:decks`;
    check('a finished sync is recorded', (await store.get('kv', `acct:${id}:sync`))?.dirty === false && !ACC.dirty);

    await editWithoutSync('Two'); await reopen();
    check('an unsynced edit survives a reload', S.decks[0]?.name === 'Two' && ACC.dirty);
    check('and then syncs', await syncAccountNow() && await serverNames() === 'Two' && !ACC.dirty);
    await reopen();
    check('a synced account loads from the server', S.decks[0]?.name === 'Two' && !ACC.dirty);

    // Another device saves while this one holds an unsynced edit.
    await editWithoutSync('Mine');
    const theirs = (await accountRequest('/account/state')).data; theirs.state.decks[0].name = 'Theirs';
    await accountRequest('/account/state', {state:theirs.state, baseRevision:theirs.revision});
    await reopen();
    let sent = null;
    accountRequest = async (path, body, type) => path === '/account/state' && body ? (sent = body, {ok:false, status:409, data:{message:'Conflict'}}) : realRequest(path, body, type);
    await syncAccountNow();
    accountRequest = realRequest;
    check('a newer account copy is reported as a conflict', S.decks[0].name === 'Mine' && ACC.syncStatus === 'conflict' && sent?.baseRevision === theirs.revision && !sent.force);
    check('the other device is not overwritten', await serverNames() === 'Theirs');

    // Sign-out while that conflict stands.
    accountRequest = async (path, body, type) => path === '/account/state' && body ? {ok:false, status:409, data:{message:'Conflict'}} : realRequest(path, body, type);
    let asked = 0; window.confirm = () => { asked++; return false; };
    ACC.dirty = true; await signOutAccount();
    check('sign-out asks before discarding unsynced edits', asked === 1 && ACC.user?.id === id && await names(saved) === 'Mine');
    accountRequest = realRequest;
    await pullAccountFromServer({reload:true, openSavedDeck:true});

    // The session ends while decks are open.
    handleAccountSessionExpired();
    S.decks[0].name = 'After expiry'; await settle();
    check('an expired session leaves the signed-out decks alone', await names('decks') === 'Guest');
    check('later edits stay with the account copy', await names(saved) === 'After expiry');
    check('signing back in keeps those edits', await login(username) && S.decks[0]?.name === 'After expiry');
    check('and syncs them', await wait(async () => ACC.syncStatus === 'synced' && await serverNames() === 'After expiry'));
    closeAllModals();
    // Signing out while the last edit is still being written to this browser.
    let uploaded = '';
    accountRequest = (path, body, type) => { if (path === '/account/state' && body) uploaded = body.state.decks[0].name; return realRequest(path, body, type); };
    S.decks[0].name = 'Still saving'; save(true);
    await signOutAccount();
    accountRequest = realRequest;
    check('sign-out waits for a save in progress and syncs it', uploaded === 'Still saving');
    check('a clean sign-out returns to the signed-out decks', !ACC.user && asked === 1 && S.decks.map(d => d.name).join() === 'Guest');
    check('and removes the account copy', await store.get('kv', saved) === undefined && await store.get('kv', `acct:${id}:sync`) === undefined);
    return fails.length ? {failed:fails} : true;
  } catch (err) { return {failed:[...fails, String(err?.stack || err)]}; }
  finally { accountRequest = realRequest; window.confirm = realConfirm; }
})();
