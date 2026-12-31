// Labeled simulated host: protocol/DOM model tests, not a native Apps host.
const fs=require('fs'),vm=require('vm'),assert=require('assert/strict'),runs=require('./runs.cjs');
const script=fs.readFileSync(process.argv[2],'utf8').match(/<script>([\s\S]*)<\/script>/)[1];
if(!process.argv[3])throw Error('Missing Go-emitted result fixture path');
const fixtures=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));
const clone=v=>JSON.parse(JSON.stringify(v)),{body,tail,sha256:sha}=fixtures;

let document;
class El{
  constructor(tag='div'){Object.assign(this,{tagName:tag,children:[],listeners:{},dataset:{},style:{},hidden:false,disabled:false,className:'',own:''})}
  get textContent(){return this.own+this.children.map(c=>c.textContent).join('')}
  set textContent(v){this.own=String(v);this.children=[]}
  get offsetHeight(){return 100}
  addEventListener(n,fn){this.listeners[n]=fn}
  append(...c){this.children.push(...c)}
  replaceChildren(...c){this.own='';this.children=c}
  setAttribute(k,v){this[k]=v}
  focus(){document.activeElement=this}
  click(){if(!this.disabled&&!this.hidden)this.listeners.click?.()}
}
const flush=async()=>{for(let i=0;i<40;i++)await new Promise(r=>setImmediate(r))};

async function open(name,start,opts={}){
  const els=new Map(),handlers={},sent=[],reads=[];
  const h={t:start,sent,reads,handlers,hold:null,fail:false,timers:new Map(),answer:opts.answer};
  let ids=0;
  document={hidden:false,body:new El(),documentElement:new El(),activeElement:null,
    getElementById(id){if(!els.has(id))els.set(id,new El());return els.get(id)},
    createElement:t=>new El(t),addEventListener:(n,fn)=>handlers['doc:'+n]=fn,removeEventListener:n=>delete handlers['doc:'+n]};
  for(const id of['notice','refresh','detail','answer','proof','next','read','whole','identity','mini','axis'])document.getElementById(id).hidden=true;
  const parent={postMessage(m){
    sent.push(m);
    if(m.method==='ui/initialize')h.deliver({id:m.id,result:{protocolVersion:'2026-01-26',hostInfo:{name:'simulated',version:'1'},hostCapabilities:opts.noCallbacks?{}:{serverTools:{}},hostContext:{theme:'dark'}}});
    if(m.method!=='tools/call')return;
    assert.equal(m.params.name,'peer_inspector_read');
    const a=m.params.arguments;reads.push(a);
    if(h.fail){h.deliver({id:m.id,error:{code:-1,message:'gone'}});return}
    let r;
    if(a.operation==='status')r=opts.status?opts.status(a.id,h.t):runs.status(name,a.id,Math.floor(h.t));
    else{r=clone(h.answer||fixtures.paged[a.offset?1:0]);r.engagement_id=a.id;if(r.next)r.next.id=a.id}
    if(h.hold&&h.hold(m,r))return;
    h.deliver({id:m.id,result:{content:[],structuredContent:r}});
  }};
  h.deliver=(m,source=parent)=>queueMicrotask(()=>handlers.message?.({source,data:{jsonrpc:'2.0',...m}}));
  const timer=(fn,ms,every)=>{h.timers.set(++ids,{fn,due:h.t*1000+(ms||0),every});return ids};
  const context={document,TextEncoder,console,
    window:{parent,addEventListener:(n,fn)=>handlers[n]=fn,removeEventListener:n=>delete handlers[n]},
    Date:{now:()=>runs.ZERO+h.t*1000,parse:Date.parse},
    matchMedia:()=>({matches:!!opts.still}),
    ResizeObserver:class{observe(){}disconnect(){h.unobserved=true}},
    setTimeout:(fn,ms)=>timer(fn,ms),setInterval:(fn,ms)=>timer(fn,ms,ms),
    clearTimeout:id=>h.timers.delete(id),clearInterval:id=>h.timers.delete(id)};
  vm.runInNewContext(script,context);
  h.$=id=>document.getElementById(id);
  h.lanes=()=>h.$('lanes').children;
  h.lane=label=>h.lanes().find(b=>b['aria-label'].startsWith(label+','));
  h.facts=()=>Object.fromEntries(h.$('facts').children.map(b=>b.children.map(c=>c.textContent)));
  h.summary=()=>h.$('summary').textContent.replace(/\u00a0/g,' ');
  h.to=async t=>{
    for(;;){
      const next=[...h.timers].filter(([,x])=>x.due<=t*1000).sort((a,b)=>a[1].due-b[1].due)[0];
      if(!next)break;
      const [id,x]=next;h.t=Math.max(h.t,x.due/1000);
      if(x.every)x.due+=x.every;else h.timers.delete(id);
      x.fn();await flush();
    }
    h.t=t;await flush();
  };
  h.push=async(value,source)=>{h.deliver({method:'ui/notifications/tool-result',params:{content:[],structuredContent:value}},source);await flush();await h.to(h.t)};
  await flush();
  assert(sent.find(x=>x.method==='ui/notifications/initialized'));
  await h.push(opts.status?opts.status(null,start):runs.status(name,runs.RUNS[name].id,start));
  h.close=async()=>{
    h.deliver({id:999,method:'ui/resource-teardown',params:{}});await flush();
    assert.equal(handlers.message,undefined);assert.equal(handlers['doc:keydown'],undefined);assert.equal(handlers['doc:visibilitychange'],undefined);
    assert.equal(h.$('refresh').disabled,true);assert.equal(h.$('next').disabled,true);
    assert(h.unobserved);assert.equal(h.timers.size,0,'timers outlived teardown');
    assert(sent.some(x=>x.id===999&&x.result));
    assert(!sent.some(x=>['ui/message','ui/update-model-context'].includes(x.method)));
  };
  return h;
}
const marks=(b,cls)=>b.children[1].children.filter(x=>x.className===cls);

