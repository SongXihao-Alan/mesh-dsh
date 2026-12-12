// Run against the packaged program. Every profile, fixture and HTTP listener is local and temporary.
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {randomUUID} from 'node:crypto';
import {readFile,writeFile,mkdir,mkdtemp,rm} from 'node:fs/promises';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {resolve,join} from 'node:path';
import {setTimeout as sleep} from 'node:timers/promises';

const binary=resolve(process.argv[2]||'mesh');
const root=await mkdtemp(join(tmpdir(),'mesh-acceptance-'));
const children=new Set(),requests=[];
const id=()=>randomUUID().replaceAll('-','');
const fixture=createServer(async(req,res)=>{
  try{
    assert.equal(req.url,'/v1/chat/completions');
    const parts=[];for await(const part of req)parts.push(part);
    const q=JSON.parse(Buffer.concat(parts));requests.push(q);
    const names=(q.tools||[]).map(t=>t.function.name);
    assert(!names.some(n=>/bash|pwsh|working_directory/.test(n)));
    const input=q.messages.filter(m=>m.role==='user').map(m=>JSON.stringify(m.content)).join(' ');
    const observation=q.messages.findLast(m=>m.role==='tool');
    const askTool=input.includes('sales.csv')&&!input.includes('接着写')&&!observation;
    if(askTool)assert(names.includes('mcp__workspace__csv_summary'),JSON.stringify(names));
    const result=observation?JSON.stringify(observation.content):'';
    if(observation)assert(result.includes('总和 37'),result);
    const text=input.includes('汇聚两端')?(assert(input.includes('甲31')&&input.includes('乙29')),'共同结果60'):input.includes('独立计算甲')?'甲31':input.includes('独立计算乙')?'乙29':input.includes('接着写')?'已依据前文的总和 37 继续。':observation?'查阅 sales.csv，金额总和 37。':'已处理。';
    const delta=askTool?{role:'assistant',tool_calls:[{index:0,id:'call_report',type:'function',function:{name:'mcp__workspace__csv_summary',arguments:'{"path":"sales.csv","column":"amount"}'}}]}:{role:'assistant',content:text};
    res.writeHead(200,{'Content-Type':'text/event-stream'});
    for(const [d,reason] of [[delta,null],[{},askTool?'tool_calls':'stop']]){
      res.write('data: '+JSON.stringify({id:'chatcmpl-local',object:'chat.completion.chunk',created:1,model:'fixture',choices:[{index:0,delta:d,finish_reason:reason}]})+'\n\n');
    }
    res.end('data: [DONE]\n\n');
  }catch(e){console.error('fixture',e.message);res.writeHead(500);res.end('fixture assertion failed')}
});
await new Promise(r=>fixture.listen(0,'127.0.0.1',r));
const endpoint='http://127.0.0.1:'+fixture.address().port+'/v1';
async function wait(fn,label,ms=45000){
  const end=Date.now()+ms;let last;
  while(Date.now()<end){try{let v=await fn();if(v)return v}catch(e){if(e.fatal)throw e;last=e}await sleep(150)}
  throw Error(label+' timed out'+(last?': '+last.message:''));
}
async function start(name,port=0){
  const dir=join(root,name),child=spawn(binary,['serve','--headless','--data',dir,'--name',name,'--listen','127.0.0.1:'+port],{stdio:['ignore','ignore','pipe']});children.add(child);
  let err='';child.stderr.on('data',v=>err+=v);child.on('exit',()=>children.delete(child));
  const ctl=await wait(async()=>{if(child.exitCode!==null)throw Error('program exited '+err);const c=JSON.parse(await readFile(join(dir,'control.json'),'utf8'));const r=await fetch(c.URL+'/state',{headers:{'X-Mesh-Token':c.Token}});return r.ok&&c},'start '+name);
  async function request(path,body) {const r=await fetch(ctl.URL+path,{method:body===undefined?'GET':'POST',headers:{'X-Mesh-Token':ctl.Token},body:body===undefined?undefined:JSON.stringify(body)});if(!r.ok)throw Error(path+': '+await r.text());return r.json()}
  const state=await request('/state');
  return {name,child,id:state.Local.ID,port:Number(state.Local.Addresses[0].split(':').pop()),ctl,request,agent:(op,data)=>request('/agent?op='+op,data),pair:(op,data={})=>request('/action?op='+op,data),space:()=>request('/agent')};
}
async function pair(a,b){
  await a.pair('invite');const card=(await a.request('/state')).Invite;
  await b.pair('join',{Card:card});await wait(async()=>(await a.request('/state')).Pending?.ID===b.id,'pair request');
  await a.pair('approve',{ID:b.id});await wait(async()=>(await b.request('/state')).Peers.some(p=>p.ID===a.id),'pair completion');
}
async function stop(d){const end=new Promise(r=>d.child.once('exit',r));await d.pair('quit');await end;}
async function done(d,task){return wait(async()=>{
  const t=(await d.space()).Data.Turns.find(t=>t.Ask.ID===task);
  if(t?.Status==='failed')throw Object.assign(Error(t.Reason),{fatal:true});return t?.Status==='done'&&t;
},d.name+' result',70000)}
try{
  const a=await start('上海'),b=await start('北京');let c=await start('深圳');
  await Promise.all([a,b,c].map(d=>d.agent('network',{Shared:true,Allow:false})));
  await pair(a,b);await pair(a,c);
  await wait(async()=>(await b.request('/state')).Peers.some(p=>p.ID===c.id)&&(await c.request('/state')).Peers.some(p=>p.ID===b.id),'pinned direct members introduced through a');
  assert.equal((await a.space()).ID,(await c.space()).ID);
  const library=join(root,'tables');await mkdir(library);await writeFile(join(library,'sales.csv'),'amount\n12\n25\n');
  const model={Provider:'compatible',Model:'fixture',Endpoint:endpoint,MaxTokens:1024};
  await b.agent('model',{Model:model});await c.agent('model',{Model:model});
  await b.agent('tools',{Library:library,Parallel:2});
  await a.agent('remember',{Text:'报告使用人民币。'});
  const profile={Style:'precise',Character:'区分事实和推断',Work:'报告注明数据来源'};
  await a.agent('profile',{Part:'character',Name:'澄明',Profile:profile});
  await c.agent('profile',{Part:'work',Profile:{Work:profile.Work}});
  await wait(async()=>(await Promise.all([a,b,c].map(d=>d.space()))).every(x=>x.Data.Name==='澄明'&&x.Data.Profile.Character===profile.Character&&x.Data.Profile.Work===profile.Work),'profile convergence');
  const thread=id(),task=id();
  await a.agent('ask',{ID:task,Thread:thread,Target:b.id,Text:'请统计 sales.csv 的 amount 列。'});
  await wait(async()=>(await b.space()).Data.Turns.some(t=>t.Ask.ID===task),'request copied');
  assert.equal(requests.length,0,'ungranted remote job executed');
  await b.agent('grant',{ID:a.id,Shared:true,Allow:true});
  const t=await done(c,task);assert(t.Answer.includes('总和 37'));assert(t.Traces.some(x=>x.includes('csv_summary')));
  assert(requests.some(q=>Object.values(profile).slice(1).every(v=>JSON.stringify(q.messages).includes(v))&&JSON.stringify(q.messages).includes('严谨审慎')),'remote model missing shared profile');
  const memory=(await c.space()).Data.Memories;assert(memory.some(m=>m.Text.includes('人民币')));
  console.log('PASS three real processes; paired once; consent enforced; official DSH runs a real CSV tool on Beijing; Shenzhen retains result and memory.');
  const old=c;await stop(c);c=await start('深圳',old.port);assert.equal(c.id,old.id);assert.deepEqual((await c.space()).Data.Profile,profile);
  await c.agent('extension-save',{Extension:{Kind:'skill',Name:'money-report',Content:'---\nname: money-report\ndescription: Report currency.\n---\n报告金额使用四位小数。'}});
  const next=id();await c.agent('ask',{ID:next,Thread:thread,Parent:task,Target:c.id,Text:'/money-report 接着写一句结论。'});
  const result=await done(a,next);assert(result.Answer.includes('37'));assert(JSON.stringify(requests.at(-1).messages).includes(profile.Work));
  assert(requests.some(q=>JSON.stringify(q.messages).includes('金额总和 37')&&JSON.stringify(q.messages).includes('接着写')&&JSON.stringify(q.messages).includes('人民币')));
  assert(requests.some(q=>JSON.stringify(q.messages).includes('报告金额使用四位小数。')),'official DSH did not load SKILL.md');
  console.log('PASS isolated DSH skill loading, restart, cross-device continuation and original context delivered to the model.');
  await Promise.all([a,b,c].map(d=>d.agent('coordinate',{})));
  await c.agent('grant',{ID:a.id,Shared:true,Allow:true});
  const shared=id(),n=requests.length;
  await a.agent('ask',{ID:shared,Thread:id(),Target:'0'.repeat(64),Text:'协同执行一项纯对话任务。'});
  const decided=await done(a,shared);assert.equal(decided.Answer,'已处理。');assert([b.id,c.id].includes(decided.Executor));assert.equal(requests.length,n+1,'two devices ran the same lease');
  console.log('PASS majority-assigned model job; one executor, one model call, committed response returned to the requester.');
  const flow=id(),operation={ID:id(),Thread:flow,Steps:[{Text:'独立计算甲',Target:b.id,After:[]},{Text:'独立计算乙',Target:c.id,After:[]},{Text:'汇聚两端',Target:b.id,After:[0,1]}]};
  await a.agent('workflow',operation);await a.agent('workflow',operation);
  const steps=(await a.space()).Data.Turns.filter(t=>t.Ask.Thread===flow);assert.equal(steps.length,3);
  const combined=await done(c,steps.find(t=>t.Ask.Step===3).Ask.ID);assert.equal(combined.Answer,'共同结果60');
  console.log('PASS a single durable graph dispatched two independent steps to separate devices, waited for both, and delivered both outputs to the summarizing model.');
  if(process.env.MESH_REAL_ENDPOINT){
    const u=new URL(process.env.MESH_REAL_ENDPOINT);assert.equal(u.hostname,'127.0.0.1');
    const real={Provider:'compatible',Model:process.env.MESH_REAL_MODEL||'default_model',Endpoint:u.href,MaxTokens:512};
    await b.agent('model',{Model:real});await c.agent('model',{Model:real});
    const realThread=id(),first=id(),second=id();
    await a.agent('ask',{ID:first,Thread:realThread,Target:b.id,Text:'使用 csv_summary 工具，计算 sales.csv 的 amount 列合计。回答数值和币种。'});
    const report=await done(c,first);assert.match(report.Answer,/37/);assert(report.Traces?.some(t=>t.includes('csv_summary')));
    await c.agent('ask',{ID:second,Thread:realThread,Parent:first,Target:c.id,Text:'根据前文简述销售总额和币种。'});
    const continued=await done(a,second);assert.match(continued.Answer,/37/);assert.match(continued.Answer,/人民币|CNY|RMB|元/i);
    console.log('PASS real model across three independent app processes: '+continued.Answer);
  }
  const all=(await a.space()).Data.Turns;assert.equal(all.filter(x=>x.Ask.ID===task).length,1);
  await Promise.all([stop(a),stop(b),stop(c)]);
}finally{
  await Promise.all([...children].map(p=>new Promise(r=>{p.once('exit',r);p.kill('SIGKILL')})));
  await new Promise(r=>fixture.close(r));await rm(root,{recursive:true,force:true,maxRetries:4});
}
