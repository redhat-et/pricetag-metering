// Embedded only for service-enabled deployments, before the account shell boots.
(function installServiceAccounts(){
  const base='/api/v1/service-accounts/';
  const lab=location.origin==='http://127.0.0.1:18880';
  const dogfood=location.hostname.startsWith('dashboard-ai-gateway-dogfood.');
  let inventory, pending, keyVersion=0, reportVersion=0, actor='both';
  const selected=new Set();
  function readInventory(refresh=false){
    if(!pending && (refresh||!inventory)){
      pending=api('/api/v1/me/service-inventory',{cache:'no-store',redirect:'error'}).then(d=>{
        inventory=d;
        return d
      }).finally(()=>pending=null)
    }
    return pending||Promise.resolve(inventory)
  }
  const sampleAvailable=d=>dogfood&&d.inventory.login==='sa-demo-user@example.invalid';
  const demo=d=>d.setup&&sampleAvailable(d);
  const personal=d=>d.inventory.accounts.filter(a=>a.kind==='partner_user');
  const ownerLabel=a=>'SA · '+a.name+(a.kind==='group'?' (group)':'');
  const ownerPath=id=>base+encodeURIComponent(id)+'/keys';
  const addHeader=(id,label,index=1)=>{
    const head=$(id).closest('table').tHead.rows[0];
    const th=document.createElement('th');th.textContent=label;head.insertBefore(th,head.cells[index])
  };
  // The combined inventory replaces the original Group column with the owner.
  const keyHead=$('key-rows').closest('table').tHead.rows[0];
  keyHead.cells[1].textContent='User / SA';
  addHeader('key-rows','Created by',4);
  const keyColumns=keyHead.cells.length;
  $('key-rows').rows[0].cells[0].colSpan=keyColumns;
  addHeader('recent-rows','User / SA');
  const ownerCell=(row,label,td=row.insertCell(1))=>{
    td.textContent=label||'User';td.style.color=label?'var(--pur)':'var(--blu)'
  };
  $('key-rows').closest('.card').querySelector('.hint').textContent='Your user keys and keys for service accounts you manage';
  $('key-name').closest('.field').insertAdjacentHTML('beforebegin',`
    <div class="field"><label for="key-owner">Create key for</label><select id="key-owner"></select></div>
    <p class="hint" id="key-context"></p>`);
  const owner=$('key-owner');
  const expiry=$('key-expiry').closest('.field');
  const target=()=>inventory?.inventory.accounts.find(a=>a.id===owner.value);
  let opening=new URLSearchParams(location.search).get('createFor');
  function syncOwner(){
    const a=target();
    expiry.hidden=!!a;
    $('create-err').textContent='';
    $('create-submit').disabled=!!owner.value&&(!a||(!inventory.pilot&&!demo(inventory)));
    $('create-submit').textContent=a&&demo(inventory)?'Preview key':'Create key';
    $('key-context').textContent=!a?'':inventory.setup?'Setup only. No service key will be issued.':
      !inventory.pilot?'Service key creation is restricted to pilot participants.':
      'Gateway default expiration. This key shares the account’s model access and spending limits.'
  }
  owner.onchange=syncOwner;
  const startCreate=$('create-btn').onclick;
  // Session bootstrap runs asynchronously. Wait for the first inventory
  // response before offering a choice between user and service keys.
  $('create-btn').disabled=true;
  function openCreate(id=''){
    owner.replaceChildren(new Option('User · Me',''));
    for(const a of inventory?.inventory.accounts||[]){
      if(a.status==='active'||a.status==='pending')owner.add(new Option(ownerLabel(a)+' · '+a.id.slice(0,8),a.id))
    }
    owner.value=id;
    if(id&&owner.value!==id){toast('Service account unavailable for key creation.',true);return}
    startCreate();syncOwner();
    if(!inventory)$('key-context').textContent='Service accounts unavailable. Only personal keys can be created.'
  }
  $('create-btn').onclick=()=>openCreate();
  let revokePath='';
  loadKeys=async function(){
    const version=++keyVersion;
    $('create-btn').disabled=true;
    const [human,service]=await Promise.allSettled([api('/api/v1/me/keys',{cache:'no-store'}),readInventory(true)]);
    if(version!==keyVersion)return;
    $('create-btn').disabled=false;
    if(service.status==='rejected')inventory=null;
    const humanKeys=human.value?.data||human.value?.keys||[];
    state.keys=humanKeys.map(k=>({...k,account:null}));
    for(const a of inventory?.inventory.accounts||[]){
      for(const k of a.keys)state.keys.push({...k,account:a})
    }
    renderKeys();
    const body=$('key-rows');
    state.keys.forEach((k,i)=>{
      const row=body.rows[i],a=k.account;
      ownerCell(row,a&&ownerLabel(a),row.cells[1]);
      row.insertCell(4).textContent=a?(k.created_by||'Unknown'):'—';
      if(a&&!['active','revoked'].includes(k.status)){
        row.cells[2].textContent=k.status;
        if(k.status!=='revoking')row.lastElementChild.replaceChildren()
      }
      const button=row.querySelector('[data-revoke]');
      if(button)button.addEventListener('click',()=>{
        revokePath=(a?ownerPath(a.id):'/api/v1/me/keys')+'/'+encodeURIComponent(k.id);
        $('revoke-copy').textContent=`Revoke “${k.name}” for ${a?ownerLabel(a):'your user'}? Tools using this key will stop working immediately.`
      })
    });
    if(human.status==='rejected'||service.status==='rejected'){
      if(!state.keys.length)body.replaceChildren();
      const cell=body.insertRow().insertCell();cell.colSpan=keyColumns;
      cell.textContent='Could not load '+[human.status==='rejected'?'user':'',service.status==='rejected'?'service account':''].filter(Boolean).join(' and ')+' keys.'
    }else if(!state.keys.length)body.rows[0].cells[0].colSpan=keyColumns;
    if(opening){
      const id=opening;opening=null;history.replaceState(null,'','/account?tab=keys');
      if(state.tab==='keys')openCreate(id)
    }
  };
  $('revoke-confirm').onclick=async function(){
    this.disabled=true;
    try{
      await api(revokePath,{method:'DELETE',redirect:'error'});
      $('revoke-overlay').className='overlay';toast('Key revoked');loadKeys()
    }catch{$('revoke-err').textContent='Could not revoke the key.'}
    finally{this.disabled=false}
  };
  const reveal=$('reveal-step'),success=reveal.querySelector('.key-success');
  const originalSuccess=success.innerHTML,originalHint=reveal.querySelector('.hint').textContent;
  const saved=reveal.querySelector('label[for="reveal-saved"]'),originalSaved=saved.textContent;
  function clearSecret(){
    state.lastKey='';$('reveal-key').textContent='••••••••••••••••••••';
    $('reveal-key').dataset.shown='false';$('reveal-show').textContent='Show';
    $('reveal-show').setAttribute('aria-pressed','false');
    $('reveal-saved').checked=false;$('reveal-done').disabled=true;
    $('lab-tests')?.remove()
  }
  const overlay=$('create-overlay');
  overlay.addEventListener('click',e=>{
    if(e.target===overlay||e.target.closest('[data-close]')){
      if($('create-submit').dataset.busy){e.stopImmediatePropagation();return}
      clearSecret()
    }
  },true);
  window.addEventListener('pagehide',clearSecret);
  $('reveal-done').onclick=()=>{clearSecret();overlay.className='overlay'};
  $('create-submit').onclick=async function(){
    const name=$('key-name').value.trim(),a=target();
    if(!name){$('create-err').textContent='Give the key a name.';return}
    if(owner.value&&!a)return;
    const preview=a&&demo(inventory);
    if(a&&!inventory.pilot&&!preview)return;
    this.dataset.busy='1';this.disabled=owner.disabled=true;
    try{
      let result;
      if(preview)result={key:'PREVIEW ONLY · No API key was issued'};
      else if(a){
        const resp=await fetch(ownerPath(a.id),{method:'POST',redirect:'error',cache:'no-store',
          headers:{'Content-Type':'application/json','Idempotency-Key':crypto.randomUUID()},body:JSON.stringify({name})});
        if(!resp.ok)throw Error('Service key creation failed. Check the account status and key inventory before retrying.');
        result=await resp.json()
      }else result=await api('/api/v1/me/keys',{method:'POST',body:{name,expiresIn:$('key-expiry').value}});
      if(!result?.key)throw Error('No key returned. Check your key inventory.');
      clearSecret();state.lastKey=result.key;
      $('create-step').className='hidden';reveal.className='';
      reveal.querySelector('h3').textContent=preview?'API key preview':'Your new API key';
      reveal.querySelector('.hint').textContent=(a?ownerLabel(a)+' · ':'')+(preview?'Setup only. No key was created.':originalHint);
      $('reveal-copy').disabled=!!preview;saved.textContent=preview?'I understand this is a preview':originalSaved;
      success.innerHTML=preview?'Preview only · This cannot authenticate requests.':originalSuccess;
      if(a){
        const info=document.createElement('p');
        const gateway=dogfood?location.origin.replace('dashboard-','ai-gateway-')+'/v1':'your EnMaaS gateway URL ending in /v1';
        info.style.overflowWrap='anywhere';
        info.textContent='Set OPENAI_BASE_URL to '+gateway+' and OPENAI_API_KEY to the service account key. Selected models: '+a.models.join(', ');
        success.append(info)
      }
      if(lab&&a&&!preview){
        const box=document.createElement('div');box.id='lab-tests';reveal.append(box);
        for(const model of ['free','free-mini','paid']){
          const b=document.createElement('button');b.textContent='Test '+model;b.className='btn btn-ghost';
          b.onclick=async()=>{
            const r=await fetch('/v1/chat/completions',{method:'POST',redirect:'error',credentials:'omit',headers:{'Content-Type':'application/json',Authorization:'Bearer '+state.lastKey},body:JSON.stringify({model,messages:[{role:'user',content:'Test'}]})});
            await r.text();box.dataset.result=model+' · HTTP '+r.status
          };box.append(b)
        }
      }
      if(!preview)loadKeys()
    }catch(e){$('create-err').textContent=e.message.slice(0,200)}
    finally{delete this.dataset.busy;owner.disabled=this.disabled=false}
  };

  $('range').insertAdjacentHTML('beforebegin',`
    <div class="metric-toggle" id="actors" role="group" aria-label="Usage source" style="margin:0">
      <button data-actor="user">User</button><button data-actor="sa">SA</button><button data-actor="both" class="on">Both</button>
    </div>
    <details id="sa-picker" hidden style="position:relative">
      <summary class="range" style="cursor:pointer">All service accounts</summary>
      <div class="card" style="position:absolute;right:0;top:110%;z-index:5;width:min(315px,85vw);padding:12px">
        <input class="range" style="width:100%" type="search" id="sa-search" aria-label="Search service accounts" placeholder="Search name or ID">
        <button class="btn btn-ghost btn-sm" id="sa-clear" style="margin:8px 0">Clear selection</button>
        <div id="sa-options" style="max-height:240px;overflow:auto;text-align:left"></div>
      </div>
    </details>
    <select class="range" id="usage-source" hidden aria-label="Usage data"><option value="actual">Actual usage</option><option value="sample">Sample data</option></select>`);
  const picker=$('sa-picker');
  function selectionLabel(){
    picker.querySelector('summary').textContent=selected.size?selected.size+' selected':'All service accounts'
  }
  function choices(){
    if(!inventory)return;
    const q=$('sa-search').value.trim().toLowerCase();
    const matches=personal(inventory).filter(a=>(a.name+' '+a.id).toLowerCase().includes(q));
    selectionLabel();
    $('sa-options').innerHTML=matches.map(a=>`<label style="display:block;padding:8px;overflow-wrap:anywhere;cursor:pointer">
      <input type="checkbox" value="${esc(a.id)}" ${selected.has(a.id)?'checked':''}> ${esc(a.name)} · ${esc(a.id.slice(0,8))} ${a.status==='inactive'?'(inactive)':''}</label>`).join('')||'No matching accounts'
  }
  $('sa-search').oninput=choices;
  $('sa-options').onchange=e=>{
    const id=e.target.value;if(e.target.checked)selected.add(id);else selected.delete(id);
    selectionLabel();loadUsage()
  };
  $('sa-clear').onclick=()=>{selected.clear();$('sa-search').value='';choices();loadUsage()};
  document.addEventListener('click',e=>{if(!e.composedPath().includes(picker))picker.open=false});
  picker.addEventListener('keydown',e=>{if(e.key==='Escape')picker.open=false});
  $('usage-source').onchange=()=>loadUsage();
  function setActor(next){
    actor=next;picker.hidden=actor!=='sa';picker.open=false;
    for(const b of $('actors').children){
      b.classList.toggle('on',b.dataset.actor===actor);b.setAttribute('aria-pressed',String(b.dataset.actor===actor))
    }
  }
  for(const b of $('actors').children)b.onclick=()=>{setActor(b.dataset.actor);loadUsage()};
  setActor('both');
  $('recent-rows').closest('.card').insertAdjacentHTML('beforebegin',`
    <div class="card" style="margin-bottom:18px" id="tools-card"><h2>Tools</h2>
    <div class="tbl-wrap"><table><thead><tr><th>Client</th><th class="num">Requests</th><th class="num">Tokens</th><th class="num">Spend</th></tr></thead>
    <tbody id="tool-rows"></tbody></table></div></div>`);
  function renderReport(d){
    state.animateUsage=false;
    const models=new Map();
    let tokens=0,requests=0,spend=0;
    for(const v of d.daily){
      const m=models.get(v.series)||{model:v.series,hosted:v.hosted,requests:0,total_tokens:0,cost_usd:0};
      m.requests+=v.requests;m.total_tokens+=v.total_tokens;m.cost_usd+=v.total_cost_usd;models.set(v.series,m);
      tokens+=v.total_tokens;requests+=v.requests;spend+=v.total_cost_usd
    }
    $('kpi-spend').textContent=preciseMoney(spend);$('kpi-requests').textContent=compact(requests);$('kpi-tokens').textContent=compact(tokens);
    state.models=[...models.values()];state.timeline=d.daily;
    renderModels();renderSelfTimeline();renderRecent(d.recent);
    const tools=new Map();
    for(const v of d.tools||[]){
      const name=friendlyClient(v.user_agent)||'Other';
      const t=tools.get(name)||{name,cost:0,tokens:0,calls:0};
      t.cost+=v.total_cost_usd;t.tokens+=v.total_tokens;t.calls+=v.requests;tools.set(name,t)
    }
    $('tools-card').hidden=!tools.size;
    $('tool-rows').innerHTML=[...tools.values()].sort((a,b)=>b.calls-a.calls).map(t=>
      `<tr><td style="color:${clientColor(t.name)}">${esc(t.name)}</td><td class="num">${compact(t.calls)}</td><td class="num">${compact(t.tokens)}</td><td class="num">${preciseMoney(t.cost)}</td></tr>`).join('');
    if(!d.recent.length)$('recent-rows').rows[0].cells[0].colSpan=12;
    d.recent.forEach((r,i)=>ownerCell($('recent-rows').rows[i],r.sa_id?'SA · '+r.sa_name:''))
  }
  function sample(d){
    const out={daily:[],recent:[],tools:[]};
    const accounts=actor==='user'?[]:personal(inventory).filter(a=>a.models.length&&(actor==='both'||!selected.size||selected.has(a.id)));
    if(actor!=='sa')accounts.push({models:['gpt-5.6-luna','rits/zai-org/glm-5-3']});
    for(let n=0;n<366;n++){
      const day=Math.min(Date.now(),Date.parse(d.to))-n*86400000;
      if(day<Date.parse(d.from))break;
      accounts.forEach((a,index)=>{
        for(let i=0;i<8;i++){
          const at=day-(i*90+index+1)*60000;if(at<Date.parse(d.from))continue;
          const timestamp=new Date(at).toISOString(),model=a.models[(n+i)%a.models.length],hosted=model.startsWith('rits/');
          const input=1500+(n*257+i*773+index*111)%8000,output=250+i*123,total=input+output,cost=hosted?0:(input*.16+output*.96)/1e6;
          out.daily.push({bucket:timestamp.slice(0,10),series:model,hosted,requests:1,total_tokens:total,total_cost_usd:cost});
          out.tools.push({user_agent:['opencode','codex-tui','claude-cli','curl/8'][i%4],requests:1,total_tokens:total,total_cost_usd:cost});
          if(out.recent.length<100)out.recent.push({timestamp,model,sa_id:a.id,sa_name:a.name,provider:hosted?'vllm':'openai',status_code:200,user_agent:['opencode','codex-tui','claude-cli','curl/8'][i%4],prompt_tokens:input,completion_tokens:output,total_tokens:total,cached_input_tokens:Math.floor(input/3),cache_creation_tokens:120,cost_usd:cost})
        }
      })
    }
    out.recent.sort((a,b)=>b.timestamp.localeCompare(a.timestamp));out.recent=out.recent.slice(0,30);return out
  }
  loadRecent=loadUsage=async function(){
    if(!state.usageVisible)return;
    const version=++reportVersion;
    const q=new URLSearchParams(rangeQuery());q.set('actor',actor);
    if(actor==='sa')for(const id of selected)q.append('sa',id);
    $('usage-sub').textContent='Loading usage…';
    try{
      const [info,d]=await Promise.all([readInventory(),api('/api/v1/me/usage/actors?'+q,{cache:'no-store',redirect:'error'})]);
      if(version!==reportVersion)return;
      $('usage-source').hidden=!sampleAvailable(info);if(!picker.open||!$('sa-options').childElementCount)choices();
      const preview=sampleAvailable(info)&&$('usage-source').value==='sample';
      $('recent-rows').closest('.card').querySelector('.live-tag').hidden=preview;
      renderReport(preview?sample(d):d);
      $('usage-sub').textContent=rangeLabel()+' · '+(actor==='both'?'User and personal service accounts':actor==='sa'?'Personal service accounts':'User only')+(preview?' · Sample data · no charges':'')
    }catch{
      if(version!==reportVersion)return;
      renderReport({daily:[],recent:[]});
      $('usage-sub').textContent='Could not load usage. Refresh to retry.';
      for(const id of ['kpi-spend','kpi-requests','kpi-tokens'])$(id).textContent='—'
    }
  };
})();
