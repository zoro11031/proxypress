(async()=>{
 const original=structuredClone(S),Real=window.jspdf.jsPDF,oldConfirm=window.confirm,failed=[],outputs=[];
 const check=(name,value)=>{if(!value)failed.push(name);},near=(a,b)=>Math.abs(a-b)<.00001;
 try{
  S.welcomed=true;closeModal(true);S.mode='print';S.calibrationProfiles=[];S.calibrationProfileId=null;window.confirm=()=>false;applyMode();
  const c=document.createElement('canvas');c.width=630;c.height=880;c.getContext('2d').fillRect(0,0,630,880);const key=await storeImage(await new Promise(r=>c.toBlob(r)));
  deck().entries=[{uid:uid(),name:'Calibration status',qty:1,faces:[{name:'Front',custom:key},{name:'Back',custom:key}]}];deck().calibrationState={};
  S.settings=cleanSettings({...DEFAULTS,pageSize:'letter',orientation:'landscape',cols:4,rows:2,backs:false,dfcMode:'duplex',dpi:100,offsetX:0,offsetY:0,backOffsetX:0,backOffsetY:0,printRotate:0,backRotate:0,scaleX:100,scaleY:100,backScaleX:100,backScaleY:100});renderAll();openSetupGroup('calibration');
  window.jspdf={...window.jspdf,jsPDF:function(...args){const doc=new Real(...args),images=[],add=doc.addImage.bind(doc);doc.addImage=(data,format,x,y,...rest)=>{images.push({x,y});return add(data,format,x,y,...rest);};doc.save=()=>outputs.push({images,pdf:doc.output('datauristring')});return doc;}};
  $('#exportScope').value='all';await exportPDF(true);check('unmeasured default sides have no correction',getCalibrationStatus().front.label==='Not adjusted'&&getCalibrationStatus().back.label==='Not adjusted');
  const enter=(key,value)=>{const input=$('#input-'+key);input.value=String(value);input.dispatchEvent(new Event('input',{bubbles:true}));};
  enter('offsetX',1.2);enter('offsetY',-.7);enter('backOffsetX',2.25);enter('backOffsetY',-3.5);commitAlignmentInputs();
  let status=getCalibrationStatus();check('manual front and back confirm after explicit apply without a profile',status.front.label==='Entered by hand'&&status.back.label==='Entered by hand');
  check('all status surfaces share the same label',$('#secVal-alignment').title===status.label&&$('#calProfileStatus').textContent===status.label&&$('#guideJobSummary').textContent.includes(status.label));
  check('review uses active values',$('#guideJobSummary').textContent.includes(status.values));await exportPDF(true);
  const [base,manual]=outputs;check('PDF front uses exact entered offsets',base&&manual&&near(manual.images[0].x-base.images[0].x,1.2)&&near(manual.images[0].y-base.images[0].y,-.7));
  check('PDF back uses front plus exact extra offsets',base&&manual&&near(manual.images[1].x-base.images[1].x,3.45)&&near(manual.images[1].y-base.images[1].y,-4.2));
  const before=JSON.stringify(S.settings),oldKey=printJobKey();await (async name=>{const p=saveProfile(true);for(let i=0;i<20&&!$('#askInput');i++)await sleep(25);$('#askInput').value=name;$('#askForm').requestSubmit();await p;})('Saved current setup');status=getCalibrationStatus();check('saving manual alignment reports saved profile',status.front.label==='Saved profile'&&status.back.label==='Saved profile');
  check('source-only change invalidates review with identical geometry',before===JSON.stringify(S.settings)&&oldKey!==printJobKey()&&$('#secVal-alignment').title===status.label);
  const method=$('#setting-duplexFlip');method.value=method.value==='long'?'short':'long';method.dispatchEvent(new Event('change',{bubbles:true}));status=getCalibrationStatus();check('flip preserves front profile but clears unmeasured back',status.front.status==='Saved'&&status.back.label==='Not adjusted');
  const orientation=$('#setting-orientation-portrait');orientation.checked=true;orientation.dispatchEvent(new Event('change',{bubbles:true}));status=getCalibrationStatus();check('orientation carries front as estimated',status.front.label==='Estimated alignment');
  S.calibrationProfileId=null;S.settings=cleanSettings({...S.settings,offsetX:0,offsetY:0,backOffsetX:0,backOffsetY:0,printRotate:0,backRotate:0,scaleX:100,scaleY:100,backScaleX:100,backScaleY:100});deck().calibrationState={};renderAll();check('neutral zeroes report not adjusted',getCalibrationStatus().front.label==='Not adjusted'&&getCalibrationStatus().back.label==='Not adjusted');
  openDuplexWizard();const setRead=(id,x,y)=>{for(const [ax,v] of [['x',x],['y',y]]){const el=document.querySelector(`#duplexWizardPoints input[data-id="${id}"][data-ax="${ax}"]`);el.value=v;el.dispatchEvent(new Event('input',{bubbles:true}));}};setRead('1E','1','0');$('#duplexWizardApply').click();check('wizard applies back measured provenance immediately',getCalibrationStatus().back.status==='Measured');
  const cleaned=cleanDeck(structuredClone(deck()));check('project cleaning preserves measured provenance',getCalibrationStatus(S.settings,cleaned).back.status==='Measured');
  closeModal(true);await (async name=>{const p=saveProfile(true);for(let i=0;i<20&&!$('#askInput');i++)await sleep(25);$('#askInput').value=name;$('#askForm').requestSubmit();await p;})('Measured back profile');applyCalProfile(S.calibrationProfiles.find(p=>p.name==='Measured back profile'));check('saved wizard measurement remains measured when reapplied',getCalibrationStatus().back.status==='Measured');
  openDuplexWizard();$('#duplexWizardZero').click();check('wizard clear removes the back correction',getCalibrationStatus().back.label==='Not adjusted');closeModal(true);
  openSetupGroup('calibration');enter('offsetX',1.5);enter('backOffsetX',-.5);commitAlignmentInputs();
  save();await sleep(500);await saveQueue;await load();check('durable reopen retains the edit, saved into the active profile',near(S.settings.offsetX,1.5)&&near(S.settings.backOffsetX,-.5)&&getCalibrationStatus().front.status==='Saved'&&getCalibrationStatus().back.status==='Saved');
  deck().entries=[{uid:uid(),name:'Calibration status',qty:1,faces:[{name:'Front',custom:key}]}];status=getCalibrationStatus();check('simplex main summary omits the back',!status.label.includes('Back:')&&!status.values.includes('Back:'));
  window.__probeArtifacts={outputs};return failed.length?{failed}:true;
 }catch(err){return {failed:[...failed,err.stack||err.message]};}finally{window.confirm=oldConfirm;window.jspdf={...window.jspdf,jsPDF:Real};Object.assign(S,original);closeModal(true);save();applyMode();renderAll();}
})();
