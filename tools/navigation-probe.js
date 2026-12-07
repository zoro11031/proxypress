// Getting around: the sheet stays on screen while settings change, checks sit above
// it, and every download is one button or its menu. Nothing navigates away and
// back again.
(async () => {
  const fails=[];const check=(name,value)=>{if(!value)fails.push(name);};
  const visible=el=>!!el?.getClientRects().length;
  S.welcomed=true;closeModal(true);
  const canvas=document.createElement('canvas');canvas.width=630;canvas.height=880;
  const ctx=canvas.getContext('2d');ctx.fillStyle='#47644b';ctx.fillRect(0,0,630,880);ctx.fillStyle='#e7d5a2';ctx.fillRect(20,20,590,60);ctx.fillRect(20,560,590,300);ctx.fillStyle='#202523';ctx.font='28px sans-serif';ctx.fillText('Commander proof',40,60);ctx.fillText('Local artwork fixture',40,610);
  const art=await storeImage(await new Promise(resolve=>canvas.toBlob(resolve)));
  deck().entries=[{uid:uid(),name:'Long Commander name with duplicate physical copies',qty:19,faces:[{name:'Front',custom:art}]}];
  S.mode='print';applyMode();
  S.settings=cleanSettings({...DEFAULTS,backs:false});S.showBacks=false;renderAll();await drawPreview();
  setWorkspaceView('cards');
  const phone=innerWidth<=820;
  check('wizard removed',!$('.tabs')&&!$('.wiz-nav'));
  check('one download button in the header',visible($('#btnExport'))&&!!$('#btnExport').closest('header'));
  check('no footer export bar',!$('#workspaceBar'));
  const opener=phone?$('[data-mview=setup]'):(visible($('#tabNav-layout'))?$('#tabNav-layout'):$('#btnShowPrintSetup'));
  check('settings reachable',visible(opener));
  if(phone){opener.click();await sleep(50);}else openPrintSettings('layout');
  const view=$('#printSettingsView');
  check('settings panel shown',visible(view));
  check('settings has no horizontal overflow',view.scrollWidth<=view.clientWidth+1);
  if(!phone)check('sheet stays visible beside settings',visible($('#stage'))&&(innerWidth<=1100||visible($('#tab-cards'))));
  const paper=$('#paperForm [data-k=pageSize]');paper.value='a4';paper.dispatchEvent(new Event('change',{bubbles:true}));
  check('canonical setup change applied',S.settings.pageSize==='a4');
  $('#btnOpenCalibrate').click();
  check('calibrate opens in the panel beside the sheet',!$('#calibrateView').hidden&&visible(view));
  $('#btnDuplexWizard').click();
  $('#modal [data-close]').dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));
  check('Escape closes just the duplex wizard',!$('#overlay').classList.contains('on')&&visible(view)&&!$('#calibrateView').hidden);
  if(phone){$('[data-mview=proof]').click();await sleep(700);check('Preview tab returns to the sheet',visible($('#stage'))&&!visible(view));}

  // Alignment carried over from another setup is Estimated, which the checks flag.
  S.calibrationProfileId=null;S.settings.offsetX=1.25;
  deck().calibrationState={front:{kind:'manual',scope:'another-setup',values:Object.fromEntries(FRONT_CAL_KEYS.map(k=>[k,S.settings[k]]))}};
  renderAll();
  for(let i=0;i<30&&!latestPrintReview?.issues.some(issue=>issue.tab==='alignment');i++)await sleep(100);
  check('checks report the alignment issue',$('#barStatus').textContent.length>0&&!$('#btnPreflightToggle').hidden);
  showPreflight();
  for(let i=0;i<30&&!$('[data-review-issue]');i++)await sleep(100);
  check('checks open above the sheet, no dialog',!$('#preflightBody').hidden&&!$('#overlay').classList.contains('on'));
  const alignmentIndex=latestPrintReview?.issues.findIndex(issue=>issue.tab==='alignment');
  const reviewLink=$(`[data-review-issue="${alignmentIndex}"]`);
  check('checks contain an alignment action',!!reviewLink);
  reviewLink?.click();await sleep(50);
  check('alignment action opens Alignment in the panel',sectionOpen('alignment')&&visible(view));

  renderExportMenu();
  check('download menu holds instructions and the deck file',!!$('#exportMenuList [data-export-act=help]')&&!!$('#exportMenuList [data-export-act=deckfile]'));
  $('#exportMenuList [data-export-act=help]').click();
  check('instructions open in a dialog',!!$('#modal #exportHelp'));
  closeModal();
  check('instructions are parked again',!!$('#exportHelp').closest('#workspaceParking'));

  $('[data-mode=order]').click();await sleep(700);
  check('order mode names the order step',$('#btnExport').textContent==='Download order ZIP');
  if(!phone)check('order settings sit beside the gallery',visible($('#oStock'))&&visible($('#stage')));
  renderExportMenu();
  check('order menu offers XML',!!$('#exportMenuList [data-export-act=xml]'));
  $('[data-mode=print]').click();await sleep(700);
  $('#btnSettings').click();check('backup available',!!$('#backupOut').closest('#modal'));
  $('#modal [data-close]').click();
  check('backup controls restored safely',!!$('#backupOut').closest('#workspaceParking'));
  $('[data-mview=proof]').click();await sleep(700);await drawPreview();$('#zoomFit').click();await drawPreview();
  check('proof visible',!!$('#pages .pg')?.getClientRects().length);
  check('no horizontal document overflow',document.documentElement.scrollWidth<=innerWidth);
  return fails.length?{failed:fails}:true;
})();
