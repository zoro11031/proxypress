// Regression checks for the desktop relay. No network or Electron install needed.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const {EventEmitter} = require('node:events');

(async () => {
  const requests = [], failures = [];
  let payload = {}, dispatch;
  const testRequire = name => name === 'node:http' ? {createServer(handler) {
    dispatch = handler;
    return {listen(port, host, ready) { ready(); }, address:() => ({port:1234}), on() {}};
  }} : require(name);
  const context = vm.createContext({require:testRequire, module:{exports:{}}, __dirname:path.resolve('electron'), process, Buffer, URL, AbortSignal,
    fetch:async (target, options) => { requests.push({target, options}); return new Response(JSON.stringify(payload)); }});
  vm.runInContext(fs.readFileSync(process.argv[2] || 'electron/main.js', 'utf8'), context);
  const response = () => ({writeHead(status, headers = {}) { this.status = status; this.headers = Object.fromEntries(Object.entries(headers).map(([k,v]) => [k.toLowerCase(), v])); }, end(body) { this.body = body; }});
  const check = async (name, run) => { try { await run(); console.log('PASS ' + name); } catch (err) { failures.push(name + ': ' + err.message); } };
  await context.module.exports.startServer();
  await check('Scryfall query reaches upstream and separates cache entries', async () => {
    for (const name of ['Review Card A', 'Review Card B']) {
      const req = new EventEmitter(), res = response();
      req.method = 'GET'; req.url = '/sf/cards/named?exact=' + encodeURIComponent(name) + '&review=' + Date.now();
      const done = new Promise(resolve => { res.end = resolve; });
      await dispatch(req, res); req.emit('end'); await done;
      assert.equal(new URL(requests.at(-1).target).searchParams.get('exact'), name);
    }
  });
  await check('Deck suggestions use similar cards and shared-deck data on a fixed host', async () => {
    payload={similar:['Mission Briefing'],container:{json_dict:{cardlists:[{tag:'topcommanders',cardviews:[{name:'Not a recommendation'}]},{tag:'highliftcards',cardviews:[{name:'Torrential Gearhulk'}]}]}}};
    const res=response(); await dispatch({method:'GET',url:'/suggest/review-snapcaster-'+Date.now()},res);
    assert.equal(res.status,200); assert.deepEqual(JSON.parse(res.body).cards.map(c=>c.name),['Mission Briefing','Torrential Gearhulk']);
    assert.equal(new URL(requests.at(-1).target).hostname,'json.edhrec.com');
    const count=requests.length, bad=response(); await dispatch({method:'GET',url:'/suggest/https:%2f%2fevil.example'},bad);
    assert.equal(bad.status,404); assert.equal(requests.length,count);
  });
  await check('Archidekt excludes maybeboard and keeps sideboard', async () => {
    payload = {name:'Deck', categories:[{name:'Maybeboard', includedInDeck:false}, {name:'Sideboard', includedInDeck:false}],
      cards:[{quantity:1, categories:['Maybeboard'], card:{oracleCard:{name:'Excluded'}}},
        {quantity:2, categories:['Sideboard'], card:{name:'Sideboard card'}},
        {quantity:1, categories:['Mainboard'], card:{oracleCard:{name:'Main card'}}}]};
    context.res = response();
    await vm.runInContext("handleDeck({}, res, new URL('http://localhost/deck?u=https://archidekt.com/decks/123'))", context);
    const result = JSON.parse(context.res.body);
    assert.equal(result.text, '2 Sideboard card\n1 Main card');
    assert.equal(result.name, 'Deck');
    assert.equal(result.version, 2);
    assert.deepEqual(result.rows.map(row=>row.section), ['Sideboard','Mainboard']);
    assert.equal(result.rows[0].sourceLine, '2 Sideboard card');
  });
  await check('Malformed asset URL is rejected without throwing', () => {
    assert.equal(vm.runInContext("safeAssetPath('/assets/%ZZ')", context), null);
  });
  await check('Desktop server serves studio3 templates, manifest, and local jsPDF', async () => {
    const resMan = response(); await dispatch({method:'GET', url:'/assets/studio3/manifest.json'}, resMan);
    assert.equal(resMan.status, 200);
    const man = JSON.parse(resMan.body);
    assert.ok(man['letter-landscape']?.file);
    const templateFile = man['letter-landscape'].file;
    const resTpl = response(); await dispatch({method:'GET', url:'/assets/studio3/' + templateFile}, resTpl);
    assert.equal(resTpl.status, 200);
    assert.ok(resTpl.body.length > 1000);
    const resPdf = response(); await dispatch({method:'GET', url:'/assets/vendor/jspdf.umd.min.js'}, resPdf);
    assert.equal(resPdf.status, 200);
  });
  await check('Relay rejects unknown paths, methods and oversized requests', async () => {
    const count = requests.length;
    for (const [method, url, status] of [['GET', '/sf/account', 404], ['POST', '/sf/cards/search', 404], ['GET', '/mpc/admin/', 404], ['DELETE', '/sf/cards/named', 405]]) {
      const res = response(); await dispatch({method, url}, res); assert.equal(res.status, status);
    }
    const req = new EventEmitter(), res = response(); req.method = 'POST'; req.url = '/sf/cards/collection';
    await dispatch(req, res); req.emit('data', Buffer.alloc(256 * 1024 + 1)); req.emit('end');
    assert.equal(res.status, 413); assert.equal(requests.length, count);
  });
  await check('Oversized upstream response is rejected', async () => {
    context.upstream = new Response(Buffer.alloc(20 * 1024 * 1024 + 1));
    await assert.rejects(vm.runInContext('readUpstream(upstream)', context), /Response too large/);
  });
  await check('Navigation checks exact origin and never opens file URLs', () => {
    const handlers = {}, opened = [];
    context.win = {webContents:{setWindowOpenHandler(fn) { handlers.open = fn; }, on(name, fn) { handlers[name] = fn; }}};
    context.testShell = {openExternal:target => opened.push(target)};
    vm.runInContext("shell = testShell; configureNavigation(win, 'http://127.0.0.1:8642')", context);
    for (const target of ['https://example.com/127.0.0.1:8642', 'file:///tmp/test', 'http://127.0.0.1:8642/']) {
      let prevented = false; handlers['will-navigate']({preventDefault() { prevented = true; }}, target);
      assert.equal(prevented, !target.startsWith('http://127.0.0.1:8642/'));
    }
    assert.deepEqual(opened, ['https://example.com/127.0.0.1:8642']);
    handlers.open({url:'file:///tmp/test'}); assert.equal(opened.length, 1);
    assert.equal(typeof handlers['will-redirect'], 'function');
  });
  await check('Desktop /cards/collection caches per card and skips already-cached cards', async () => {
    const uniqueA = 'CacheCardA-' + Date.now(), uniqueB = 'CacheCardB-' + Date.now();
    payload = {object:'list', not_found:[], data:[{id:'id-a-' + Date.now(), name:uniqueA, set:'tst', collector_number:'1'}]};
    const postCol = async ids => {
      const req = new EventEmitter(), res = response();
      req.method = 'POST'; req.url = '/sf/cards/collection';
      const done = new Promise(resolve => { res.end = body => { res.body = body; resolve(); }; });
      await dispatch(req, res); req.emit('data', Buffer.from(JSON.stringify({identifiers:ids}))); req.emit('end'); await done;
      return JSON.parse(res.body);
    };
    const r1 = await postCol([{name:uniqueA}]);
    assert.equal(r1.data.length, 1);
    const before = requests.length;
    payload = {object:'list', not_found:[], data:[{id:'id-b-' + Date.now(), name:uniqueB, set:'tst', collector_number:'2'}]};
    const r2 = await postCol([{name:uniqueA}, {name:uniqueB}]);
    assert.equal(r2.data.length, 2);
    assert.equal(requests.length, before + 1);
    const sent = JSON.parse(requests.at(-1).options.body);
    assert.deepEqual(sent.identifiers, [{name:uniqueB}]);
  });
  await check('Desktop /cards/collection separates {name, set} and oracle_id cache keys', async () => {
    const baseName = 'Bolt-' + Date.now();
    const postCol = async (ids, respData) => {
      payload = {object:'list', not_found:[], data:respData};
      const req = new EventEmitter(), res = response();
      req.method = 'POST'; req.url = '/sf/cards/collection';
      const done = new Promise(resolve => { res.end = body => { res.body = body; resolve(); }; });
      await dispatch(req, res); req.emit('data', Buffer.from(JSON.stringify({identifiers:ids}))); req.emit('end'); await done;
      return JSON.parse(res.body);
    };
    const rLea = await postCol([{name:baseName, set:'lea'}], [{id:'id-lea-' + Date.now(), name:baseName, set:'lea', collector_number:'161'}]);
    const rM10 = await postCol([{name:baseName, set:'m10'}], [{id:'id-m10-' + Date.now(), name:baseName, set:'m10', collector_number:'146'}]);
    assert.equal(rLea.data[0].set, 'lea');
    assert.equal(rM10.data[0].set, 'm10');
    const rO1 = await postCol([{oracle_id:'11111111-1111-4111-8111-111111111111'}], [{id:'id-o1-' + Date.now(), oracle_id:'11111111-1111-4111-8111-111111111111', name:'CardOne'}]);
    const rO2 = await postCol([{oracle_id:'22222222-2222-4222-8222-222222222222'}], [{id:'id-o2-' + Date.now(), oracle_id:'22222222-2222-4222-8222-222222222222', name:'CardTwo'}]);
    assert.equal(rO1.data[0].name, 'CardOne');
    assert.equal(rO2.data[0].name, 'CardTwo');
  });
  await check('Desktop server sets security headers, omits cdnjs from CSP, and handles weak ETag 304', async () => {
    const r1 = response(); await dispatch({method:'GET', url:'/'}, r1);
    assert.equal(r1.status, 200);
    assert.equal(r1.headers['x-content-type-options'], 'nosniff');
    assert.equal(r1.headers['x-frame-options'], 'DENY');
    assert.ok(!r1.headers['content-security-policy'].includes('cdnjs.cloudflare.com'));
    assert.ok(r1.headers['etag']);
    const r304 = response(); await dispatch({method:'GET', url:'/', headers:{'if-none-match':'W/' + r1.headers['etag']}}, r304);
    assert.equal(r304.status, 304);
  });
  await check('Desktop server rejects HEAD on upstream relay routes and preserves deck quantity 0', async () => {
    const before = requests.length;
    for (const url of ['/sf/cards/named?exact=Sol+Ring', '/mpc/2/sources/', '/deck?u=https://moxfield.com/decks/abc', '/suggest/sol-ring']) {
      const r = response(); await dispatch({method:'HEAD', url}, r);
      assert.equal(r.status, 405);
    }
    assert.equal(requests.length, before);
    payload = {name:'ZeroQty', mainboard:{a:{quantity:0, card:{name:'Forest', set:'lea', cn:'1'}}}};
    const rDeck = response();
    await dispatch({method:'GET', url:'/deck?u=https://moxfield.com/decks/zero-' + Date.now()}, rDeck);
    assert.equal(rDeck.status, 200);
    assert.equal(JSON.parse(rDeck.body).text, '0 Forest (LEA) 1');
  });
  await check('Desktop symbology filters invalid svg_uri entries', async () => {
    vm.runInContext("memCache.delete('sym:index.json'); try { fs.unlinkSync(cacheKey('sym:index.json')); } catch {}", context);
    payload = {data:[
      {symbol:'{W}', svg_uri:'https://svgs.scryfall.io/card-symbols/W.svg'},
      {symbol:'{BAD}', svg_uri:'https://evil.example/evil.svg'}
    ]};
    const rSym = response(); await dispatch({method:'GET', url:'/sym/index.json'}, rSym);
    assert.equal(rSym.status, 200);
    const map = JSON.parse(rSym.body);
    assert.equal(map['{W}'], '/sym/W.svg');
    assert.equal(map['{BAD}'], undefined);
  });
  if (failures.length) { console.error(failures.join('\n')); process.exitCode = 1; }
})();
