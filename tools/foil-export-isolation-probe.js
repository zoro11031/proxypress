(async () => {
  const saved=structuredClone(S),failed=[];const check=(n,v)=>{if(!v)failed.push(n);};
  try {
    S.welcomed=true;closeModal(true);const c=document.createElement('canvas');c.width=252;c.height=352;const ctx=c.getContext('2d');const g=ctx.createLinearGradient(0,0,252,352);g.addColorStop(0,'#101840');g.addColorStop(1,'#f0d080');ctx.fillStyle=g;ctx.fillRect(0,0,252,352);
    const key=await storeImage(await new Promise(r=>c.toBlob(r))),face={name:'Foil reference fixture',custom:key};deck().entries=[{uid:uid(),name:face.name,qty:1,faces:[face]}];S.settings=cleanSettings({...DEFAULTS,brightness:110,midtones:145,saturation:140,backs:false});
    const before=(await renderFace(face,100,true)).toDataURL(),svg=cutSvg(0),dxf=cutDxf(0),job=printJobKey();
    await openFoilToneModal();
    // Original shows the art before any print color change; Adjusted shows it after.
    const mean=cv=>{const d=cv.getContext('2d').getImageData(0,0,cv.width,cv.height).data;let s=0;for(let i=0;i<d.length;i+=4)s+=d[i]+d[i+1]+d[i+2];return s/(d.length/4*3);};
    let orig=$('#foilOrigCvs'),art=$('#foilArtCvs');for(let i=0;i<100&&(!orig?.width||orig.width<=300||!art?.width||art.width<=300);i++)await sleep(30);
    const copy=cv=>{const c2=document.createElement('canvas');c2.width=cv.width;c2.height=cv.height;c2.getContext('2d').drawImage(cv,0,0);return c2;};
    check('foil preview shows original, adjusted and estimate',$$('[data-foil-cmp]').length===3&&!!orig&&!!art&&!!$('#foilSimCvs'));
    check('original artwork ignores print color adjustments',orig.width>300&&mean(copy(art))>mean(copy(orig))+3);
    const mid=$('#simMidtone');mid.value='1.7';mid.dispatchEvent(new Event('input',{bubbles:true}));
    $('#simReflection').checked=true;$('#simReflection').dispatchEvent(new Event('change',{bubbles:true}));
    for(const angle of [-45,0,45]){const tilt=$('#simTilt');tilt.value=String(angle);tilt.dispatchEvent(new Event('input',{bubbles:true}));await sleep(30);check('simulation leaves export pixels identical at tilt '+angle,(await renderFace(face,100,true)).toDataURL()===before);}
    check('foil view leaves job and cut geometry identical',job===printJobKey()&&svg===cutSvg(0)&&dxf===cutDxf(0));
    check('reflection is an optional preview control',!!$('#simReflection')&&!!$('#simTilt'));
    return failed.length?{failed}:true;
  } catch (err) { return {failed:[err.stack || err.message]}; } finally {closeModal(true);Object.assign(S,saved);save();renderAll();}
})();
