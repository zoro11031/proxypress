#!/usr/bin/env node
// Browser regression set. Each run must prove its own harness listeners.
//
//   node tools/overhaul-check.js [out-dir] [--full] [--jobs N] [--only name,...]
//
// The core tier runs on every push: the workspace, the order path, saving and the
// export snapshots. --full adds the export geometry, double-sided maths and
// feature checks, which change rarely and are run before a release.
// Probes that need a live server (instance-art, shared-view) run separately
// (for example via console-check.js or shares-check.py --browser);
// orientation-offset is a measurement tool read by offset-frames.py. Neither belongs here.
const {spawn,execFileSync}=require('node:child_process');
const fs=require('node:fs'),path=require('node:path'),os=require('node:os');
const argv=process.argv.slice(2), flag=name=>argv.includes(name), value=name=>{const i=argv.indexOf(name);return i<0?null:argv[i+1];};
const positional=argv.filter((arg,i)=>!arg.startsWith('--')&&!['--jobs','--only'].includes(argv[i-1]));
const destination=path.resolve(positional[0]||'out/overhaul-review/checks');fs.mkdirSync(destination,{recursive:true});
const core=[
  ['calibration-status','calibration-status-probe.js'],
  ['settings-panel','settings-panel-probe.js',1024,768],
  ['settings-panel-phone','settings-panel-probe.js',390,844],
  ['settings-panel-zoom','settings-panel-probe.js',720,450,['--scale','2']],
  ['order-gallery','order-gallery-probe.js',1440,900],
  ['order-gallery-phone','order-gallery-probe.js',390,844],
  ['followup','followup-correctness-probe.js'],
  ['navigation','navigation-probe.js',1440,900],
  ['phone','navigation-probe.js',390,844],
  // A real mouse click on a settings section where the card list and settings take turns.
  ['pointer-1024','navigation-probe.js',1024,768,['--pointer-selector','#btnCutModeCameo','--pointer-assert','document.querySelector("#btnCutModeCameo").getAttribute("aria-checked")==="true" && !!document.querySelector("#stage").getClientRects().length']],
  ['narrow-dialog','narrow-dialog-probe.js',320,740],
  ['phone-layout','phone-layout-probe.js',390,844],
  ['settings','settings-probe.js'],
  ['save-status','save-status-probe.js'],
  ['snapshot','job-snapshot-probe.js'],
  ['readiness','art-readiness-probe.js'],
  ['imports','staged-import-probe.js'],
  ['decklist-formats','decklist-formats-probe.js'],
  ['order-intake','order-intake-probe.js'],
  ['project-settings','project-settings-probe.js'],
  ['backup-merge','backup-merge-probe.js'],
  ['deck-data','deck-data-probe.js'],
  ['account-sync','account-sync-probe.js'],
  ['workspace-switch','workspace-switch-probe.js'],
  ['calibration','calibration-provenance-probe.js'],
  ['registration','occupied-registration-probe.js'],
  ['copy-selection','selection-probe.js'],
  ['face-routing','face-routing-probe.js'],
  ['commander-phone','commander-workflow-probe.js',390,844],
  ['order-snapshot','order-snapshot-probe.js'],
  ['sheet-exports','sheet-export-probe.js'],
  ['printed-cards','printed-cards-probe.js'],
  ['printed-cards-phone','printed-cards-probe.js',390,844],
  ['reuse-art','reuse-art-probe.js'],
  ['reuse-art-phone','reuse-art-probe.js',390,844],
  ['print-accuracy','print-accuracy-probe.js'],
  ['custom-page','custom-page-probe.js'],
  ['cut-exports','cut-sheet-export-probe.js'],
  ['foil-isolation','foil-export-isolation-probe.js'],
  ['actionable-warnings','actionable-warnings-probe.js'],
  ['quick-print','quick-print-probe.js'],
  ['color-calibration','color-calibration-probe.js'],
  ['cube','cube-performance-probe.js'],
  ['large-deck','large-deck-probe.js'],
  ['workspace-flow','workspace-flow-probe.js'],
  ['workspace-flow-phone','workspace-flow-probe.js',390,844]
];
const full=[
  ['workflow','workflow-probe.js'],
  ['dxf','dxf-probe.js'],
  ['studio3','studio3-probe.js'],
  ['regmark','regmark-probe.js'],
  ['regtest-pdf','regtest-pdf-probe.js'],
  ['squareness','squareness-probe.js'],
  ['guides','guides-probe.js'],
  ['duplex','duplex-probe.js'],
  ['duplex-audit','duplex-audit-probe.js'],
  ['duplex-card','duplex-card-probe.js'],
  ['duplex-roundtrip','duplex-roundtrip-probe.js'],
  ['duplex-scan','duplex-scan-probe.js'],
  ['duplex-fit-sweep','duplex-fit-sweep-probe.js'],
  ['duplex-scm-offset','duplex-scm-offset-probe.js'],
  ['calprofile','calprofile-probe.js'],
  ['orientation-calibration','studio-probe.js'],
  ['card-reorder','card-reorder-probe.js'],
  ['deck-replace','deck-replace-probe.js'],
  ['custom-card-png','custom-card-png-probe.js'],
  ['token','token-probe.js'],
  ['quality','quality-probe.js'],
  ['foil-cardback','foil-cardback-saturation-probe.js']
];
let checks=flag('--full')?[...core,...full]:core;
if(value('--only')){const only=new Set(value('--only').split(','));checks=[...core,...full].filter(([name])=>only.has(name));}
const jobs=Math.max(1,Number(value('--jobs'))||Math.min(4,os.cpus().length));
let builtServerBin=null;
const cleanupServerBin=()=>{if(!builtServerBin)return;const target=builtServerBin;builtServerBin=null;try{fs.rmSync(target,{force:true});}catch{}};
process.on('exit',cleanupServerBin);
for(const sig of ['SIGINT','SIGTERM'])process.on(sig,()=>{cleanupServerBin();process.exit(sig==='SIGINT'?130:143);});
const run=(check,childEnv,retried=false)=>new Promise((resolve,reject)=>{
  const [name,probe,width=1440,height=900,extra=[]]=check;
  const args=['tools/console-check.js','--offline-fixtures','--probe','tools/'+probe,'--width',String(width),'--height',String(height),'--deadline','150','--artifacts',path.join(destination,name+'.json'),...extra];
  const started=Date.now();let output='';
  const child=spawn(process.execPath,args,{stdio:['ignore','pipe','pipe'],env:childEnv});
  child.stdout.on('data',b=>output+=b);child.stderr.on('data',b=>output+=b);child.on('error',reject);
  child.on('close',code=>{
    const pass=code===0&&output.includes('app loaded: yes')&&output.includes('probe: true')&&output.includes('PASS - page clean');
    // A run that never got going (the browser or server too slow to start on a
    // loaded CI machine) has no verdict. Try it once more; real failures are not retried.
    if(!pass&&!retried&&code===2&&!output.includes('app loaded: yes')){console.log(`RETRY ${name} - no verdict: ${(output.match(/INCONCLUSIVE[^\n]*/)||['exit 2'])[0]}`);return resolve(run(check,childEnv,true));}
    fs.writeFileSync(path.join(destination,name+'.log'),output);
    console.log((pass?'PASS ':'FAIL ')+name+` (${((Date.now()-started)/1000).toFixed(0)}s)`);if(!pass)process.stdout.write(output);
    resolve({name,command:[process.execPath,...args],code,pass,elapsedMs:Date.now()-started});
  });
});
(async()=>{
  const started=Date.now(),queue=[...checks],results=[];
  let childEnv=process.env;
  if(!(process.env.PROXYPRESS_SERVER_CMD||'').trim()&&queue.length){
    const binExt=process.platform==='win32'?'.exe':'';
    builtServerBin=path.join(os.tmpdir(),`proxypress-server-overhaul-${process.pid}${binExt}`);
    execFileSync(process.env.GO_BIN||'go',['build','-o',builtServerBin,'./cmd/proxypress-server'],{stdio:'inherit'});
    childEnv={...process.env,PROXYPRESS_SERVER_CMD:builtServerBin};
  }
  try{
    // console-check picks free ports per run, so runs can share the machine.
    await Promise.all(Array.from({length:Math.min(jobs,queue.length)},async()=>{while(queue.length)results.push(await run(queue.shift(),childEnv));}));
  }finally{cleanupServerBin();}
  fs.writeFileSync(path.join(destination,'results.json'),JSON.stringify(results,null,2));
  const failed=results.filter(result=>!result.pass);
  console.log(`${results.length-failed.length}/${results.length} passed in ${((Date.now()-started)/1000).toFixed(0)}s with ${jobs} at a time${failed.length?` - failed: ${failed.map(r=>r.name).join(', ')}`:''}`);
  if(failed.length)process.exitCode=1;
})().catch(err=>{cleanupServerBin();console.error(err);process.exitCode=1;});
