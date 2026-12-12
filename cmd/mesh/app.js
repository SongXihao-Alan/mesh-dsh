'use strict';
const $ = id => document.getElementById(id);
const token = location.hash.slice(1) || sessionStorage.getItem('mesh-token') || '';
if (location.hash) {
  sessionStorage.setItem('mesh-token', token);
  history.replaceState(null, '', location.pathname);
}
let devices, agent, view = 'chat', thread = '', parent = '', showArchived = false;
let refreshVersion = 0, syncing = false, signature = '', sending = false, noticeTimer, lastError = '';
function node(tag, text, cls) {
  const n = document.createElement(tag);
  if (text !== undefined) n.textContent = text;
  if (cls) n.className = cls;
  return n;
}
function notify(text) {
  const target = $('prefs').open ? $('prefs-status') : $('notice');
  target.textContent = text; target.hidden = false;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => { $('notice').hidden = true; }, 6000);
}
const handle = fn => async (...args) => {
  try { await fn(...args); } catch (e) { notify(e.message); }
};
async function api(path, body) {
  const opts = {headers: {'X-Mesh-Token':token}};
  if (body !== undefined) { opts.method='POST'; opts.body=JSON.stringify(body); }
  const r = await fetch(path, opts);
  if (!r.ok) throw Error((await r.text()).trim());
  return r;
}
async function action(op, data = {}) {
  const r = await api('/agent?op='+op, data);
  const value = await r.json();
  await refresh(true);
  return value;
}
const uid = () => crypto.randomUUID().replaceAll('-','');
const autoID="0".repeat(64);
const who = id => id===autoID?"协同执行":id === devices.Local.ID ? devices.Local.Name : devices.Peers.find(p=>p.ID===id)?.Name || '其他设备';
const title = text => Array.from(text.replace(/\s+/g,' ')).slice(0,28).join('');
const stateNames = {queued:'等待执行',running:'执行中',done:'已完成',failed:'未完成',cancelled:'已取消'};
const button = (label,fn,cls) => {
  const b=node('button',label,cls); b.type='button'; b.onclick=handle(fn); return b;
};
function markdown(text) {
  const body=node('div',undefined,'reply');
  for (const [i,chunk] of text.split('```').entries()) {
    if (i%2) { body.append(node('pre',chunk.replace(/^[\w+-]*\n/,''))); continue; }
    for (const block of chunk.split(/\n\s*\n/)) {
      if (!block.trim()) continue;
      const heading = /^#{1,4}\s+([^\n]+)$/.exec(block.trim());
      body.append(node(heading?'h3':'p',heading?heading[1]:block.trim()));
    }
  }
  return body;
}
function changeView(next) {
  view=next; signature=''; setNav(false, true); render();
  const page = $(next==='chat'?'chat':next==='profile'?'profile-page':'secondary');
  if(!matchMedia('(prefers-reduced-motion: reduce)').matches) page.animate([{opacity:.35,transform:'translateY(5px)'},{opacity:1,transform:'none'}],{duration:170,easing:'ease-out'});
}
function chooseThread(id,anchor='') {
  if (thread) sessionStorage.setItem('mesh-draft-'+thread,$('prompt').value);
  thread=id; parent=anchor;delete $('prompt').dataset.retryParent; sessionStorage.setItem('mesh-thread',id);
  $('prompt').value=sessionStorage.getItem('mesh-draft-'+id)||'';
  changeView('chat'); $('scroll').scrollTop=$('scroll').scrollHeight;
}
function currentTurns(){ return agent.Data.Turns.filter(t=>t.Ask.Thread===thread); }
function render() {
  if(!devices||!agent) return;
  const groups=new Map();
  for(const t of agent.Data.Turns) {
    const id=t.Ask.Thread;
    if(!groups.has(id)) groups.set(id,{id,title:title(t.Ask.Text),at:''});
    groups.get(id).at=t.Ask.At;
  }
  $('device-name').textContent=devices.Local.Name;
  $('profile-title').textContent=agent.Data.Name;
  const online=devices.Peers.filter(p=>agent.Online[p.ID]).length;
  $('network-count').textContent=online?(1+online)+' 台设备在线':'本机在线';
  const oldTarget=$('target').value;
  const targets=[devices.Local,...devices.Peers.filter(p=>agent.Sharing[p.ID])];
  if(agent.Members?.length)targets.push({ID:autoID,Name:"协同执行（纯对话）"});
  const targetKey=targets.map(p=>p.ID+p.Name).join(',');
  if($('target').dataset.ids!==targetKey){
    $('target').replaceChildren(...targets.map(d=>new Option(d.Name+(d.ID===devices.Local.ID?'（本机）':''),d.ID)));
    $('target').dataset.ids=targetKey;
    if(targets.some(p=>p.ID===oldTarget)) $('target').value=oldTarget;
  }
  const history=[...groups.values()].filter(x=>Boolean(agent.Data.Archived[x.id])===showArchived).sort((a,b)=>b.at.localeCompare(a.at));
  const navKey=JSON.stringify([history,thread,view]);
  if($('threads').dataset.version!==navKey){
    $('threads').replaceChildren(...history.map(g=>{
      const b=button(g.title,()=>chooseThread(g.id),'thread');
      b.setAttribute('aria-current',String(g.id===thread&&view==='chat')); b.title=g.title;return b;
    }));
    $('threads').dataset.version=navKey;
  }
  $('archives').textContent=showArchived?'返回':'归档';
  $('chat').hidden=view!=='chat'; $('secondary').hidden=!['tasks','memory'].includes(view); $('profile-page').hidden=view!=='profile';
  document.querySelectorAll('[data-view]').forEach(b=>{b.classList.toggle('active',b.dataset.view===view);b.setAttribute('aria-current',b.dataset.view===view?'page':'false')});
  $('heading').textContent=view==='chat'?(groups.get(thread)?.title||'新对话'):({tasks:'任务中心',memory:'长期记忆',profile:'Agent 档案'}[view]);
  $('archive-chat').hidden=view!=='chat'||!groups.has(thread);
  $('archive-chat').textContent=agent.Data.Archived[thread]?'恢复会话':'归档会话';
  if(view==='chat') renderChat(); else if(view==='profile') renderProfile(); else renderSecondary();
}
function renderChat() {
  const turns=currentTurns(), target=$('target').value;
  $('welcome').hidden=turns.length>0; $('shortcuts').hidden=turns.length>0; $('chat').classList.toggle('is-empty',!turns.length);
  $('connect-model').hidden=!!agent.Model.Model;
  $('welcome-msg').textContent=agent.Model.Model?agent.Data.Name+' 已就绪。选择一台设备，开始对话或处理任务。':'连接模型，开始与你的 Agent 对话。';
  $('composer-note').textContent=parent?'将从选中的回复继续。':turns.length>0&&target===devices.Local.ID&&!agent.Model.Model?'本机尚未连接模型，发送后任务会保存在队列中。':'';
  if(target!==devices.Local.ID&&target!==autoID&&!parent)$('composer-note').textContent=remoteNote(target);
  const key=JSON.stringify([thread,parent,turns,agent.Data.Name,agent.Live,agent.Online,agent.Capabilities]);
  if(key===signature) return;signature=key;
  const wrap=$('scroll'), nearBottom=wrap.scrollHeight-wrap.scrollTop-wrap.clientHeight<100;
  $('messages').replaceChildren(...turns.map(t=>{
    const e=t.Ask,row=node('article');row.append(node('div',e.Text,'request'));
    const meta=node('div',agent.Data.Name+' · '+who(t.Executor||e.Target)+' · '+(e.Step?e.Label+' · ':'')+stateNames[t.Status],'entry-meta');row.append(meta);
    if(t.Traces?.length) {const d=node('details');d.append(node('summary','工具记录（'+t.Traces.length+'）','soft'),node('p',t.Traces.join(' / '),'soft'));row.append(d);}
    const s=t.Answer||t.Reason||agent.Live[e.ID];
    if(s) row.append(markdown(s));else if(t.Status==='queued') row.append(node('p',queueNote(e),'soft'));
    const ops=node('div',undefined,'actions');
    for(const f of t.Artifacts||[])ops.append(button('下载 '+f.Name,async()=>download(await(await api('/artifact?id='+f.ID)).blob(),f.Name)));
    if(t.Status==='done') {
      ops.append(button('从这里继续',()=>{parent=e.ID;render();$('prompt').focus();}),button('保存回答',()=>downloadReport(e.ID)));
    } else if(t.Status==='failed'||t.Status==='cancelled') {
      ops.append(button('重新发起',()=>{parent='';$('prompt').dataset.retryParent=e.Parent||'';$('prompt').value=e.Text;$('prompt').focus();render();}));
    } else if(e.Author===devices.Local.ID) ops.append(button('取消',()=>action('cancel',{ID:e.ID})));
    row.append(ops);return row;
  }));
  if(nearBottom) wrap.scrollTop=wrap.scrollHeight;
}
function download(data,name) {
  const url=URL.createObjectURL(data);const link=node('a');link.href=url;link.download=name;link.click();setTimeout(()=>URL.revokeObjectURL(url),3000);
}
async function downloadReport(id){download(await(await api('/report?id='+id)).blob(),'Agent 回答.md');}
function renderSecondary() {
  const data=view==='tasks'?agent.Data.Turns:agent.Data.Memories;
  const key=view+JSON.stringify(data)+(view==='tasks'?JSON.stringify(agent.Schedules):'');if(key===signature)return;
  const box=$('section-content');
  if(view==='memory'&&box.querySelector('.memory-editor')&&signature)return;
  const draft=view==='memory'?box.querySelector('.formrow input')?.value:'';
  signature=key;
  $('section-title').textContent=view==='tasks'?'任务中心':'长期记忆';
  box.replaceChildren();
  box.append(node('p',view==='tasks'?'查看执行进度，或安排下一次任务。':'保存希望 Agent 跨会话记住的事实。也可以在对话框输入“记住：…”直接添加。','section-intro'));
  if(view==='tasks'){renderWorkflow(box);renderSchedules(box);}
  if(view==='memory'){
    const form=node('form',undefined,'formrow'),input=node('input');input.value=draft||'';input.placeholder='让 Agent 记住…';input.required=true;input.maxLength=1300;input.setAttribute('aria-label','新记忆');
    const save=node('button','记住','primary');form.append(input,save);form.onsubmit=handle(async e=>{e.preventDefault();await action('remember',{Text:input.value});const current=box.querySelector('.formrow input');if(current&&current.value===input.value)current.value='';notify('已加入长期记忆');});box.append(form);
  }
  if(!data.length){const empty=node('div',undefined,'empty-state');empty.append(meshIcon(view==='tasks'?'tasks':'memory'),node('strong',view==='tasks'?'还没有任务':'还没有长期记忆'),node('p',view==='tasks'?'发送消息后，可在这里查看执行设备和结果。':'可以从一个项目名称、常用单位或称呼开始。'));box.append(empty);return;}
  for(const entry of [...data].reverse()){
    const row=node('div',undefined,'card');
    if(view==='tasks'){
      row.append(node('strong',title(entry.Ask.Text)),node('div',who(entry.Executor||entry.Ask.Target)+' · '+stateNames[entry.Status],'soft'),button('打开会话',()=>chooseThread(entry.Ask.Thread,entry.Ask.ID)));
    }else{
      const content=node('div',undefined,'memory-content');content.append(node('div',entry.Text,'body'),node('small',who(entry.Author),'soft'));
      const ops=node('div',undefined,'actions');
      ops.append(button('编辑',()=>{
        const edit=node('form',undefined,'memory-editor'),text=node('textarea');text.value=entry.Text;text.required=true;text.maxLength=1300;text.setAttribute('aria-label','编辑记忆');
        const save=node('button','保存','primary');edit.append(text,save,button('取消',()=>{signature='';render()}));
        edit.onsubmit=handle(async e=>{e.preventDefault();await action('remember',{ID:entry.Task,Text:text.value});signature='';render();notify('已更新长期记忆')});row.replaceChildren(edit);text.focus();
      }),button('移除',()=>action('forget',{ID:entry.Task})));
      row.classList.add('memory-row');row.append(content,ops);
    } box.append(row);
  }
}
async function refresh(force=false) {
  if(syncing&&!force)return;syncing=true;const version=++refreshVersion;
  try {
    const [s,v]=await Promise.all([api('/state').then(r=>r.json()),api('/agent').then(r=>r.json())]);
    if(version!==refreshVersion)return;devices=s;agent=v;
    if(!thread){thread=sessionStorage.getItem('mesh-thread')||uid();$('prompt').value=sessionStorage.getItem('mesh-draft-'+thread)||'';}
    lastError='';render();
  } finally {if(version===refreshVersion)syncing=false;}
}
function displayTab(name) {
  document.querySelectorAll('[data-tab]').forEach(b=>b.classList.toggle('on',b.dataset.tab===name));
  document.querySelectorAll('[data-pane]').forEach(p=>p.hidden=p.dataset.pane!==name);
}
function preferences(tab='model') {
  if(!agent)return;
  const m=agent.Model;$('provider').value=m.Provider||'deepseek';$('model').value=m.Model||'deepseek-flash';$('endpoint').value=m.Endpoint||'';$('key').value='';$('key').placeholder=agent.HasKey?'已配置，留空沿用同一服务的密钥':'本机 Ollama 可留空';
  $('daily').value=m.DailyRuns||100;$('budget').textContent='今日已启动 '+agent.RunsToday+' 个任务';$('remember-key').checked=m.Remember;$('max-tokens').value=m.MaxTokens||4096;
  $('device-info').checked=agent.DeviceInfo;$('library').value=agent.Library;$('service').value=agent.Page;$('parallel').value=agent.Parallel||1;$('skill').value=agent.Skill;
  $('login').checked=agent.LoginEnabled;$('backup-key').value='';$('prefs-status').textContent='';
  $('grants').replaceChildren(...devices.Peers.map(p=>{
    const row=node('div',undefined,'card');row.append(node('strong',p.Name));
    const option=(name,checked)=>{const label=node('label',undefined,'inline'),input=node('input');input.type='checkbox';input.checked=checked;label.append(input,document.createTextNode(name));row.append(label);return input};
    const share=option('共享会话、任务与长期记忆',agent.Sharing[p.ID]),jobs=option('允许此设备使用本机模型和已授权工具执行任务',agent.Grants[p.ID]);
    jobs.disabled=!share.checked;
    async function update(){if(!share.checked) jobs.checked=false;jobs.disabled=!share.checked;await action('grant',{ID:p.ID,Shared:share.checked,Allow:jobs.checked});notify('已保存设备授权')}
    share.onchange=jobs.onchange=handle(update);return row;
  }));
  if(!devices.Peers.length)$('grants').append(node('p','尚无已配对设备。','soft'));
  $('coordinate').hidden=!!agent.Members?.length||!devices.Peers.length;
  $('coord-state').textContent=agent.Coordination?agent.Coordination+' · '+agent.Members.length+' 台设备':'用于不依赖本机文件的任务。成员需在各自设备上启用；执行设备中断时，最多自动接手一次。';
  $('router').checked=agent.Router;$('introductions').checked=agent.AutoPeers;$('network-status').textContent=agent.NetworkStatus;renderExtensions();displayTab(tab);if(!$('prefs').open)$('prefs').showModal();
}
$('coordinate').onclick=handle(async()=>{await action('coordinate');preferences('access');});
$('settings').onclick=()=>preferences();$('connect-model').onclick=()=>preferences();
document.querySelectorAll('[data-tab]').forEach(b=>b.onclick=()=>displayTab(b.dataset.tab));
document.querySelectorAll('[data-view]').forEach(b=>b.onclick=()=>changeView(b.dataset.view));
const compact=matchMedia('(max-width: 740px)');
function setNav(open,mobileOnly=false){
  if(compact.matches){$('sidebar').classList.toggle('open',open);$('sidebar').inert=!open;$('nav-shade').hidden=!open}
  else if(!mobileOnly)document.querySelector('.desk').classList.toggle('nav-hidden',!open);
  $('open-nav').setAttribute('aria-expanded',String(compact.matches?open:!document.querySelector('.desk').classList.contains('nav-hidden')));
}
function syncNav(){ $('sidebar').classList.remove('open');$('sidebar').inert=false;$('nav-shade').hidden=true;setNav(false,true) }
compact.addEventListener('change',syncNav);syncNav();
$('open-nav').onclick=()=>{const open=$('open-nav').getAttribute('aria-expanded')!=='true';setNav(open);if(open&&compact.matches)$('close-nav').focus()};
$('close-nav').onclick=$('nav-shade').onclick=()=>{setNav(false);$('open-nav').focus()};
$('new-shortcut').textContent=/Mac/i.test(navigator.platform)?'⌘ K':'Ctrl K';
document.addEventListener('keydown',e=>{
  if((e.metaKey||e.ctrlKey)&&e.key.toLowerCase()==='k'&&!$('prefs').open&&agent){e.preventDefault();$('new-chat').click()}
  if(e.key==='Escape'&&compact.matches&&$('sidebar').classList.contains('open'))$('close-nav').click();
});
$('quick-profile').onclick=()=>changeView('profile');$('quick-memory').onclick=()=>changeView('memory');
$('new-chat').onclick=()=>{chooseThread(uid());$('prompt').focus();};
$('archives').onclick=()=>{showArchived=!showArchived;render();};
$('archive-chat').onclick=handle(()=>action(agent.Data.Archived[thread]?'restore':'archive',{Thread:thread}));
$('prompt').oninput=()=>sessionStorage.setItem('mesh-draft-'+thread,$('prompt').value);
$('target').onchange=render;
$('prompt').onkeydown=e=>{if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing&&e.keyCode!==229){e.preventDefault();$('composer').requestSubmit();}};
$('composer').onsubmit=handle(async e=>{
  e.preventDefault();if(sending||!$('prompt').value.trim())return;
  const box=$('prompt'),text=box.value,end=currentTurns().at(-1);
  const anchor=parent||box.dataset.retryParent||((box.dataset.retryParent==='')?'':end?.Ask.ID)||'';
  const stamp=JSON.stringify([thread,anchor,$('target').value,text]);if(box.dataset.stamp!==stamp){box.dataset.stamp=stamp;box.dataset.id=uid();}
  sending=true;const submit=$('composer').querySelector('.send');submit.disabled=true;
  try {
    const memory=/^(?:请|帮我)?记住(?:\s*[：:]\s*|\s+)([\s\S]+)$/.exec(text.trim());
    if(memory){await action('remember',{Text:memory[1].trim()});box.value='';sessionStorage.removeItem('mesh-draft-'+thread);notify('已加入长期记忆');return}
    await action('ask',{ID:box.dataset.id,Thread:thread,Parent:anchor,Target:$('target').value,Text:text});
    box.value='';delete box.dataset.stamp;delete box.dataset.retryParent;sessionStorage.removeItem('mesh-draft-'+thread);parent='';render();$('scroll').scrollTop=$('scroll').scrollHeight;
    if($('target').value===devices.Local.ID&&!agent.Model.Model) preferences();
  }finally{sending=false;submit.disabled=false;}
});
$('provider').onchange=()=>{const id=$('provider').value;const known={deepseek:'deepseek-flash',openai:'',anthropic:'',google:'',ollama:'',compatible:''};
  $('model').value=known[id];$('key').value='';$('endpoint').value=id==='ollama'?'http://127.0.0.1:11434/v1':'';};
