// Run a desktop journey against an isolated Mesh profile and a real local model endpoint.
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {mkdtemp,mkdir,readFile,rm,writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {resolve,join} from 'node:path';
import {setTimeout as sleep} from 'node:timers/promises';
const [program,endpoint,model]=process.argv.slice(2);
if(!program||!endpoint||!model)throw Error('node tools/browser.mjs PROGRAM LOCAL_ENDPOINT MODEL');
assert.equal(new URL(endpoint).hostname,'127.0.0.1');
const root=await mkdtemp(join(tmpdir(),'mesh-ui-')),children=new Set();
function start(program,args){const child=spawn(program,args,{stdio:'ignore'});children.add(child);child.on('exit',()=>children.delete(child));return child}
async function wait(fn,label,ms=30000){const end=Date.now()+ms;let last;while(Date.now()<end){try{const v=await fn();if(v)return v}catch(e){last=e}await sleep(120)}throw Error(label+' timed out '+(last?.message||''))}
let ws;
try{
  start(resolve(program),['serve','--data',join(root,'profile'),'--name','测试电脑','--listen','127.0.0.1:0','--headless']);
  const ctl=await wait(async()=>JSON.parse(await readFile(join(root,'profile','control.json'),'utf8')),'app startup');
  const browser=process.env.CHROME||'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
  start(browser,['--headless','--no-first-run','--no-default-browser-check','--disable-sync','--disable-extensions','--disable-background-networking','--disable-component-update','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost','--user-data-dir='+join(root,'chrome'),'--remote-debugging-port=0','about:blank']);
  const cdp=await wait(async()=>(await readFile(join(root,'chrome','DevToolsActivePort'),'utf8')).split('\n')[0],'browser startup');
  const page=await wait(async()=>(await(await fetch('http://127.0.0.1:'+cdp+'/json/list')).json()).find(p=>p.type==='page'),'browser page');
  ws=new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((ok,fail)=>{ws.onopen=ok;ws.onerror=fail});
  const pending=new Map();let sequence=0;const errors=[];
  ws.onmessage=({data})=>{const m=JSON.parse(data);if(m.method==='Runtime.exceptionThrown')errors.push(m.params.exceptionDetails.text);if(m.id){const [ok,fail]=pending.get(m.id);pending.delete(m.id);m.error?fail(Error(m.error.message)):ok(m.result)}};
  function send(method,params={}){return new Promise((ok,fail)=>{const id=++sequence;pending.set(id,[ok,fail]);ws.send(JSON.stringify({id,method,params}))})}
  async function js(expression){const m=await send('Runtime.evaluate',{expression,returnByValue:true,awaitPromise:true});if(m.exceptionDetails)throw Error(m.exceptionDetails.exception?.description||m.exceptionDetails.text);return m.result.value}
  await send('Runtime.enable');await send('Page.enable');await send('Emulation.setDeviceMetricsOverride',{width:1220,height:810,deviceScaleFactor:1,mobile:false});
  await send('Page.navigate',{url:ctl.URL+'/#'+ctl.Token});
  await wait(()=>js("document.getElementById('device-name')?.textContent==='测试电脑'"),'authenticated home');
  const screenshot=async(name)=>{if(process.env.MESH_SHOTS){await sleep(250);const {data}=await send('Page.captureScreenshot',{format:'png'});await writeFile(join(process.env.MESH_SHOTS,name+'.png'),Buffer.from(data,'base64'))}};
  await screenshot('home');
  await js("document.getElementById('quick-profile').click();document.getElementById('persona').value='澄明';document.querySelector('input[value=precise]').click();document.getElementById('character').value='表达清楚，主动说明不确定的地方。';document.getElementById('character-form').requestSubmit()");
  await wait(()=>js("document.getElementById('profile-title').textContent==='澄明'"),'save character');
  if(process.env.MESH_SHOTS)await wait(()=>js("document.getElementById('notice').hidden"),'saved feedback clears');await screenshot('profile');
  await js("document.querySelector('[data-profile-tab=work]').click();document.getElementById('work-preference').value='先给结论，再给依据。';document.getElementById('work-preference').dispatchEvent(new Event('input',{bubbles:true}))");
  await sleep(1700);assert.equal(await js("document.getElementById('work-preference').value"),'先给结论，再给依据。');
  await js("document.getElementById('work-form').requestSubmit()");await wait(()=>js("agent.Data.Profile.Work==='先给结论，再给依据。'"),'save work preference');
  await js("document.getElementById('new-chat').click();document.getElementById('prompt').value='记住：项目代号是山岚';document.getElementById('composer').requestSubmit()");
  await wait(()=>js("agent.Data.Memories.some(m=>m.Text==='项目代号是山岚')"),'remember command');
  await send('Emulation.setEmulatedMedia',{features:[{name:'prefers-color-scheme',value:'dark'},{name:'prefers-reduced-motion',value:'reduce'}]});
  await wait(()=>js("matchMedia('(prefers-color-scheme: dark)').matches"),'dark appearance');await screenshot('dark');
  await send('Emulation.setEmulatedMedia',{features:[{name:'prefers-color-scheme',value:'light'}]});

  await js("document.getElementById('connect-model').click();document.getElementById('provider').value='compatible';document.getElementById('provider').dispatchEvent(new Event('change'))");
  assert(await js("!document.querySelector('.model-limits').open&&document.querySelector('#model-form .primary').getBoundingClientRect().bottom<=document.getElementById('prefs').getBoundingClientRect().bottom"),'save model is visible without scrolling');await screenshot('settings');
  await js("document.getElementById('endpoint').value="+JSON.stringify(endpoint)+";document.getElementById('model').value="+JSON.stringify(model)+";document.getElementById('max-tokens').value='160';document.getElementById('model-form').requestSubmit()");
  await wait(()=>js("!document.getElementById('prefs').open"),'model saved');
  await js("document.getElementById('prompt').value='Calculate 19 plus 23. Reply only with the resulting number.';document.getElementById('composer').requestSubmit()");
  const answer=await wait(()=>js("document.querySelector('article .entry-meta')?.textContent.includes('已完成')&&document.querySelector('article .reply')?.textContent"),'answer from local model',115000);
  assert.match(answer,/42/);await screenshot('conversation');
  await js("document.getElementById('new-chat').click();document.getElementById('prompt').value='我之前保存的项目代号是什么？只回答代号。';document.getElementById('composer').requestSubmit()");
  const remembered=await wait(()=>js("document.querySelector('article .entry-meta')?.textContent.includes('已完成')&&document.querySelector('article .reply')?.textContent"),'recall in new conversation',115000);
  assert.match(remembered,/山岚/);
  const library=join(root,'reports');await mkdir(library);await writeFile(join(library,'sales.csv'),'amount\n12\n25\n');
  await js("document.getElementById('settings').click();document.querySelector('[data-tab=access]').click();document.getElementById('library').value="+JSON.stringify(library)+";document.getElementById('tools-form').requestSubmit()");
  await wait(()=>js("document.getElementById('prefs-status').textContent.includes('已保存工具')"),'library saved');
  await js("document.getElementById('prefs').close();document.getElementById('new-chat').click();document.getElementById('prompt').value='Use the csv_summary tool on sales.csv, column amount. What is the sum? Reply with a number.';document.getElementById('composer').requestSubmit()");
  const report=await wait(()=>js("document.querySelector('article .entry-meta')?.textContent.includes('已完成')&&document.querySelector('article .reply')?.textContent"),'real local model choosing CSV tool',115000);
  assert.match(report,/37/);assert(await js("document.getElementById('messages').textContent.includes('csv_summary')"));await screenshot('report');
  await js("document.querySelector('[data-view=memory]').click();const f=document.querySelector('#section-content form');f.querySelector('input').value='报告用人民币';f.requestSubmit()");
  await wait(()=>js("document.getElementById('section-content').textContent.includes('报告用人民币')"),'memory');
  await js("document.querySelector('.memory-row button').click();const ed=document.querySelector('.memory-editor');ed.querySelector('textarea').value='报告按人民币结算';ed.requestSubmit()");
  await wait(()=>js("agent.Data.Memories.some(m=>m.Text==='报告按人民币结算')"),'memory edit');await screenshot('memory');
  await js("document.querySelector('[data-view=tasks]').click()");await screenshot('tasks');
  await js("document.querySelector('#section-content .card button').click();document.getElementById('archive-chat').click()");
  await wait(()=>js("document.getElementById('archive-chat').textContent==='恢复会话'"),'archive');
  await send('Emulation.setDeviceMetricsOverride',{width:390,height:820,deviceScaleFactor:1,mobile:true});
  await js("document.getElementById('new-chat').click()");await sleep(250);await screenshot('mobile');
  assert(await js('document.documentElement.scrollWidth<=innerWidth'));await js("document.getElementById('open-nav').click()");assert(await js("document.querySelector('aside').classList.contains('open')"));
  await js("document.querySelector('a[href=\"/files\"]').click()");
  await wait(()=>js("document.getElementById('self')?.textContent.includes('测试电脑')"),'file workspace');
  assert(await js('document.documentElement.scrollWidth<=innerWidth'));await screenshot('files');
  await js("document.querySelector('a[href=\"/\"]').click()");await wait(()=>js("document.getElementById('device-name')?.textContent==='测试电脑'"),'return to agent');
  const cryptoOK=await js("(async()=>{const data=await action('backup'),encrypted=await sealBackup(data,'test-passphrase'),again=await openBackup(encrypted,'test-passphrase');let rejected=false;try{await openBackup(encrypted,'incorrect')}catch{rejected=true};return rejected&&encrypted.Format==='MeshDSH-AES-GCM-1'&&JSON.stringify(data)===JSON.stringify(again)&&again.Workspace.Memories.length>0&&again.Workspace.Profile.Style==='precise'&&again.Workspace.Profile.Work==='先给结论，再给依据。'})()");
  assert(cryptoOK,'encrypted backup, profile and incorrect password check');assert.deepEqual(errors,[]);console.log('PASS real local inference through Chrome and DSH: '+answer+'; real CSV tool returned '+report+'; a separate conversation recalled '+remembered+'; shared personality, memory editing, encrypted backup and compact navigation.');
}finally{
  ws?.close();await Promise.all([...children].map(c=>new Promise(r=>{c.once('exit',r);c.kill('SIGKILL')})));await rm(root,{recursive:true,force:true,maxRetries:8,retryDelay:150});
}
