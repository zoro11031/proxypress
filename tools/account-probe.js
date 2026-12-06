// End-to-end browser verification for accounts, remember-me, cloud sync of
// decks + printing/alignment settings, and stored-deck migration.
(async () => {
  const fails = [];
  const check = (name, ok) => { if (!ok) fails.push(name); };
  const wait = (fn, ms = 6000) => new Promise(resolve => {
    const end = Date.now() + ms;
    (function step() {
      if (fn()) return resolve(true);
      if (Date.now() >= end) return resolve(false);
      setTimeout(step, 40);
    })();
  });

  try {
    S.welcomed = true;
    closeAllModals();

    // 1. Header account button visible & no horizontal overflow
    check('account button visible on server', ACC.available && !$('#btnAccount').hidden);
    check('no horizontal document overflow', document.documentElement.scrollWidth <= innerWidth);

    // 2. Seed a locally stored guest deck (with custom art) + alignment/print settings + calibration profile + preset
    const c = document.createElement('canvas'); c.width = 63; c.height = 88;
    const ctx = c.getContext('2d'); ctx.fillStyle = '#335577'; ctx.fillRect(0, 0, 63, 88);
    const artBlob = await new Promise(r => c.toBlob(r, 'image/png'));
    const localArtKey = 'img-local-' + uid();
    await store.set('images', localArtKey, artBlob);

    const localDeckId = 'local-deck-' + uid();
    const localDeck = {
      id: localDeckId,
      name: 'Stored Commander Deck',
      updated: Date.now(),
      entries: [{uid: uid(), name: 'Arcane Signet', qty: 2, faces: [{name: 'Arcane Signet', custom: localArtKey}]}],
      printSettings: cleanSettings({...DEFAULTS, pageSize: 'a4', offsetX: 1.2, offsetY: -0.6, backOffsetX: 0.85, backOffsetY: -0.45, backScaleX: 100.4, backRotate: 0.2}),
      orderSettings: {...MPC_DEFAULTS},
    };
    S.decks = [localDeck];
    S.calibrationProfiles = [{id: 'cal-local-1', name: 'Home Duplex A4', printer: 'et2800', settings: {offsetX: 1.2, offsetY: -0.6, backOffsetX: 0.85, backOffsetY: -0.45}}];
    S.calibrationProfileId = 'cal-local-1';
    S.presets = [{id: 'preset-local-1', name: 'My A4 Layout', settings: cleanSettings({...DEFAULTS, pageSize: 'a4', margin: 5})}];
    S.foilColorDefaults = {brightness: 102, midtones: 118, shadows: 25, saturation: 145, contrast: 118, foilTint: 10};
    activateDeck(localDeckId, localDeck.printSettings);
    save(true);
    await saveQueue;

    // 3. Open Account modal, switch to Create account, register with Remember me checked
    const username = 'player_' + Math.random().toString(36).slice(2, 8);
    $('#btnAccount').click();
    check('auth modal opens', !!$('#acctTabReg'));
    $('#acctTabReg').click();
    $('#acctRegUser').value = username;
    $('#acctRegPass').value = 'strongpass123';
    $('#acctRegPass2').value = 'strongpass123';
    $('#acctRegRemember').checked = true;
    $('#acctRegForm').dispatchEvent(new Event('submit', {bubbles: true, cancelable: true}));

    // 4. Migration modal should open automatically after registration!
    check('migration modal opens automatically for stored decks', await wait(() => !!$('#migConfirm')));
    check('stored deck listed and pre-selected', !!$(`[data-mig-deck="${localDeckId}"]:checked`));
    check('print & alignment settings option pre-selected', !!$('#migIncludeSettings')?.checked);

    // Run migration (keeping local browser copy intact)
    $('#migConfirm').click();
    check('migration completes and closes modal', await wait(() => !$('#overlay').classList.contains('on') && ACC.syncStatus === 'synced'));
    check('migrated deck active in account', S.decks.some(d => d.id === localDeckId && d.name === 'Stored Commander Deck'));
    check('migrated alignment settings applied', S.settings.pageSize === 'a4' && Math.abs(S.settings.backOffsetX - 0.85) < 1e-6 && Math.abs(S.settings.offsetX - 1.2) < 1e-6);
    check('migrated calibration profile preserved', S.calibrationProfiles.some(p => p.name === 'Home Duplex A4'));
    check('migrated preset preserved', S.presets.some(p => p.name === 'My A4 Layout'));
    check('migrated foil defaults preserved', S.foilColorDefaults?.midtones === 118);
    check('remember me persisted on session', ACC.remember === true && recallUi('account.lastUser') === username);

    // 5. Verify server received migrated state + custom artwork
    const st1 = await accountRequest('/account/state');
    check('server stored migrated deck and alignment settings', st1.ok && st1.data.state?.decks?.length === 1 && Math.abs(st1.data.state.settings.backOffsetX - 0.85) < 1e-6);
    const migratedArtKey = S.decks[0].entries[0].faces[0].custom;
    check('migrated custom art got independent local key and synced hash', migratedArtKey !== localArtKey && !!st1.data.state.images[migratedArtKey]);

    // 6. Edit alignment setting while signed in -> auto-syncs to server
    S.settings.backOffsetY = -1.35;
    save(true);
    await saveQueue;
    check('alignment edit auto-syncs to server', await wait(() => ACC.revision >= 2 && ACC.syncStatus === 'synced'));
    const st2 = await accountRequest('/account/state');
    check('server has updated alignment offset', st2.ok && Math.abs(st2.data.state.settings.backOffsetY - (-1.35)) < 1e-6);

    // 7. Sign out -> private account cache cleared, guest data still intact
    const signedInUid = ACC.user.id;
    await signOutAccount();
    check('signed out cleanly', !ACC.user && $('#btnAccountLabel').textContent === 'Sign in');
    check('private account IndexedDB cache removed on sign-out', (await store.get('kv', `acct:${signedInUid}:decks`)) === undefined);
    check('guest local deck still intact after sign-out', S.decks.some(d => d.id === localDeckId));

    // 8. Sign back in with Remember me UNCHECKED -> loads server decks & alignment settings
    $('#btnAccount').click();
    check('remembered username pre-filled in login form', $('#acctUser').value === username);
    $('#acctPass').value = 'strongpass123';
    $('#acctRemember').checked = false;
    $('#acctLoginForm').dispatchEvent(new Event('submit', {bubbles: true, cancelable: true}));
    check('sign in restores account session', await wait(() => !!ACC.user && !$('#overlay').classList.contains('on')));
    check('remember me false on session-only login', ACC.remember === false && recallUi('account.lastUser') === null);
    check('server alignment edit restored on sign-in', Math.abs(S.settings.backOffsetY - (-1.35)) < 1e-6);
    check('custom artwork restored in IndexedDB', !!(await store.get('images', S.decks[0].entries[0].faces[0].custom)));

    // 9. Open Account -> Import stored decks -> verifies already-imported deck is marked and unchecked
    $('#btnAccount').click();
    check('account management modal opens', await wait(() => !!$('#acctOpenMigrate')));
    $('#acctOpenMigrate').click();
    check('manual migration modal opens', await wait(() => !!$('#migDeckList')));
    const rowCb = $(`[data-mig-deck="${localDeckId}"]`);
    check('already-migrated deck is unchecked by default', !!rowCb && !rowCb.checked);
    closeAllModals();

    // 10. Clean up by signing out
    await signOutAccount();
    check('no horizontal document overflow at end', document.documentElement.scrollWidth <= innerWidth);

    return fails.length ? {failed: fails} : true;
  } catch (err) {
    return {failed: [...fails, 'Exception: ' + (err?.stack || err?.message || String(err))]};
  }
})();