$('model-form').onsubmit=handle(async e=>{e.preventDefault();await action('model',{Model:{Provider:$('provider').value,Model:$('model').value,Endpoint:$('endpoint').value,DailyRuns:+$('daily').value,MaxTokens:+$('max-tokens').value,Remember:$('remember-key').checked},Key:$('key').value});$('key').value='';$('prefs').close();notify('已保存模型');});
$('tools-form').onsubmit=handle(async e=>{e.preventDefault();await action('tools',{Library:$('library').value,Page:$('service').value,Parallel:+$('parallel').value,DeviceInfo:$('device-info').checked,Skill:$('skill').value});notify('已保存工具设置');});
$('pick').onclick=handle(async()=>{const v=await action('choose-folder');if(v)$('library').value=v;});
const profileDrafts = {character:null,work:null};
function profileValues(part){
  const p=agent.Data.Profile;
  return part==='work'?[p.Work||'']:[agent.Data.Name,p.Style||'balanced',p.Character||''];
}
function renderProfile(){
  for(const part of ['character','work']){
    if(profileDrafts[part]!==null)continue;
    const values=profileValues(part);
    if(part==='work')$('work-preference').value=values[0];
    else{$('persona').value=values[0];document.querySelector('input[name=style][value='+values[1]+']').checked=true;$('character').value=values[2]}
  }
}
function profileTab(part){
  for(const b of document.querySelectorAll('[data-profile-tab]')){
    const on=b.dataset.profileTab===part;b.setAttribute('aria-pressed',String(on));$(b.dataset.profileTab+'-form').hidden=!on;
  }
}
document.querySelectorAll('[data-profile-tab]').forEach(b=>b.onclick=()=>profileTab(b.dataset.profileTab));
for(const part of ['character','work']){
  const form=$(part+'-form');
  form.oninput=()=>{if(profileDrafts[part]===null)profileDrafts[part]=JSON.stringify(profileValues(part))};
  form.onsubmit=handle(async e=>{
    e.preventDefault();
    if(profileDrafts[part]!==null&&profileDrafts[part]!==JSON.stringify(profileValues(part))){
      profileDrafts[part]=JSON.stringify(profileValues(part));throw Error('其他设备刚更新了这部分档案。再次保存可采用当前填写的内容。')
    }
    const submit=form.querySelector('button');submit.disabled=true;
    try{
      const profile=part==='work'?{Work:$('work-preference').value}:{Style:form.elements.style.value,Character:$('character').value};
      await action('profile',{Part:part,Name:$('persona').value,Profile:profile});
      profileDrafts[part]=null;renderProfile();notify(part==='work'?'已保存工作偏好':'已保存性格与称呼');
    }finally{submit.disabled=false}
  });
}
$('login').onchange=handle(async()=>{try{await action('login',{Allow:$('login').checked});notify('已保存登录启动设置')}finally{$('login').checked=agent.LoginEnabled}});
$('export').onclick=handle(async()=>{const data=await action('backup'),pass=$('backup-key').value;
 const payload=pass?await sealBackup(data,pass):data;
 download(new Blob([JSON.stringify(payload)],{type:'application/json'}),'Mesh 工作区.json');$('backup-key').value='';notify('已导出工作区备份');});
