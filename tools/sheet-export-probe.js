(async () => {
  const saved={decks:S.decks,deckId:S.deckId,settings:S.settings,activeSheet:S.activeSheet,exportSheet:S.exportSheet};
  const Real=window.jspdf.jsPDF, outputs=[];
  window.jspdf={...window.jspdf,jsPDF:function(...args){const doc=new Real(...args);doc.save=name=>outputs.push({name,pdf:btoa(Array.from(new Uint8Array(doc.output('arraybuffer')),b=>String.fromCharCode(b)).join('')),pages:doc.internal.pages.slice(1).map(p=>p.join('\n'))});return doc;}};
  try {
    S.welcomed=true;closeModal(true);
    const canvas=document.createElement('canvas');canvas.width=630;canvas.height=880;canvas.getContext('2d').fillRect(0,0,630,880);
    const key='sheet-export-fixture';await store.set('images',key,await new Promise(r=>canvas.toBlob(r)));
    const d={id:'sheet-fixture',name:'Replacement fixture',entries:[{uid:'repeated',name:'Repeated card',qty:19,faces:[{name:'Front',custom:key}]}]};
    S.decks=[d];S.deckId=d.id;S.settings=cleanSettings({...DEFAULTS,pageSize:'letter',orientation:'landscape',cols:4,rows:2,backs:false,dpi:100});
    $('#exportScope').value='all';await exportPDF(true);
    if(outputs.length!==1||outputs[0].pages.length!==3)return {failed:['Full export must contain three pages']};
    for(let index=0;index<3;index++){
      S.activeSheet=index;S.exportSheet=index;$('#exportScope').value='current';await exportPDF(true);
      const part=outputs.at(-1);
      if(part.pages.length!==1||part.pages[0].split('\n').slice(2).join('\n')!==outputs[0].pages[index].split('\n').slice(2).join('\n'))return {failed:['Replacement page differs from full page '+(index+1)]};
      if(!part.name.endsWith('-sheet-'+(index+1)+'.pdf'))return {failed:['Original sheet number absent from filename']};
    }
    // A DFC on the first sheet requires blank matching back pages on later sheets.
    d.entries=[{uid:'double',name:'Double face',qty:1,faces:[{name:'Front',custom:key},{name:'Back',custom:key}]},{uid:'single',name:'Single face',qty:18,faces:[{name:'Front',custom:key}]}];
    S.settings.dfcMode='duplex';$('#exportScope').value='all';
    await exportPDF(true);const fullDuplex=outputs.at(-1);
    if(fullDuplex.pages.length!==6)return {failed:['Mixed DFC job must retain six PDF pages']};
    for(let index=0;index<3;index++){
      S.activeSheet=index;S.exportSheet=index;$('#exportScope').value='current';await exportPDF(true);const part=outputs.at(-1);
      if(part.pages.length!==2)return {failed:['Replacement sheet must keep a matching blank back']};
      for(let side=0;side<2;side++) if(part.pages[side].split('\n').slice(2).join('\n')!==fullDuplex.pages[index*2+side].split('\n').slice(2).join('\n'))return {failed:['Duplex replacement differs at sheet '+(index+1)+' side '+side]};
    }
    window.__probeArtifacts=outputs;
    // Enhanced artwork stands in for low-resolution art in the PDF, and only there.
    const failed=[],check=(name,ok)=>{if(!ok)failed.push(name);},realFetch=window.fetch,realRender=renderFace,id='a'.repeat(64);
    const big=document.createElement('canvas');big.width=1260;big.height=1760;const bx=big.getContext('2d');bx.fillStyle='#00ff00';bx.fillRect(0,0,1260,1760);
    const green=await new Promise(r=>big.toBlob(r,'image/jpeg'));
    let mode='ok',posts=[],seen=[];
    window.fetch=async(url,opts)=>{
      if(!String(url).startsWith('/enhance'))return realFetch(url,opts);
      if(opts?.method==='POST'){posts.push(url);if(mode==='cancel')setTimeout(()=>$('#busyCancel').click());return mode==='fail'?new Response('{}',{status:400}):new Response(JSON.stringify({id}),{status:202});}
      return mode==='cancel'?new Response('{}',{status:202}):new Response(green,{status:200});
    };
    renderFace=async(...args)=>{const c=await realRender(...args);const t=document.createElement('canvas');t.width=t.height=1;const tx=t.getContext('2d',{willReadFrequently:true});tx.drawImage(c,-(c.width>>1),-(c.height>>1));seen.push([...tx.getImageData(0,0,1,1).data].slice(0,3).join());return c;};
    try{
      enhancerReady=false;renderSettings();check('checkbox is hidden without an upscaler',!$('#setting-enhanceArt'));
      enhancerReady=true;renderSettings();check('checkbox is offered and off by default',$('#setting-enhanceArt')?.checked===false&&!$('#setting-enhanceMode'));
      d.entries=[{uid:'low',name:'Low',qty:2,faces:[{name:'Front',custom:key}]}];Object.assign(S.settings,{dpi:300,dfcMode:'duplex'});S.activeSheet=0;S.exportSheet=0;$('#exportScope').value='all';
      const before=outputs.length;await exportPDF(true);check('no enhancement while off',posts.length===0&&seen.every(c=>c==='0,0,0'));
      await runPreflight();
      const face=d.entries[0].faces[0],estimate=(mode,faces=[face,face])=>{enhanceable=listEnhanceable(faces,S.settings);return enhanceEstimate({...S.settings,enhanceMode:mode});};
      enhanceSeconds={all:200,text:5};
      check('estimates count each image once: '+estimate('all')+estimate('text'),estimate('all')==='(about 3 min for 1 image)'&&estimate('text')==='(under 1 min for 1 image)');
      check('no estimate without low-resolution cards',estimate('all',[null])==='(no cards need to be enhanced)');
      S.settings.enhanceArt=true;S.settings.enhanceMode='text';renderSettings();check('mode is offered when on',$('#setting-enhanceMode')?.value==='text');
      seen=[];await exportPDF(true);
      check('one request per image, with its resolution: '+posts,posts.join()==='/enhance?dpi=232&mode=text');
      check('PDF uses the enhanced image: '+seen,seen.length===1&&/^[0-5],25[0-5],[0-5]$/.test(seen[0]));
      check('enhanced images leave the estimate, per mode: '+estimate('text')+estimate('all'),estimate('text')==='(these cards are already enhanced)'&&estimate('all')==='(about 3 min for 1 image)');
      check('enhanced art is dropped after the export',enhancedArt.size===0&&$('#busyCancel').hidden);
      mode='fail';seen=[];await exportPDF(true);
      check('a failed card keeps its original art',outputs.length===before+3&&seen.join()==='0,0,0');
      check('the failure is reported',$('#toastMessage').textContent.includes('1 card image could not be enhanced'));
      mode='cancel';await exportPDF(true);check('cancel stops the export',outputs.length===before+3&&!$('#busy').classList.contains('on'));
    }finally{window.fetch=realFetch;renderFace=realRender;enhancerReady=false;}
    if(failed.length)return {failed};
    return true;
  } finally {window.jspdf={...window.jspdf,jsPDF:Real};Object.assign(S,saved);$('#exportScope').value='all';renderAll();}
})();
