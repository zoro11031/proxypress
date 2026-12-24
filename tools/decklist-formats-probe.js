// Decklist text, spreadsheets and Magic Online files as deck sites export them.
(async()=>{
  const saved=structuredClone(S), oldSf=sf, oldAuto=mpcAutofill;
  const failed=[], eq=(label,got,want)=>{if(JSON.stringify(got)!==JSON.stringify(want))failed.push(`${label}: got ${JSON.stringify(got)} want ${JSON.stringify(want)}`);};
  const rows=text=>parseList(text).map(r=>[r.qty,r.name,r.set||'',r.cn||''].join('|'));
  try {
    closeModal(true);
    // Headings and deck names are not cards.
    eq('Arena About block',rows("About\nName My Deck\n\nCommander\n1 Atraxa, Praetors' Voice (2XM) 190\n\nDeck\n1 Sol Ring (C21) 263"),["1|Atraxa, Praetors' Voice|2xm|190",'1|Sol Ring|c21|263']);
    eq('a card called Name outside About is kept',rows('1 Name Sticker Goblin'),['1|Name Sticker Goblin||']);
    eq('counted headings',rows('Creature (20)\n4 Llanowar Elves\nCard draw (12)\n1 Opt\nTokens\n1 Treasure'),['4|Llanowar Elves||','1|Opt||','1|Treasure||']);
    eq('sections',parseList('Creature (20)\n4 Llanowar Elves\nTokens\n1 Treasure').map(r=>r.section),['Creature','Tokens']);
    eq('uncounted list keeps names in brackets',rows('B.F.M. (Big Furry Monster)\nCircle of Protection: Red'),['1|B.F.M. (Big Furry Monster)||','1|Circle of Protection: Red||']);
    // Printings.
    eq('collector numbers',rows('1 A (PLST) MRD-238†\n1 B (ARN) 2†\n1 C (SLD) 1494★\n1 D (P30A) 12p'),['1|A|plst|MRD-238†','1|B|arn|2†','1|C|sld|1494★','1|D|p30a|12p']);
    eq('foil marks',rows('1 A (C21) 263 *F*\n1 A (C21) 263 F\n1 A [C21] (F)\n1 A (C21) *f-etch*'),['1|A|c21|263','1|A|c21|263','1|A|c21|','1|A|c21|']);
    eq('set first',rows('4 [M10] Lightning Bolt\nSB: 2 [ICE] Pyroblast\n1 [M10#146] Lightning Bolt # !Commander'),['4|Lightning Bolt|m10|','2|Pyroblast|ice|','1|Lightning Bolt|m10|146']);
    eq('MTGGoldfish',rows('4 Forest <254> [THB]\n1 Forest <borderless> [ZNR] (F)'),['4|Forest|thb|254','1|Forest|znr|']);
    eq('Archidekt',rows('1x Sol Ring (c21) 263 *F* [Ramp] ^Have,#37d67a^\n1x Opt (xln) 65 [Maybeboard{noDeck}{noPrice}]'),['1|Sol Ring|c21|263']);
    eq('Moxfield tags',rows('1 Sol Ring (C21) 263 *F* #ramp #!mana'),['1|Sol Ring|c21|263']);
    // Names and counts.
    eq('split cards',rows('1 Fire/Ice\n1 Wear / Tear\n1 Commit /// Memory\n1 Fire // Ice (MH2) 290'),['1|Fire // Ice||','1|Wear // Tear||','1|Commit // Memory||','1|Fire // Ice|mh2|290']);
    eq('counts',rows('- 1 Opt\n• 2 Opt\n3× Opt\nOpt x4\n0 Opt\n+2 Mace'),['1|Opt||','2|Opt||','3|Opt||','4|Opt||','1|+2 Mace||']);
    eq('curly apostrophe',rows('1 Urza’s Saga'),["1|Urza's Saga||"]);
    // Spreadsheets.
    eq('Deckbox',deckTextFrom('Count,Tradelist Count,Name,Edition,Edition Code,Card Number\n1,0,"Boseiju, Who Endures",Kamigawa: Neon Dynasty,NEO,266\n0,1,Sol Ring,Commander 2021,C21,263'),'1 Boseiju, Who Endures (NEO) 266');
    eq('TCGplayer',deckTextFrom('Quantity,Name,Simple Name,Set,Card Number,Set Code\n1,Sol Ring (Extended Art),Sol Ring,Commander 2021,001,C21'),'1 Sol Ring (C21) 1');
    eq('set names only',deckTextFrom('Quantity,Name,Edition\n2,Sol Ring,Commander 2021'),'2 Sol Ring');
    eq('semicolons and sep line',deckTextFrom('sep=;\nName;Quantity;Set code\nSol Ring;2;C21'),'2 Sol Ring (C21)');
    eq('line break in a field',deckTextFrom('Name,Notes,Quantity\nSol Ring,"one\ntwo",2\nOpt,,1'),'2 Sol Ring\n1 Opt');
    eq('stray quote costs one row',deckTextFrom('Quantity,Name\n1,"Sol Ring\n2,Opt\n3,Duress').includes('3 Duress'),true);
    eq('nothing to add',deckTextFrom('Count,Name\n0,Sol Ring'),'');
    eq('plain list is untouched',deckTextFrom('1 Atraxa, Praetors\' Voice\n1 Sol Ring'),'1 Atraxa, Praetors\' Voice\n1 Sol Ring');
    eq('Magic Online file',deckTextFrom('<?xml version="1.0" encoding="utf-8"?>\n<Deck>\n<NetDeckID>0</NetDeckID>\n<Cards CatID="1" Quantity="4" Sideboard="false" Name="Fire/Ice" />\n<Cards CatID="2" Quantity="2" Sideboard="true" Name="Jace &amp; Co" />\n</Deck>'),'4 Fire/Ice\nSideboard\n2 Jace & Co');
    // Matching what Scryfall returns.
    const px='data:image/gif;base64,R0lGODlhAQABAAAAACw=';
    let n=0;const card=(name,extra={})=>({id:`probe-${++n}`,name,set:'tst',collector_number:String(n),layout:'normal',type_line:'Creature',color_identity:[],image_uris:{png:px,normal:px},...extra});
    const elf=card('Probe Elf'),token=card('Probe Elf',{layout:'token',set:'ttst'}),vault=card("Lim-Dûl's Probe"),vial=card('Aether Probe'),reskin=card('Zilortha Probe',{flavor_name:'Godzilla Probe'});
    let calls=0;sf=async()=>{calls++;return {data:[token,elf,vault,vial,reskin]};};
    cacheCard(elf);cacheCard(token);
    const names=async text=>(await resolveDeckImport(text));
    let result=await names("1 Probe Elf\n1 Lim-Dul's Probe\n1 Æther Probe");
    eq('accents and ligatures match',result.unresolved.length,0);
    eq('a token does not replace the card',result.resolved.map(e=>e.kind),['CARD','CARD','CARD']);
    result=await names('Tokens\n1 Probe Elf');eq('a Tokens section gets the token',result.resolved[0]?.kind,'TOKEN');
    result=await names(`1 Godzilla Probe (TST) ${reskin.collector_number}`);
    eq('flavor name keeps its printing',[result.resolved.length,result.fallbacks.length],[1,0]);
    result=await names('1 Probe Elf\n1 No Such Probe');eq('an unknown card is reported',result.unresolved.map(r=>r.name),['No Such Probe']);
    // A spreadsheet dropped or pasted into the box goes through the same conversion.
    const d={id:uid(),name:'Formats',entries:[]};S.welcomed=true;S.decks=[d];S.deckId=d.id;renderAll();
    mpcAutofill=async()=>({});sf=async()=>({data:[elf]});
    $('#listIn').value='Count,Name\n3,Probe Elf';await importList($('#listIn').value,false);
    eq('pasted spreadsheet imports',d.entries.map(e=>[e.name,e.qty]),[['Probe Elf',3]]);
    return failed.length?{failed}:true;
  } finally {
    closeModal(true);sf=oldSf;mpcAutofill=oldAuto;
    for(const c of [...cardCache.values()])if(/^probe-/.test(c.id)){cardCache.delete(c.id);cardBySetCn.delete(`${c.set}|${c.collector_number}`);for(const [k,v] of cardByName)if(v===c)cardByName.delete(k);}
    Object.assign(S,saved);save();renderAll();
  }
})();
