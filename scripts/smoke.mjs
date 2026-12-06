// Live integration test. Creates one file inside the selected agent's computer.
import fs from 'node:fs';
import {createRequire} from 'node:module';
const require=createRequire(new URL('../frontend/package.json',import.meta.url));
const {WebSocket}=require('next/dist/compiled/ws');
const root=new URL('../',import.meta.url);
const env=Object.fromEntries(fs.readFileSync(new URL('.env',root),'utf8').split('\n').filter(l=>l&&!l.startsWith('#')).map(l=>{const i=l.indexOf('=');return [l.slice(0,i),l.slice(i+1)]}));
const base=env.ORBIT_ORIGIN;let cookie='';
async function call(path,method='GET',data,auth=cookie){const r=await fetch(base+'/api'+path,{method,headers:{Origin:base,'Content-Type':'application/json',Cookie:auth},body:data===undefined?undefined:JSON.stringify(data)});const value=await r.json();if(!r.ok)throw Error(`${path}: ${r.status} ${value.error}`);return {value,cookie:r.headers.get('set-cookie')?.split(';')[0]}}
cookie=(await call('/login','POST',{password:env.ORBIT_ADMIN_PASSWORD})).cookie;
const agents=(await call('/agents')).value;const a=agents.find(a=>a.status==='ready');if(!a)throw Error('Start an agent computer first');
await call(`/agents/${a.id}/lease`,'POST',{});
try{
 await new Promise((resolve,reject)=>{const ws=new WebSocket(`${base.replace('http','ws')}/api/agents/${a.id}/terminal`,{headers:{Cookie:cookie,Origin:base}});let output='';const timeout=setTimeout(()=>{ws.close();reject(Error('PTY timed out'))},10000);ws.on('open',()=>ws.send(JSON.stringify({type:'input',data:"printf 'hello from Orbit' > /home/agent/workspace/hello-orbit.txt; printf '\\nORBIT_PTY_%s\\n' OK\r"})));ws.on('message',b=>{output+=b.toString();if(output.includes('ORBIT_PTY_OK')){clearTimeout(timeout);ws.close();resolve()}});ws.on('error',reject)});
 console.log('Real PTY command and output: passed');
 const files=(await call(`/agents/${a.id}/files`)).value;if(!files.some(f=>f.name==='hello-orbit.txt'))throw Error('PTY file missing');console.log('Persistent workspace file listing: passed');
 await call(`/agents/${a.id}/input`,'POST',{type:'launch',app:'notes'});
 await new Promise(r=>setTimeout(r,1800));
 await call(`/agents/${a.id}/input`,'POST',{type:'click',x:300,y:160,button:1});
 await call(`/agents/${a.id}/input`,'POST',{type:'text',text:'Hello from Orbit. This is a real remote computer.'});
 await call(`/agents/${a.id}/input`,'POST',{type:'key',key:'ctrl+s'});
 await new Promise(r=>setTimeout(r,300));
 const saved=(await call(`/agents/${a.id}/files`)).value.find(f=>f.name==='notes.txt');if(!saved||saved.size<40)throw Error('Native keyboard input was not saved');
 console.log('Native application launch, mouse focus, keyboard input and save: passed');
 const stream=await fetch(base+`/api/agents/${a.id}/screen`,{headers:{Cookie:cookie}});if(!stream.ok||!stream.headers.get('content-type').includes('multipart'))throw Error('No desktop stream');
 const reader=stream.body.getReader();let data=Buffer.alloc(0);for(let i=0;i<100;i++){const b=await reader.read();if(b.done)break;data=Buffer.concat([data,Buffer.from(b.value)]);const start=data.indexOf(Buffer.from([255,216])),end=data.indexOf(Buffer.from([255,217]),start+2);if(start>=0&&end>start){fs.writeFileSync(new URL('.data/desktop-smoke.jpg',root),data.subarray(start,end+2));break}}await reader.cancel();if(!fs.existsSync(new URL('.data/desktop-smoke.jpg',root)))throw Error('No JPEG frame');console.log('Real desktop JPEG frame captured: passed');
}finally{await call(`/agents/${a.id}/lease`,'DELETE',{})}
const share=(await call(`/agents/${a.id}/shares`,'POST',{role:'view',hours:1})).value;
const token=new URLSearchParams(new URL(share.url).hash.slice(1)).get('share');const viewer=(await call('/share-session','POST',{token},'')).cookie;
await call(`/agents/${a.id}`,'GET',undefined,viewer);
const denied=await fetch(base+`/api/agents/${a.id}/lease`,{method:'POST',headers:{Cookie:viewer,Origin:base,'Content-Type':'application/json'},body:'{}'});if(denied.status!==403)throw Error('Viewer acquired control');
await call(`/agents/${a.id}/shares/${share.id}`,'DELETE',{});
const revoked=await fetch(base+'/api/me',{headers:{Cookie:viewer}});if(revoked.status!==401)throw Error('Revoked invitation still works');
console.log('Live view-only invitation and revocation: passed');
await call('/logout','POST',{});
