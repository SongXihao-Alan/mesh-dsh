import assert from 'node:assert/strict';
import {DatabaseSync} from 'node:sqlite';
import {readFile} from 'node:fs/promises';
import {generateKeyPairSync, sign} from 'node:crypto';
import {test} from 'node:test';

const {default: worker}=await import('./dist/server/index.js');
const file=path=>new URL(path,import.meta.url);
function database(schema){
 const db=new DatabaseSync(':memory:');db.exec(schema);
 const adapter=stmt=>({
  bind:(...args)=>({run:()=>stmt.run(...args),all:()=>({results:stmt.all(...args)})})
 });
 return {prepare:q=>adapter(db.prepare(q)),batch:statements=>statements.map(s=>({meta:s.run()}))};
}
test('signed catalog accepts public cards, denies changed signatures and older snapshots',async()=>{
 const store=database(await readFile(file('drizzle/0000_video_catalog.sql'),'utf8'));
 const env={DB:store,BUCKET:{head:()=>null}};
 const {publicKey,privateKey}=generateKeyPairSync('ed25519');
 const key=publicKey.export({format:'jwk'}).x;
 const now=Date.now();
 async function send(at,cards,alter=false){
  const raw=Buffer.from(JSON.stringify({at,orders:cards}));
  const signature=sign(null,Buffer.concat([Buffer.from('Mesh video directory v1\n'),raw]),privateKey);
  if(alter)signature[0]^=1;
  return worker.fetch(new Request('https://test.invalid/api/catalog',{method:'POST',body:JSON.stringify({key:Buffer.from(key,'base64url').toString('base64'),message:raw.toString('base64'),signature:signature.toString('base64')})}),env);
 }
 const order={id:'a'.repeat(32),title:'公开样片',status:'open',brief:'never-index'};
 assert.equal((await send(now,[order],true)).status,403);
 assert.equal((await send(now,[order])).status,200);
 const get=()=>worker.fetch(new Request('https://test.invalid/api/orders'),env);
 let result=await (await get()).json();assert.equal(result.orders.length,1);assert.equal(result.orders[0].brief,undefined);
 assert.equal(result.orders[0].owner.length,64);
 assert.equal((await send(now-2,[])).status,409);
 assert.equal((await send(now+5,[])).status,200);
 assert.equal((await (await get()).json()).orders.length,0);
});
test('release distribution only accepts bytes pinned into this version',async()=>{
 const releases=JSON.parse(await readFile(file('release.json'),'utf8'));
 const clip=releases.find(x=>x.platform==='sample');
 const blobs=new Map();
 const env={BUCKET:{
  head:key=>blobs.has(key)||null,put:(key,value)=>blobs.set(key,value),
  get:key=>blobs.has(key)?{body:new Response(blobs.get(key)).body}:null
 }};
 const req=(path,method='GET',body)=>worker.fetch(new Request('https://test.invalid'+path,{method,body}),env);
 const base='/distribution/'+clip.sha256+'/';
 assert.equal((await req(base+'complete','PUT')).status,409);
 assert.equal((await req(base+'0','PUT','wrong')).status,400);
 const sample=await readFile(file('../docs/evidence/wan-resume/resumed.mp4'));
 assert.equal((await req(base+'0','PUT',sample)).status,200);
 assert.equal((await req(base+'complete','PUT')).status,200);
 assert.deepEqual(Buffer.from(await (await req('/sample.mp4')).arrayBuffer()),sample);
});