const CHECKS={
  async 'a member opens its whole panel only on request'(){
    const id=runs.RUNS.panel.voices[0].id,plan=runs.RUNS.panel.id;
    let wrong=false;
    const h=await open('panel',300,{status:(asked,t)=>{
      const s=runs.status('panel',asked||id,t);
      if(!asked||asked===id)s.rows[0].admission={role:'child',plan_id:plan};
      if(asked===plan&&wrong)s.rows[0].panel.voices.shift();
      return s;
    }});
    assert.equal(h.$('whole').hidden,false);
    assert(!h.reads.some(a=>a.id===plan));
    wrong=true;h.$('whole').click();await flush();
    assert.equal(h.$('identity').textContent,id);
    assert.match(h.$('notice').textContent,/does not list this voice/);
    wrong=false;h.$('whole').click();await flush();
    assert.equal(h.$('identity').textContent,plan);
    assert.equal(h.$('whole').hidden,true);
    assert.equal(h.lanes().length,4);
    assert.equal(h.$('title').textContent,'Panel · Codex, Gemini, Claude');
    await h.close();
  },
  async 'a panel moves from running to synthesizing to done'(){
    const h=await open('panel',10);
    assert.equal(h.$('title').textContent,'Panel · Codex, Gemini, Claude');
    assert.equal(h.summary(),'Running · 0 of 3 answered · 10s');
    assert.equal(h.lanes().length,4);
    assert.equal(h.lane('Gemini')['aria-label'],'Gemini, No output yet, 7s');
    assert.equal(h.lane('Synthesis')['aria-label'],'Synthesis, Waits for all');
    assert.equal(marks(h.lane('Synthesis'),'wait').length,0,'a voice that has not started has no bar');
    await h.to(64);
    assert.equal(h.summary(),'Running · 1 of 3 answered · 1m 04s');assert(h.$('summary').textContent.endsWith('1m\u00a004s'));
    assert(!/%/.test(h.summary()+h.lanes().map(b=>b.textContent).join('')));
    assert.equal(marks(h.lane('Codex'),'call').length,5);
    assert.equal(marks(h.lane('Codex'),'live').length,1);
    assert.equal(marks(h.lane('Gemini'),'live').length,0);
    await h.to(105);
    assert(h.summary().startsWith('Synthesizing · 3 of 3 answered'));
    assert(marks(h.lane('Gemini'),'across').length&&marks(h.lane('Gemini'),'down').length&&marks(h.lane('Synthesis'),'up').length,'finished voices join the synthesis');
    await h.to(200);
    assert.equal(h.summary(),'Done · 3 of 3 answered · 1m 58s','a finished run shows how long it took, not how long it has been open');
    await h.close();
  },
  async 'repeated seats keep their role labels in view and on selection'(){
    const h=await open('roles',40);
    const names=['Codex · @analyst','Codex 2 · @checker'];
    for(const [i,name] of names.entries()){
      const b=h.lanes()[i];
      assert(b['aria-label'].startsWith(name+', Answered'),b['aria-label']);
      assert.equal(b.children[0].children[0].children[1].textContent,name);
      b.click();await flush();assert.equal(h.facts().Role,i?'@checker':'@analyst');
    }
    assert.equal(h.summary().split(' · ')[1],'2 of 2 answered');
    await h.close();
  },
  async 'an older hire has positions and a pick without made-up seat names'(){
    const h=await open('hire',600,{status:(id,t)=>{
      const s=runs.status('hire',id||runs.RUNS.hire.id,t);
      for(const v of s.rows[0].hire_parent?.voice_detail||[]){delete v.seat;delete v.timing}
      return s;
    }});
    assert.deepEqual(h.lanes().map(b=>b['aria-label'].split(', ')[0]),['Voice','Voice 2','Voice 3','Gate']);
    assert.equal(h.lane('Voice')['aria-label'],'Voice, Picked');
    assert.equal(h.lane('Gate')['aria-label'],'Gate, Picked Voice');
    await h.close();
  },
  async 'a missing copy on a finished hire stops automatic updates'(){
    const missing=runs.RUNS.hire.voices[1].id;
    const h=await open('hire',600,{status:(id,t)=>{
      if(id===missing)return{};
      const s=runs.status('hire',id||runs.RUNS.hire.id,t),p=s.rows[0].hire_parent;
      if(p)p.voice_detail=p.voice_detail.filter(v=>v.engagement_id!==missing);
      return s;
    }});
    const before=h.reads.length;
    assert(h.lanes()[1]['aria-label'].includes('Unreadable'));
    assert(h.reads.some(a=>a.id===missing));
    await h.to(1400);
    assert.equal(h.reads.length,before);
    assert.equal(h.timers.size,0);
    assert.equal(h.$('refresh').hidden,false);
    await h.close();
  },
  async 'a synthesis that started and failed did run'(){
    const h=await open('panel',200,{status:(id,t)=>{
      const s=runs.status('panel',id||runs.RUNS.panel.id,t),p=s.rows[0].panel;
      if(p)Object.assign(p.voices.at(-1),{state:'error',failure_reason:'driver_contract_violation'});
      return s;
    }});
    assert(h.lane('Synthesis')['aria-label'].startsWith('Synthesis, Failed'));
    await h.close();
  },
  async 'updates stop when nothing is left to wait for'(){
    const h=await open('panel',64);await h.to(200);
    const before=h.reads.length;await h.to(4000);
    assert.equal(h.reads.length,before);assert.equal(h.timers.size,0);
    await h.close();
  },
  async 'a file precedes synthesis and never becomes a provider call'(){
    const h=await open('panel',200,{status:(id,t)=>{
      const s=runs.status('panel',id||runs.RUNS.panel.id,t);
      if(s.rows[0].panel)s.rows[0].panel.voices.push({engagement_id:null,state:'supplied',label:'Meeting notes',seat:'external_file',terminal:true,has_output:true});
      return s;
    }});
    assert(h.lanes()[3]['aria-label'].startsWith('Meeting notes, From a file'));
    assert(h.lanes()[4]['aria-label'].startsWith('Synthesis, Answered'));
    assert(h.summary().includes('3 of 3 answered'));
    const count=h.reads.length;h.lane('Meeting notes').click();await flush();
    assert.equal(h.reads.length,count);
    await h.close();
  },
  async 'a missing detail never keeps a completed panel polling'(){
    const h=await open('panel',200,{status:(id,t)=>{
      if(id===runs.RUNS.panel.voices[0].id)return{};
      return runs.status('panel',id||runs.RUNS.panel.id,t);
    }});
    const before=h.reads.length;
    assert(before>1);await h.to(1200);
    assert.equal(h.reads.length,before);
    assert.equal(h.timers.size,0);
    assert.equal(h.$('refresh').hidden,false);
    assert(/details/.test(h.$('notice').textContent));
    await h.close();
  },
  async 'each finished voice is read once'(){
    const h=await open('panel',64);await h.to(96);
    const done=h.reads.filter(a=>a.id==='eng_fixture_gemini').length;
    assert(done>=1&&done<=2,'gemini was read '+done+' times after it finished');
    await h.close();
  },
  async 'the synthesis opens by itself without taking focus'(){
    const h=await open('panel',64);await h.to(130);
    assert.equal(h.lane('Synthesis')['aria-pressed'],'true');
    assert.equal(h.$('answer').hidden,false);assert.equal(h.$('answer').textContent,body);
    assert.equal(document.activeElement,null);
    await h.close();
  },
  async 'a choice is never replaced'(){
    const h=await open('panel',64);h.lane('Claude').click();await h.to(130);
    assert.equal(h.lane('Claude')['aria-pressed'],'true');assert.equal(h.$('answer').hidden,true);
    await h.close();
  },
  async 'a failed and a silent seat need you'(){
    const h=await open('trouble',190);
    assert.equal(h.summary(),'Needs you: Gemini, Claude · 1 of 3 answered · 3m 10s');
    assert.equal(h.lane('Gemini')['aria-label'],'Gemini, Sign-in failed, 4s');
    assert(h.lane('Claude')['aria-label'].startsWith('Claude, Silent 3m 08s'));
    assert.equal(marks(h.lane('Gemini'),'cap').length,1);
    h.lane('Gemini').click();await flush();
    assert.equal(h.facts().Reason,'sign_in_required');
    await h.close();
  },
  async 'a hire checks, then names the pick and who decided'(){
    const h=await open('hire',450);
    assert(h.summary().startsWith('Checking · 3 of 3 finished'));
    assert(h.lane('Codex 2'));
    await h.to(600);
    assert.equal(h.lane('Codex')['aria-label'].split(', ')[1],'Picked');
    assert.equal(h.lane('Gate')['aria-label'],'Gate, Picked Codex','nobody saw how long the gate took');
    assert.deepEqual(h.facts(),{Picked:'Codex','Decided by':'tests passed'});
    h.lane('Codex 2').click();await flush();
    assert.equal(h.facts().Changed,'2 files');assert.equal(h.$('read').textContent,'Read report');
    await h.close();
  },
  async 'a panel with every seat refused is failed, says why, and stops'(){
    const h=await open('refused',3);
    assert.equal(h.summary(),'Failed: sign-in failed · 0 of 2 answered');assert.equal(h.$('summary').className,'bad');
    assert.equal(h.$('say').textContent,'Failed: sign-in failed, 0 of 2 answered');
    assert.deepEqual(h.lanes().map(b=>b['aria-label']),['Codex, Sign-in failed','Gemini, Sign-in failed']);
    h.$('head').click();assert.equal(h.$('body').hidden,true);assert.equal(h.summary(),'Failed: sign-in failed · 0 of 2 answered');h.$('head').click();
    h.lane('Codex').click();await flush();assert.equal(h.facts().Reason,'sign_in_required');
    const before=h.reads.length;await h.to(4000);
    assert.equal(h.reads.length,before,'kept asking about a run that is over');assert.equal(h.timers.size,0);
    await h.close();
  },
  async 'a failed hire keeps the report and names the missing files'(){
    const answer={...clone(fixtures.paged[0]),status:'error',error:{code:'worktree_capture_failed'},warnings:["Hire failed. The files weren't saved."]};
    const h=await open('failedhire',120,{answer});
    h.lane('Codex').click();await flush();
    assert.equal(h.facts().State,'Failed');
    assert.equal(h.facts().Files,"The files weren't saved.");
    assert.equal(h.$('read').hidden,false);
    h.$('read').click();assert.equal(h.$('answer').textContent,body);
    assert(h.summary().startsWith('Failed'));
    h.lane('Gate').click();await flush();assert.equal(h.facts().Files,undefined);
    await h.close();
  },
  async 'a hire with every copy failed is failed and names no pick'(){
    const h=await open('failedhire',50);
    assert(h.summary().startsWith('Running'));
    await h.to(120);
    assert.equal(h.summary(),'Failed: every copy failed · 0 of 2 finished · 1m 35s');
    assert.deepEqual(h.lanes().map(b=>b['aria-label']),['Codex, Failed, 1m 30s','Codex 2, Failed, 57s','Gate, Nothing to pick']);
    assert(!/Picked|Done/.test(h.summary()+h.lanes().map(b=>b.textContent).join('')));
    h.$('head').click();assert(h.summary().startsWith('Failed: every copy failed'));h.$('head').click();
    h.lane('Gate').click();await flush();assert.deepEqual(h.facts(),{Picked:'nothing'});
    h.lane('Codex 2').click();await flush();assert.equal(h.facts().Reason,'driver_contract_violation');
    const before=h.reads.length;await h.to(4000);
    assert.equal(h.reads.length,before);assert.equal(h.timers.size,0);
    await h.close();
  },
  async 'a failed hire that names a winner still shows no pick'(){
    const h=await open('failedhire',120,{status:(id,t)=>{
      const r=runs.status('failedhire',id||runs.RUNS.failedhire.id,Math.floor(t)),p=r.rows[0].hire_parent;
      if(p)p.winner_engagement_id=p.voice_engagement_ids[0];
      return r;
    }});
    assert(!/Picked|Done/.test(h.summary()+h.lanes().map(b=>b.textContent).join('')));
    h.lane('Gate').click();await flush();assert.deepEqual(h.facts(),{Picked:'nothing'});
    await h.close();
  },
  async 'one refused seat leaves the answer and the reason, and stops'(){
    const h=await open('short',20);
    assert.equal(h.summary(),'Needs you: Gemini · 0 of 2 answered · 20s');
    await h.to(60);
    assert.equal(h.summary(),'Needs you: Gemini, Synthesis · 1 of 2 answered · 40s');
    assert.equal(h.lane('Codex')['aria-label'],'Codex, Answered, 38s');
    assert.equal(h.lane('Synthesis')['aria-label'],'Synthesis, Did not run');
    h.lane('Synthesis').click();await flush();assert(/at least two/.test(h.facts().Reason));
    const before=h.reads.length;await h.to(4000);
    assert.equal(h.reads.length,before);assert.equal(h.timers.size,0);
    await h.close();
  },
  async 'a hire with a pick is done, and its failed copy still says so'(){
    const h=await open('mixedhire',120);
    assert(h.summary().startsWith('Done · 1 of 2 finished'));assert.equal(h.$('summary').className,'');
    assert.deepEqual(h.lanes().map(b=>b['aria-label'].split(', ')[1]),['Picked','Failed','Picked Codex']);
    const before=h.reads.length;await h.to(4000);
    assert.equal(h.reads.length,before);assert.equal(h.timers.size,0);
    await h.close();
  },
  async 'a run from before times were kept invents none'(){
    const h=await open('old',300);
    assert.equal(h.summary(),'Done · 2 of 2 answered');assert.equal(h.$('axis').hidden,true);
    assert(h.lanes().every(b=>b.children[1].children.length===0&&b.children[2].textContent===''));
    await h.close();
  },
  async 'a single ask is one lane'(){
    const h=await open('single',300,{status:(id,t)=>runs.status('single','eng_fixture_single',Math.floor(t))});
    assert.equal(h.lanes().length,1);assert.equal(h.summary(),'Done · 40s');
    await h.close();
  },
  async 'an older hire keeps its identity and reports an absent winner'(){
    const id='eng_fixture_parent',voice='eng_fixture_a';
    const h=await open('hire',300,{status:child=>({rows:[{engagement_id:child||id,state:'idle',turns:1,disposition:'recent',
      ...(child===voice?{}:{hire_parent:{voice_engagement_ids:[voice],winner_engagement_id:null}})}],status_version:'v1',freshness:{checked_at:'fixture'}})});
    assert.equal(h.$('identity').textContent,id);
    assert(h.summary().includes('winner not recorded'));
    assert.equal(h.lanes().length,1);
    assert.equal(h.reads.at(-1).id,voice);assert.equal(h.reads.at(-1).operation,'result');
    assert(h.reads.length>=3);
    await h.close();
  },
  async 'answers page by exact digest and hostile text stays text'(){
    const h=await open('panel',300);h.lane('Codex').click();await flush();
    assert.equal(h.$('answer').hidden,true);h.$('read').click();
    assert.equal(h.$('answer').textContent,body);assert.equal(h.$('answer').children.length,0);
    assert.equal(document.activeElement,h.$('detail'));
    assert(h.$('proof').textContent.includes(sha));
    assert.equal(h.$('next').disabled,false);
    const fields=h.$('facts').children.length;assert(fields>0);
    let held;h.hold=(m,r)=>m.params.arguments.operation==='result'&&(held={m,r});
    const before=h.reads.length;h.$('next').click();await flush();h.$('next').click();h.$('read').click();h.$('read').click();h.$('next').click();
    assert.equal(h.reads.length,before+1,'the same page was asked for twice');
    assert.deepEqual({...h.reads.at(-1)},{operation:'result',id:'eng_fixture_codex',turn:1,offset:Buffer.byteLength(body),max_bytes:4096,expected_sha256:sha});
    const pending=h.reads.length;
    await h.push(runs.status('panel','eng_fixture_panel',300));
    assert.equal(h.reads.length,pending+1,'refresh did not read the parent exactly once');
    assert.equal(h.$('next').disabled,true,'refresh re-enabled pending next page');
    h.$('next').click();assert.equal(h.reads.length,pending+1,'duplicate next request after refresh');
    h.hold=null;h.deliver({id:held.m.id,result:{structuredContent:held.r}});await flush();
    assert.equal(h.$('facts').children.length,fields,'metadata grew across result pages');
    assert.equal(h.$('next').disabled,true);
    assert.equal(h.$('answer').textContent,body+tail);assert.equal(h.$('next').hidden,true);
    await h.close();
  },
  async 'a changed digest never joins the earlier page'(){
    const h=await open('panel',300);h.lane('Codex').click();await flush();h.$('read').click();
    h.answer=clone(fixtures.paged[1]);h.answer.response.sha256='f'.repeat(64);
    h.$('next').click();await flush();
    assert.equal(h.$('answer').textContent,body);assert(/changed/.test(h.$('notice').textContent));
    await h.close();
  },
  async 'a late answer for a closed voice is dropped and focus returns'(){
    const h=await open('panel',300);let held;
    h.hold=(m,r)=>m.params.arguments.operation==='result'&&(held={m,r});
    h.lane('Codex').click();await flush();
    h.handlers['doc:keydown']({key:'Escape',preventDefault(){}});
    assert.equal(h.$('detail').hidden,true);assert.equal(document.activeElement,h.lane('Codex'));
    h.deliver({id:held.m.id,result:{structuredContent:held.r}});await flush();
    assert.equal(h.$('detail').hidden,true);assert.equal(h.$('answer').hidden,true);assert.equal(h.$('answer').textContent,'');
    await h.close();
  },
  async 'only this run from this host is shown'(){
    const h=await open('panel',300),before=h.summary();
    assert.equal(h.$('identity').textContent,'eng_fixture_panel');
    await h.push(runs.status('trouble','eng_fixture_trouble',190));
    assert.equal(h.$('identity').textContent,'eng_fixture_panel');
    assert.equal(h.summary(),before);assert(/different run/.test(h.$('notice').textContent));
    await h.push(runs.status('panel','eng_fixture_panel',10),{});
    assert.equal(h.$('identity').textContent,'eng_fixture_panel');
    assert.equal(h.summary(),before);
    await h.close();
  },
  async 'hostile names stay text'(){
    const bad='<img src=x onerror=attack()>';
    const h=await open('panel',10,{status:()=>{const s=runs.status('panel','eng_fixture_panel',10);s.rows[0].panel.voices[0].seat=bad;s.rows[0].panel.voices[1].label=bad;return s}});
    assert(h.$('title').textContent.includes(bad));
    assert(h.lanes()[0].children[0].children[0].children[1].children.length===0);
    await h.close();
  },
  async 'without callbacks the view is still and says so'(){
    const h=await open('panel',64,{noCallbacks:true}),before=h.summary();
    assert(h.lanes().every(b=>b.disabled));
    await h.to(500);
    assert.equal(h.reads.length,0);assert.equal(h.summary(),before);assert(/not available here/.test(h.$('notice').textContent));
    await h.close();
  },
  async 'reduced motion updates only when data arrives'(){
    const h=await open('panel',64,{still:true}),before=h.reads.length;
    await h.to(68);assert.equal(h.summary(),'Running · 1 of 3 answered · 1m 04s');
    await h.to(72);assert(h.reads.length>before);assert.notEqual(h.summary(),'Running · 1 of 3 answered · 1m 04s');
    await h.close();
  },
  async 'a lost host stops the clock and offers one way back'(){
    const h=await open('panel',64);h.fail=true;await h.to(130);
    assert.equal(h.$('refresh').hidden,false);assert(/stopped updating/.test(h.$('notice').textContent));
    const stuck=h.summary(),reads=h.reads.length;await h.to(400);
    assert.equal(h.summary(),stuck);assert.equal(h.reads.length,reads);
    h.fail=false;h.$('refresh').click();await h.to(401);
    assert(h.summary().startsWith('Done'));assert.equal(h.$('refresh').hidden,true);
    await h.close();
  },
  async 'only changes are announced'(){
    const h=await open('panel',52),said=h.$('say').textContent;
    assert.equal(said,'Running, 1 of 3 answered');await h.to(60);assert.equal(h.$('say').textContent,said);
    await h.to(80);assert.equal(h.$('say').textContent,'Running, 2 of 3 answered');
    await h.close();
  },
  async 'the header folds the lanes to small bars'(){
    const h=await open('panel',64);h.$('head').click();
    assert.equal(h.$('body').hidden,true);assert.equal(h.$('mini').hidden,false);assert.equal(h.$('head')['aria-expanded'],'false');
    assert.equal(h.$('mini').children.length,4);h.$('head').click();assert.equal(h.$('body').hidden,false);
    await h.close();
  },
  async 'charged, list price and unknown stay three different facts'(){
    const cases=fixtures.cases,want={
      unknown_charge:['unknown','unavailable (no_usage)'],
      subscription_zero:['$0.0000 (subscription)','unavailable (no_rate)'],
      priced_estimate:['unknown','$0.0440 (pricebook@2026-11-07, never a charge)'],
      metered_charged:['$0.0150','$0.0150 (provider_reported, never a charge)'],
      refused_with_cost:['unknown','$0.0440 (pricebook@2026-11-07, never a charge)']};
    const unknownCost=fixtures.cases.unknown_charge.cost;
    assert.equal(unknownCost.charged_micros,null);
    assert.equal(unknownCost.list_equivalent_micros,null);
    assert.equal(unknownCost.estimate_withheld,'no_usage');
    const subCost=fixtures.cases.subscription_zero.cost;
    assert.equal(subCost.charged_micros,0);
    assert.equal(subCost.list_equivalent_micros,null);
    assert.equal(subCost.estimate_withheld,'no_rate');
    const estCost=fixtures.cases.priced_estimate.cost;
    assert.equal(estCost.charged_micros,null,'priced estimate must never carry a charged amount');
    assert.equal(estCost.list_equivalent_micros,44000);
    assert.equal(estCost.list_basis,'pricebook@2026-11-07');
    const meteredCost=fixtures.cases.metered_charged.cost;
    assert.equal(meteredCost.charged_micros,15000);
    assert.equal(meteredCost.list_equivalent_micros,15000);
    assert.equal(meteredCost.list_basis,'provider_reported');
    const refusedCost=fixtures.cases.refused_with_cost.cost;
    assert.equal(refusedCost.charged_micros,null);
    assert.equal(refusedCost.list_equivalent_micros,44000);
    const rendered=new Set();
    for(const [name,facts] of Object.entries(want)){
      const h=await open('panel',300,{answer:cases[name]});h.lane('Codex').click();await flush();
      const actual=[h.facts().Charged,h.facts()['List-equivalent']];
      assert.deepEqual(actual,facts,name);
      if(['unknown_charge','subscription_zero','priced_estimate'].includes(name))rendered.add(actual.join('|'));
      await h.close();
    }
    assert.equal(rendered.size,3,'three cost/charge cases must render as three distinct facts');
  },
};
(async()=>{
  const only=process.argv[4];
  for(const [name,check] of Object.entries(CHECKS)){
    if(only&&!name.includes(only))continue;
    try{await check()}catch(e){e.message=name+': '+e.message;throw e}
  }
  console.log(JSON.stringify({kind:'simulated_host_dom_model',passed:true,external_network:0,provider_calls:0,checks:Object.keys(CHECKS)}));
})().catch(e=>{console.error(e);process.exit(1)});
