const fs=require('fs'),http=require('http'),path=require('path');
const view=()=>fs.readFileSync(path.join(__dirname,'../../internal/peer/mcpinspector/view.html'),'utf8');
const sample=()=>fs.readFileSync(path.join(__dirname,'runs.cjs'),'utf8');
const literal=v=>JSON.stringify(v).replace(/</g,'\\u003c');
const page=()=>`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Peer view preview</title><style>body{margin:0;padding:8px;background:#e9e9e4}body.dark{background:#161a16}iframe{border:0;display:block;margin:auto;background:transparent}</style><iframe sandbox="allow-scripts"></iframe><script>const module={};${sample()}</script><script>
const q=new URLSearchParams(location.search),run=q.get('run')||'panel',start=Number(q.get('t')||64),theme=q.get('theme')||'light',opened=Date.now(),frame=document.querySelector('iframe'),answers=${literal({codex:'Two problems. The sweep reads the lease before it takes the registry lock, so a voice that finishes in between is marked abandoned.\n\nThe new test passes without the fix.',synthesis:'Codex and Claude both found the lock-order bug. Gemini did not and called the change safe.\n\nDisputed: whether the threshold should change.'})};
document.body.className=theme;frame.style.width=(q.get('width')||760)+'px';
const time=()=>Math.floor(start+(Date.now()-opened)/1000),reply=m=>frame.contentWindow.postMessage({jsonrpc:'2.0',...m},'*'),hex=b=>[...new Uint8Array(b)].map(x=>x.toString(16).padStart(2,'0')).join('');
addEventListener('message',async e=>{
  if(e.source!==frame.contentWindow)return;const m=e.data;
  if(m.method==='ui/initialize')reply({id:m.id,result:{protocolVersion:'2026-01-26',hostInfo:{name:'preview',version:'1'},hostCapabilities:{serverTools:{}},hostContext:{theme}}});
  if(m.method==='ui/notifications/initialized')reply({method:'ui/notifications/tool-result',params:{structuredContent:module.exports.status(run,module.exports.RUNS[run].id,time())}});
  if(m.method==='ui/notifications/size-changed')frame.style.height=m.params.height+'px';
  if(m.method==='tools/call'){
    const a=m.params.arguments;
    if(a.operation==='status'){reply({id:m.id,result:{structuredContent:module.exports.status(run,a.id,time())}});return}
    const failed=module.exports.RUNS[run].voices.some(v=>v.id===a.id&&v.fail),text=failed?'':a.id.endsWith('synthesis')?answers.synthesis:answers.codex,bytes=new TextEncoder().encode(text),sha=hex(await crypto.subtle.digest('SHA-256',bytes));
    reply({id:m.id,result:{structuredContent:{engagement_id:a.id,turn:1,status:failed?'error':'success',response_text:text,warnings:[],digest_verified:true,response:{sha256:sha},page:{offset:0,end_offset:bytes.length,total_bytes:bytes.length},model:{requested:'gpt-5.6-luna',observed:'gpt-5.6-luna'},usage:failed?{}:{input:41200,output:2310},cost:{charged_micros:null,list_equivalent_micros:44000,list_basis:'pricebook@2026-11-07',billing:{mode:'unknown'}},next:null}}});
  }
});
frame.srcdoc=${literal(view())};
</script>`;
const port=Number(process.argv[2]||8791);
http.createServer((_,res)=>{res.setHeader('content-type','text/html; charset=utf-8');res.end(page())}).listen(port,'127.0.0.1',()=>console.log('http://localhost:'+port+'/?run=panel&t=64&theme=dark&width=380 (runs: '+Object.keys(require('./runs.cjs').RUNS).join(', ')+')'));
