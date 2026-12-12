// Exercise the packaged program with independent temporary market identities over TLS.
// MARKET_WAN_* enables real generation, same-step resume, and delivery.
import assert from 'node:assert/strict';
import {randomBytes} from 'node:crypto';
import { spawn } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { resolve, join } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';

const bin = resolve(process.argv[2]),
  env = process.env;
const root = await mkdtemp(join(tmpdir(), 'mesh-open-market-'));
const children = new Set();
const seedFile=join(root,'seed');
let seedAddress,seedProcess;
async function startSeed(){
  seedProcess=spawn(env.GO||'go',['test','./cmd/mesh','-run','^TestAcceptanceDiscoveryHost$','-count=1','-timeout','26m'],{env:{...env,MESH_ACCEPTANCE_SEED:seedFile},stdio:['ignore','ignore','inherit']});
  return wait(async()=>{
    if(seedProcess.exitCode!==null)throw Error('Local DHT seed failed');
    try{return (await readFile(seedFile,'utf8'))||false}catch{return false}
  },'start local DHT bootstrapper',120000);
}
async function wait(fn, label, ms = 45000) {
  const end = Date.now() + ms;
  let value;
  while (Date.now() < end) {
    value = await fn();
    if (value) return value;
    await sleep(180);
  }
  throw Error('Timeout: ' + label);
}
async function start(name) {
  const dir = join(root, name);
  const p = spawn(
    bin,
    [
      'serve',
      '--headless',
      '--data',
      dir,
      '--listen',
      '127.0.0.1:0',
      '--name',
      name,
    ],
    {
      stdio: 'ignore',
      env: {
        ...process.env,
        MESH_TRIAL_VAULT_SECRET: randomBytes(32).toString('hex'),
        MESH_MARKET_BOOTSTRAP: seedAddress,
        MESH_MARKET_NO_MDNS: '1',
      },
    },
  );
  children.add(p);
  p.once('exit', () => children.delete(p));
  const c = await wait(async () => {
    try {
      return JSON.parse(await readFile(join(dir, 'control.json'), 'utf8'));
    } catch {
      return false;
    }
  }, name);
  async function req(path, body, raw = false) {
    const opt = { headers: { 'X-Mesh-Token': c.Token } };
    if (body !== undefined) {
      opt.method = 'POST';
      opt.body = body instanceof FormData ? body : JSON.stringify(body);
    }
    const res = await fetch(c.URL + path, opt);
    if (!res.ok) throw Error(path + ' ' + (await res.text()).trim());
    return raw ? Buffer.from(await res.arrayBuffer()) : res.json();
  }
  const op = (name, body) => req('/market-api?op=' + name, body);
  const state = () => req('/market-api');
  const lookup = async (id) => (await state()).Orders.find((o) => o.ID === id);
  const who = await state();
  return { name, p, req, op, state, lookup, id: who.Self, card: who.Card };
}
const ident = (o) => ({
  ID: o.ID,
  Owner: o.Owner,
  Revision: o.Revision,
  Attempt: o.Attempt,
});
const take = (node, o) => node.op('take', { ...ident(o), Hours: 2 });
async function published(p, k, title, brief) {
  return p.op('publish', {
    Kind: k,
    Title: title,
    Brief: brief,
    BudgetCents: 0,
  });
}
async function download(n, o, slot) {
  return n.req(
    '/market-api?op=download&id=' +
      o.ID +
      '&owner=' +
      o.Owner +
      '&slot=' +
      slot,
    undefined,
    true,
  );
}
async function result(p, w, id, ms) {
  return wait(
    async () => {
      const s = await w.state();
      if (s.Runner?.ID === id && s.Runner.Phase === 'error')
        throw Error(s.Runner.Detail);
      const o = await p.lookup(id);
      return o.Status === 'review' && o;
    },
    'result',
    ms,
  );
}
async function pairTrusted(owner,worker){
  await owner.req('/action?op=invite',{});
  const card=(await owner.req('/state')).Invite;
  await worker.req('/action?op=join',{Card:card});
  await wait(async()=>(await owner.req('/state')).Pending?.ID===worker.id,'private invitation');
  await owner.req('/action?op=approve',{ID:worker.id});
  await wait(async()=>(await owner.state()).Trusted.some(n=>n.ID===worker.id),'trusted worker');
}
async function privateVideo(a,b,c){
  // All peers were strangers in the public workflow. Only B is now trusted.
  await pairTrusted(a,b);
  const o=await a.op('publish',{Kind:'video',Title:'私密片名',Brief:'私密提示和验收条件',Confidential:true,Allowed:[b.id]});
  const visible=await wait(async()=>{const q=await b.lookup(o.ID);return q?.Status==='open'&&q},'trusted listing');
  assert.notEqual(visible.Brief,o.Brief);
  assert.equal(await c.lookup(o.ID),undefined);
  await assert.rejects(()=>take(c,o));
  const first=await take(b,o);
  assert.equal(first.Brief,o.Brief);
  await b.op('release',ident(first));
  const reopened=await a.lookup(o.ID);
  await assert.rejects(()=>take(c,reopened));
  const allowed=await take(b,reopened);assert.equal(allowed.Attempt,2);
  await b.op('release',ident(allowed));
  await a.op('cancel',ident(await a.lookup(o.ID)));
  console.log('PASS confidential title omitted for stranger, trusted-only claims and handoff enforced over TLS');
}
async function realVideo(a, b, c) {
  for (const n of [b, c]) {
    const s = (await n.state()).Settings;
    Object.assign(s, {
      Python: env.MARKET_WAN_PYTHON,
      Weights: env.MARKET_WAN_WEIGHTS,
      Source: env.MARKET_WAN_SOURCE,
    });
    await n.op('settings', { Settings: s });
  }
  const o = await published(
    a,
    'video',
    '湖上帆船',
    'A small red sailboat with a white triangular sail glides slowly across a calm blue lake. Green hills in the distance, gentle ripples, a steady camera, natural daylight.',
  );
  const job = await take(b, o);
  await b.op('run', ident(job));
  await wait(
    async () => {
      const r = (await b.state()).Runner;
      if (r?.Phase === 'error') throw Error(r.Detail);
      return r?.Step >= 2;
    },
    'video step 2',
    240000,
  );
  await c.op('offer', { Hours: 1, Kinds: ['video'] });
  const handoffStart = Date.now();
  await b.op('reclaim', ident(job));
  const resumed = await wait(
    async () => {
      const r = (await b.state()).Runner;
      if (r?.Phase === 'error') throw Error(r.Detail);
      const v = await a.lookup(o.ID);
      return v.Attempt === 2 && v.Checkpoint && v.Worker === c.id && v;
    },
    'automatic handoff',
    240000,
  );
  console.log(
    'PASS market checkpoint and automatic takeover',
    resumed.Checkpoint.Size,
    'bytes',
  );
  const checkpoint = await download(c, resumed, 'checkpoint');
  const headerSize = Number(checkpoint.readBigUInt64LE(0));
  const metadata = JSON.parse(
    checkpoint.subarray(8, 8 + headerSize).toString(),
  ).__metadata__;
  const savedStep = JSON.parse(metadata.state).steps_done;
  const runner = await wait(
    async () => {
      const r = (await c.state()).Runner;
      if (r?.Phase === 'error') throw Error(r.Detail);
      return r?.ResumedFrom && r;
    },
    'receiver loaded checkpoint',
    240000,
  );
  assert.equal(runner.ResumedFrom, savedStep);
  assert(savedStep >= 2 && savedStep < 16);
  console.log(
    'PASS receiver resumed at step',
    savedStep + 1,
    'of 16 in',
    ((Date.now() - handoffStart) / 1000).toFixed(1),
    'seconds since reclaim',
  );
  const delivered = await result(a, c, o.ID, 650000);
  const bytes = await download(a, delivered, 'result');
  assert.equal(bytes.subarray(4, 8).toString(), 'ftyp');
  await a.op('accept', ident(delivered));
  if (env.MARKET_VIDEO_EVIDENCE)
    await writeFile(env.MARKET_VIDEO_EVIDENCE, bytes);
  console.log(
    'PASS another market identity resumed and delivered MP4',
    bytes.length,
    'bytes',
  );
}
try {
  seedAddress=await startSeed();
  const [a, b, c] = await Promise.all(
    ['发布节点', '执行节点', '独立节点'].map(start),
  );
  await Promise.all([a,b,c].map(n=>n.op('enter',{})));
  const old=await published(a,'video','并发视频','非公开内容-青草上的鹿');
  await wait(async()=> (await Promise.all([b,c].map(async n=>(await n.state()).Nodes.some(p=>p.ID===a.id && p.Seen)))).every(Boolean),'automatically discover publisher',120000);
  for (const n of [a, b, c])
    assert.equal((await n.req('/state')).Peers.length, 0);
  console.log(
    'PASS three public identities discovered without private pairing',
  );
  await assert.rejects(()=>published(a,'code','代码','不能执行'));
  await assert.rejects(()=>a.op('publish',{Kind:'video',BudgetCents:1,Title:'计费',Brief:'公测'}));
  const race = await Promise.allSettled([take(b, old), take(c, old)]);
  assert.equal(race.filter((r) => r.status === 'fulfilled').length, 1);
  const winner = race[0].status === 'fulfilled' ? b : c,
    other = winner === b ? c : b;
  const first = await a.lookup(old.ID);
  await winner.op('release', ident(first));
  const reopened = await a.lookup(old.ID);
  const second = await take(other, reopened);
  assert.notEqual(first.Attempt, second.Attempt);
  const late = new FormData();
  late.set('order', JSON.stringify(ident(first)));
  late.set('file', new Blob(['stale']), 'old.txt');
  await assert.rejects(() => winner.op('deliver', late));
  console.log('PASS exclusive claim and stale worker fenced');
  const good = await readFile(new URL('../docs/evidence/wan-resume/resumed.mp4',import.meta.url));
  const file=new FormData();
  file.set('order',JSON.stringify(ident(second)));
  file.set('file',new Blob([good]),'video.mp4');
  const reviewed=await other.op('deliver',file);
  assert.equal(reviewed.Status,'review');
  assert.deepEqual(await download(a,reviewed,'result'),good);
  const reopenedForReview=await a.op('revise',ident(reviewed));
  const retaken=await take(other,reopenedForReview);
  file.set('order',JSON.stringify(ident(retaken)));
  await a.op('accept',ident(await other.op('deliver',file)));
  console.log('PASS verified MP4 delivery, encrypted download, revision and acceptance');
  if (env.MARKET_WAN_PYTHON) await realVideo(a, b, c);
  await privateVideo(a,b,c);
  console.log('PASS marketplace acceptance');
} finally {
  await rm(seedFile,{force:true});
  if(seedProcess && seedProcess.exitCode===null){
    await Promise.race([new Promise(r=>seedProcess.once('exit',r)),sleep(1500)]);
    if(seedProcess.exitCode===null)seedProcess.kill('SIGTERM');
  }
  const exits = [...children].map(
    (p) =>
      new Promise((resolve) => {
        p.once('exit', resolve);
        p.kill('SIGINT');
      }),
  );
  await Promise.race([Promise.all(exits), sleep(5000)]);
  for (const p of children) p.kill('SIGKILL');
  await rm(root, { recursive: true, force: true });
}
