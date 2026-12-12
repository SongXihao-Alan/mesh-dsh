import fs from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {fileURLToPath} from 'node:url';
process.chdir(fileURLToPath(new URL('.',import.meta.url)));
const digest=b=>createHash('sha256').update(b).digest('hex');
if(process.argv.includes('--pin')){
 const files=[];
 for(const [name,platform,path] of [
   ['Mesh-DSH-macOS-arm64.pkg','macOS','../release/Mesh-DSH-macOS-arm64.pkg'],
   ['Mesh-DSH-Windows-x64-Setup.exe','Windows','../release/Mesh-DSH-Windows-x64-Setup.exe'],
   ['sample.mp4','sample','../docs/evidence/wan-resume/resumed.mp4']]){
   const b=await fs.readFile(path),parts=[];
   for(let i=0;i<b.length;i+=4<<20){const chunk=b.subarray(i,i+(4<<20));parts.push({size:chunk.length,hash:digest(chunk)})}
   files.push({name,platform,parts,size:b.length,sha256:digest(b)});
 }
 await fs.writeFile('release.json',JSON.stringify(files,null,2)+'\n');
}
const files=JSON.parse(await fs.readFile('release.json','utf8'));
try {
 files.push(...JSON.parse(await fs.readFile('community.json','utf8')));
} catch(error) {
 if(error.code !== 'ENOENT') throw error;
}
const page=await fs.readFile('index.html','utf8');
const src=await fs.readFile('worker.mjs','utf8');
const shareImage=await fs.readFile('share.png','base64');
await fs.mkdir('dist/server',{recursive:true});
const worker=src.replace('__PAGE__',()=>JSON.stringify(page))
  .replace('__RELEASES__',()=>JSON.stringify(files))
  .replace('__SHARE_IMAGE__',()=>JSON.stringify(shareImage));
await fs.writeFile('dist/server/index.js',worker);