$('quit-app').onclick=handle(async()=>{if(confirm('退出当前应用？')){await api('/action?op=quit',{});document.body.textContent='应用已退出。';}});
handle(refresh)();setInterval(()=>refresh().catch(e=>{if(lastError!==e.message)notify(e.message);lastError=e.message;}),1500);

function renderExtensions(){
  const wrap=$('extensions');wrap.replaceChildren();
  for(const x of agent.Extensions||[]){
    const key={Name:x.Name,Kind:x.Kind},row=node('div',undefined,'card');row.append(node('strong',x.Name),node('div',(x.Kind==='skill'?'Skill':'MCP')+' · '+(x.Enabled?'已启用':'已停用'),'soft'));
    row.append(button(x.Enabled?'停用':'启用',async()=>{await action('extension-toggle',{Extension:{...key,Enabled:!x.Enabled}});renderExtensions()}),button('移除',async()=>{await action('extension-remove',{Extension:key});renderExtensions()}));wrap.append(row);
  }
}
$('skill-file').onchange=handle(async()=>{const file=$('skill-file').files[0];if(!file)return;if(file.size>65536)throw Error('技能说明最大 64 KiB');
  const content=await file.text(),name=content.match(/^name:\s*["']?([a-z][a-z0-9-]*)["']?\s*$/m)?.[1];if(!name)throw Error('SKILL.md 需要 name 字段');
  await action('extension-save',{Extension:{Kind:'skill',Name:name,Content:content}});$('skill-file').value='';renderExtensions();notify('技能已添加');});
$('mcp-form').onsubmit=handle(async e=>{e.preventDefault();await action('extension-save',{Extension:{Kind:'mcp',Name:$('mcp-name').value,Endpoint:$('mcp-url').value}});e.target.reset();renderExtensions();notify('MCP 服务已添加');});

$('router').onchange=$('introductions').onchange=handle(async()=>{await action('network',{Allow:$('router').checked,Shared:$('introductions').checked});notify('已保存网络设置')});

function renderSchedules(box){
 const section=node('details',undefined,'schedules'),label=node('summary','定时任务'+(agent.Schedules.length?'（'+agent.Schedules.length+'）':''));section.append(label);
 const form=node('form'),target=node('select'),time=node('input'),input=node('textarea');time.type='time';time.value='09:00';time.required=input.required=true;input.placeholder='每天要执行的任务';input.setAttribute('aria-label','任务说明');time.setAttribute('aria-label','每日执行时间');target.setAttribute('aria-label','执行设备');
 for(const d of [devices.Local,...devices.Peers.filter(p=>agent.Sharing[p.ID])])target.add(new Option(d.Name,d.ID));
 const submit=node('button','保存定时任务','primary');form.append(input,target,time,submit);section.append(form,node('p','按这台电脑的本地时间，每天一次。当天休眠错过的任务会在应用恢复后补做。','soft'));
 form.onsubmit=handle(async e=>{e.preventDefault();await action('schedule-add',{Schedule:{Text:input.value,At:time.value,Target:target.value}});notify('已保存定时任务')});
 for(const rule of agent.Schedules){const row=node('div',undefined,'card');row.append(node('strong',title(rule.Text)),node('p',rule.At+' · '+who(rule.Target)+' · '+(rule.Enabled?'已启用':'已暂停'),'soft'),button(rule.Enabled?'暂停':'启用',()=>action('schedule-toggle',{Schedule:{ID:rule.ID,Enabled:!rule.Enabled}})),button('移除',()=>action('schedule-remove',{Schedule:{ID:rule.ID}})));section.append(row)}
 box.append(section);
}
$('restore-backup').onchange=handle(async()=>{const file=$('restore-backup').files[0];if(!file)return;try{
 if(file.size>384*1024*1024)throw Error('此备份超过 384 MiB 导入上限');
 let data=JSON.parse(await file.text());if(data.Format==='MeshDSH-AES-GCM-1')data=await openBackup(data,$('backup-key').value);
 const backup=data.Workspace||data;if(!Array.isArray(backup.Turns)||!Array.isArray(backup.Memories))throw Error('请选择 Mesh DSH 工作区备份');
 let count=0;
 for(const [field,rows] of [['Turns',backup.Turns],['Memories',backup.Memories],['Reports',data.Reports||[]]]){
  for(let i=0;i<rows.length;i+=32){
   const part={Turns:[],Memories:[],Archived:{}};if(field!=='Reports')part[field]=rows.slice(i,i+32);
   const values={Backup:part,Reports:field==='Reports'?rows.slice(i,i+32):[]};count+=await action('import',values);
  }
 }
 count+=await action('import',{Backup:{Turns:[],Memories:[],Archived:backup.Archived||{},Name:backup.Name,Profile:backup.Profile}});notify('已导入 '+count+' 条工作区记录。');$('backup-key').value='';
 }finally{$('restore-backup').value='';}});
function b64(bytes){const pieces=[];for(let i=0;i<bytes.length;i+=24576)pieces.push(btoa(String.fromCharCode(...bytes.subarray(i,i+24576))));return pieces.join('')}
function unb64(value){return Uint8Array.from(atob(value),c=>c.charCodeAt(0))}
async function backupKey(pass,salt){
 const key=await crypto.subtle.importKey('raw',new TextEncoder().encode(pass),'PBKDF2',false,['deriveKey']);
 return crypto.subtle.deriveKey({name:'PBKDF2',salt,iterations:310000,hash:'SHA-256'},key,{name:'AES-GCM',length:256},false,['encrypt','decrypt']);
}
async function sealBackup(data,pass){
 const salt=crypto.getRandomValues(new Uint8Array(16)),iv=crypto.getRandomValues(new Uint8Array(12));
 const cipher=await crypto.subtle.encrypt({name:'AES-GCM',iv},await backupKey(pass,salt),new TextEncoder().encode(JSON.stringify(data)));
 return {Format:'MeshDSH-AES-GCM-1',Salt:b64(salt),IV:b64(iv),Content:b64(new Uint8Array(cipher))};
}
async function openBackup(data,pass){
 if(!pass)throw Error('请先填写此备份的密码');try{const salt=unb64(data.Salt),iv=unb64(data.IV);if(salt.length!==16||iv.length!==12)throw Error();
 const plain=await crypto.subtle.decrypt({name:'AES-GCM',iv},await backupKey(pass,salt),unb64(data.Content));return JSON.parse(new TextDecoder().decode(plain));
 }catch{throw Error('备份密码不正确或文件已损坏')}
}

function remoteNote(id){
 const name=who(id),cap=agent.Capabilities[id];
 if(!agent.Online[id])return name+' 当前离线，重新连接后自动同步。';
 if(!cap?.Allow)return '请在 '+name+' 的设备授权中，允许这台电脑发起任务。';
 if(!cap.Ready)return name+' 已在线，等待它配置可用模型。';
 return name+' 已就绪 · '+cap.Model;
}
function queueNote(e){
 if(e.Target===autoID)return agent.Coordination||'正在等待协同设备。';
 if(e.Target!==devices.Local.ID&&e.Author===devices.Local.ID)return remoteNote(e.Target);
 if(e.Target===devices.Local.ID){
   if(!agent.Model.Model)return '请在设置中连接本机模型。';
   if(e.Author!==devices.Local.ID&&!agent.Grants[e.Author])return '需要在设备授权中允许 '+who(e.Author)+' 发起任务。';
   if(agent.RunsToday>=(agent.Model.DailyRuns||100))return '今天的模型任务额度已用完，额度会在本机午夜恢复。';
 }
 return '等待执行位置或前一步结果。';
}

function renderWorkflow(box){
 const targets=[devices.Local,...devices.Peers.filter(p=>agent.Sharing[p.ID])];
 if(targets.length<2)return;
 const section=node('details',undefined,'schedules'),form=node('form'),input=node('textarea'),summary=node('select');
 section.append(node('summary','多设备协作'));input.placeholder='要让各台电脑分别完成什么工作？';input.required=true;input.maxLength=2500;input.setAttribute('aria-label','协作任务说明');form.append(input);
 const choices=[];
 for(const d of targets){const label=node('label'),check=node('input');check.type='checkbox';check.checked=choices.length<2;choices.push([d,check]);label.append(check,document.createTextNode(d.Name));form.append(label);summary.add(new Option(d.Name,d.ID))}
 const label=node('label','汇总设备 ');label.append(summary);form.append(label,node('button','开始协作','primary'));section.append(form);box.append(section);
 form.onsubmit=handle(async e=>{e.preventDefault();const selected=choices.filter(([,c])=>c.checked);if(selected.length<2||selected.length>7)throw Error('请选择 2 至 7 台电脑');
  const steps=selected.map(([d])=>({Target:d.ID,Text:input.value,After:[]}));
  steps.push({Target:summary.value,Text:'汇总各台设备的结果，注明来源、差异与未核实事项。',After:steps.map((_,i)=>i)});
  const chat=uid();await action('workflow',{ID:uid(),Thread:chat,Steps:steps});chooseThread(chat);
 });
}
