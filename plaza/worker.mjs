// build.mjs pins the installers, demonstration clip and optional community archives.
const releases = __RELEASES__;
const page = __PAGE__;
const shareImage = __SHARE_IMAGE__;
const siteHome = 'https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/';

const maxAge = 86400_000;
const encoder = new TextEncoder();
const hex = b => Array.from(new Uint8Array(b), n=>n.toString(16).padStart(2,'0')).join('');
const unbase64 = s => Uint8Array.from(atob(s), c=>c.charCodeAt(0));
const hash = async b => hex(await crypto.subtle.digest('SHA-256',b));
const reply = (s,status=200,headers={}) => new Response(s,{status,headers:{'X-Content-Type-Options':'nosniff','Cache-Control':'no-store','Referrer-Policy':'no-referrer',...headers}});

async function bounded(req,max) {
 if (!req.body || Number(req.headers.get('content-length'))>max) throw new Error('size');
 const stream=req.body.getReader(),parts=[];let size=0;
 while(true){const {done,value}=await stream.read(); if(done)break; size+=value.length;
  if(size>max){await stream.cancel();throw new Error('size')}parts.push(value)}
 const bytes=new Uint8Array(size);let i=0;for(const part of parts){bytes.set(part,i);i+=part.length}return bytes;
}
async function catalog(req,env){
 try{
 const envelope=JSON.parse(new TextDecoder().decode(await bounded(req,48*1024)));
 const key=unbase64(envelope.key), bytes=unbase64(envelope.message),sig=unbase64(envelope.signature);
 if(key.length!==32 || sig.length!==64 || bytes.length>32000)return reply('签名无效',400);
 const prefix=encoder.encode('Mesh video directory v1\n'),signed=new Uint8Array(prefix.length+bytes.length);
 signed.set(prefix);signed.set(bytes,prefix.length);
 const publicKey=await crypto.subtle.importKey('raw',key,'Ed25519',false,['verify']);
 if(!await crypto.subtle.verify('Ed25519',publicKey,sig,signed))return reply('签名无效',403);
 const {at,orders}=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(bytes));
 const now=Date.now();
 if(!Number.isSafeInteger(at)||Math.abs(now-at)>120000||!Array.isArray(orders)||orders.length>64)return reply('目录无效',400);
 const unique=new Set(),cards=[];
 for(const o of orders){
  if(typeof o.title!=='string'||!o.title.trim()||encoder.encode(o.title).length>180||/[\u0000-\u001f\u007f]/u.test(o.title)||!/^([a-f0-9]{32})$/.test(o.id)||unique.has(o.id)||!['open','running','review'].includes(o.status))return reply('标题或状态无效',400);
  unique.add(o.id);cards.push({id:o.id,title:o.title,status:o.status});
 }
 const owner=await hash(key);
 const source=await hash(encoder.encode(Math.floor(now/maxAge)+'/'+(req.headers.get('cf-connecting-ip')||'local')));
 const result=await env.DB.batch([
  env.DB.prepare('DELETE FROM publisher_catalog WHERE seen < ?').bind(now-maxAge),
  env.DB.prepare(`INSERT INTO publisher_catalog(owner,seen,source,cards) SELECT ?,?,?,?
   WHERE EXISTS(SELECT 1 FROM publisher_catalog WHERE owner=?) OR
    ((SELECT count(*) FROM publisher_catalog)<512 AND (SELECT count(*) FROM publisher_catalog WHERE source=?)<24)
   ON CONFLICT(owner) DO UPDATE SET seen=excluded.seen,cards=excluded.cards WHERE excluded.seen>publisher_catalog.seen`)
   .bind(owner,at,source,JSON.stringify(cards),owner,source)
 ]);
 return result[1].meta.changes===1 ? reply('ok') : reply('目录已更新或达到试用限额',409);
 }catch(err){if(err instanceof SyntaxError || err.name==='InvalidCharacterError'||err.message==='size'||err instanceof TypeError)return reply('请求格式无效',400);throw err;}
}
const objectKey=(file,i)=>'release/'+file.sha256+'/'+i;
async function download(env,file) {
 const first=await env.BUCKET.get(objectKey(file,0));if(!first)return reply('发行文件还在准备',503);
 let index=0,reader=first.body.getReader();
 const body=new ReadableStream({async pull(ctrl){
  while(true){
   const {value,done}=await reader.read();if(!done){ctrl.enqueue(value);return;}
   if(++index===file.parts.length){ctrl.close();return;}
   const part=await env.BUCKET.get(objectKey(file,index));if(!part){ctrl.error(new Error('发行文件不完整'));return;}reader=part.body.getReader();
  }},cancel(){return reader.cancel();}});
 return reply(body,200,{'Content-Type':'application/octet-stream','Content-Disposition':'attachment; filename="'+file.name+'"','Content-Length':String(file.size),'Cache-Control':'public, max-age=3600'});
}
export default {async fetch(req,env){
 const path=new URL(req.url).pathname;
 if(req.method==='GET' && path==='/share.png'){
  return reply(unbase64(shareImage),200,{'Content-Type':'image/png','Cache-Control':'public, max-age=86400'});
 }
 if(req.method==='GET' && path==='/marketplace.json'){
  const skill=releases.find(f=>f.platform==='skill' && f.marketplace);
  if(!skill || !await env.BUCKET.head('complete/'+skill.sha256))return reply('',404);
  return reply(JSON.stringify(skill.marketplace),200,{'Content-Type':'application/json'});
 }
 if(req.method==='GET' && path==='/robots.txt'){
  const rules=['User-agent: *','Allow: /','Disallow: /api/','Disallow: /distribution/','Disallow: /download/','Sitemap: '+siteHome+'sitemap.xml',''];
  return reply(rules.join('\n'),200,{'Content-Type':'text/plain; charset=utf-8'});
 }
 if(req.method==='GET' && path==='/sitemap.xml'){
  const sitemap='<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>'+siteHome+'</loc></url></urlset>';
  return reply(sitemap,200,{'Content-Type':'application/xml; charset=utf-8'});
 }
 if(req.method==='GET' && path==='/')return reply(page,200,{'Content-Type':'text/html; charset=utf-8','Content-Security-Policy':"default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; media-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"});
 if(req.method==='GET' && path==='/sample.mp4'){
  const clip=releases.find(f=>f.platform==='sample');
  const obj=clip && await env.BUCKET.get(objectKey(clip,0));
  if(!obj)return reply('样片准备中',503);
  return reply(obj.body,200,{'Content-Type':'video/mp4','Content-Length':String(clip.size),'Cache-Control':'public, max-age=86400'});
 }
 if(req.method==='GET' && path==='/api/orders'){
  const q=await env.DB.prepare('SELECT owner,seen,cards FROM publisher_catalog WHERE seen>? ORDER BY seen DESC LIMIT 512').bind(Date.now()-maxAge).all();
  const all=q.results.flatMap(p=>JSON.parse(p.cards).map(o=>({...o,owner:p.owner,seen:Math.floor(p.seen/1000)})));
  const downloads=[],resources=[];
  for(const f of releases){
   if(f.platform==='sample' || !await env.BUCKET.head('complete/'+f.sha256))continue;
   const entry={name:f.name,sha256:f.sha256,url:'/download/'+f.sha256+'/'+f.name,platform:f.platform};
   if(f.platform==='source' || f.platform==='skill')resources.push(entry);
   else downloads.push(entry);
  }
  return reply(JSON.stringify({orders:all.slice(0,512),downloads,resources}),200,{'Content-Type':'application/json'});
 }
 if(req.method==='POST' && path==='/api/catalog')return catalog(req,env);
 for(const f of releases){
  const alias=(f.platform==='source' && path==='/source.zip') || (f.platform==='skill' && path==='/skill.zip');
  if(req.method==='GET' && (alias || path==='/download/'+f.sha256+'/'+f.name) && await env.BUCKET.head('complete/'+f.sha256))return download(env,f);
  if(['PUT','HEAD'].includes(req.method) && path.startsWith('/distribution/'+f.sha256+'/')){
   const tail=path.split('/').pop();
   if(req.method==='HEAD'){
    if(tail==='complete')return reply(null,await env.BUCKET.head('complete/'+f.sha256)?200:404);
    const n=Number(tail);if(!/^(0|[1-9]\d?)$/.test(tail)||!f.parts[n])return reply(null,404);
    return reply(null,await env.BUCKET.head(objectKey(f,n))?200:404);
   }
   if(tail==='complete'){
    for(let i=0;i<f.parts.length;i++)if(!await env.BUCKET.head(objectKey(f,i)))return reply('文件未齐',409);
    await env.BUCKET.put('complete/'+f.sha256,'ok');return reply('ok');
   }
   if(!/^(0|[1-9]\d?)$/.test(tail))return reply('',404);
   const i=Number(tail),part=f.parts[i];if(!part)return reply('',404);
   if(await env.BUCKET.head(objectKey(f,i)))return reply('ok');
   let bytes;try{bytes=await bounded(req,part.size)}catch{return reply('长度无效',400)}
   if(bytes.length!==part.size||await hash(bytes)!==part.hash)return reply('校验失败',400);
   await env.BUCKET.put(objectKey(f,i),bytes,{sha256:part.hash});return reply('ok');
  }
 }
 return reply('',404);
}};
