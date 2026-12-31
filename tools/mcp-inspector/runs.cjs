const ZERO=Date.parse('2026-12-24T09:00:00Z');
const at=s=>new Date(ZERO+s*1000).toISOString();
const ID={codex:'eng_fixture_codex',gemini:'eng_fixture_gemini',claude:'eng_fixture_claude',synth:'eng_fixture_synthesis'};
const RUNS={
  roles:{id:'eng_fixture_roles',end:30,voices:[
    {id:ID.codex,seat:'codex',label:'@analyst',from:1,first:3,to:18,calls:[]},
    {id:'eng_fixture_checker',seat:'codex',label:'@checker',from:2,first:5,to:30,calls:[]}]},
  panel:{id:'eng_fixture_panel',end:118,voices:[
    {id:ID.codex,seat:'codex',from:2,first:9,to:74,calls:[[16,'Read','reaper/parent.go'],[24,'Bash','go'],[39,'Read','reaper/stranded.go'],[52,'Bash','rg'],[60,'Read','reaper/parent.go']]},
    {id:ID.gemini,seat:'gemini',label:'skeptic',from:3,first:14,to:51,calls:[[19,'read_file','status/query.go'],[33,'run_command','go']]},
    {id:ID.claude,seat:'claude',from:2,first:6,to:96,calls:[[12,'Read','status/query.go'],[35,'Grep',''],[58,'Read','status/query.go']]},
    {id:ID.synth,seat:'codex',synthesis:true,from:97,first:101,to:118,calls:[]}]},
  trouble:{id:'eng_fixture_trouble',end:Infinity,voices:[
    {id:ID.codex,seat:'codex',from:2,first:8,to:88,calls:[[15,'Bash','shasum'],[50,'Read','install.sh']]},
    {id:ID.gemini,seat:'gemini',from:3,first:null,to:7,fail:'sign_in_required',calls:[]},
    {id:ID.claude,seat:'claude',from:2,first:null,to:Infinity,quietAfter:120,calls:[]}]},
  hire:{id:'eng_fixture_hire',hire:true,end:512,gate:447,voices:[
    {id:'eng_fixture_hire_a',seat:'codex',from:4,first:12,to:402,calls:[[40,'Read','supervisor.go'],[260,'Bash','go'],[351,'Edit','supervisor.go']]},
    {id:'eng_fixture_hire_b',seat:'codex',from:4,first:15,to:318,calls:[[51,'Read','lease.go'],[205,'Edit','lease.go']]},
    {id:'eng_fixture_hire_c',seat:'claude',from:5,first:11,to:446,calls:[[66,'Read','lease.go'],[330,'Bash','go']]}]},
  single:{id:'eng_fixture_single',end:40,voices:[
    {id:'eng_fixture_single',seat:'codex',from:1,first:6,to:40,calls:[[12,'Read','go.mod']]}]},
  refused:{id:'eng_fixture_refused',end:1,failed:'no seat answered',voices:[
    {id:ID.codex,seat:'codex',from:0,first:null,to:1,refused:true,fail:'sign_in_required',calls:[]},
    {id:ID.gemini,seat:'gemini',from:0,first:null,to:1,refused:true,fail:'sign_in_required',calls:[]}]},
  short:{id:'eng_fixture_short',end:40,voices:[
    {id:ID.codex,seat:'codex',from:2,first:7,to:40,calls:[[15,'Read','go.mod']]},
    {id:ID.gemini,seat:'gemini',from:0,first:null,to:1,refused:true,fail:'sign_in_required',calls:[]},
    {id:ID.synth,seat:'codex',synthesis:true,from:40,first:null,to:40,refused:true,fail:'synthesis requires at least two successful provider voices; external testimony does not count',calls:[]}]},
  failedhire:{id:'eng_fixture_failedhire',hire:true,end:95,gate:95,failed:'every copy failed',voices:[
    {id:'eng_fixture_failed_a',seat:'codex',from:4,first:12,to:94,fail:'driver_contract_violation',calls:[[40,'Read','supervisor.go']]},
    {id:'eng_fixture_failed_b',seat:'codex',from:4,first:15,to:61,fail:'driver_contract_violation',calls:[[51,'Read','lease.go']]}]},
  mixedhire:{id:'eng_fixture_mixedhire',hire:true,end:97,gate:95,voices:[
    {id:'eng_fixture_mixed_a',seat:'codex',from:4,first:12,to:94,calls:[[40,'Read','supervisor.go']]},
    {id:'eng_fixture_mixed_b',seat:'codex',from:4,first:15,to:61,fail:'driver_contract_violation',calls:[[51,'Read','lease.go']]}]},
  old:{id:'eng_fixture_old',end:0,untimed:true,voices:[
    {id:ID.codex,seat:'codex',from:0,first:0,to:0,calls:[]},
    {id:ID.gemini,seat:'gemini',from:0,first:0,to:0,calls:[]}]},
};
const stateOf=(v,t)=>t<v.from?(v.synthesis?'not_started':'minting'):t<v.to?'invoking':v.fail?'error':'idle';
function timing(run,v,t){
  if(run.untimed||v.refused||t<v.from)return{};
  const x={turn:1,started_at:at(v.from)};
  if(v.first!==null&&t>=v.first)x.first_output_at=at(v.first);
  if(t>=v.to)x.ended_at=at(v.to);
  return{timing:x};
}
function wrap(row,t,next){return{rows:[row],event_parse_errors:0,event_log_missing:false,event_fields_rejected:0,harvested_hidden:0,status_version:'v1:'+t,freshness:{checked_at:at(t),next_check_after_seconds:next},path_overlaps:[],path_overlaps_complete:true}}
function base(id,verb,seat,state){return{engagement_id:id,name:verb+'-'+seat,verb,seat,driver_tier:'cli',state,turns:state==='idle'?1:0,created_at:at(0),lease_state:state,lease:null,disposition:state==='error'?'needs-you':state==='idle'?'recent':'active',decoded_event_count:1,changed_paths:null}}
function voiceRow(run,v,t){
  const state=stateOf(v,t),row={...base(v.id,run.hire?'hire':'ask',v.seat,state),...timing(run,v,t)};
  const calls=v.calls.filter(c=>c[0]<=t).slice(-5).map(([s,name,target])=>({name,started_at:at(s),completed_at:at(s+1),outcome:'ok',...(target?{target_path:target}:{})}));
  if(calls.length)row.recent_calls=calls;
  if(run.hire)row.changed_paths=['internal/peer/supervisor/lease.go','internal/peer/supervisor/supervisor.go'];
  if(v.quietAfter&&t>=v.quietAfter&&state==='invoking'){row.attention_reason='no_seat_output';row.attention_elapsed_seconds=t-v.from}
  return row;
}
function status(name,id,t){
  const run=RUNS[name],voice=run.voices.find(v=>v.id===id),over=t>=run.end;
  if(voice)return wrap(voiceRow(run,voice,t),t,stateOf(voice,t)==='invoking'?5:60);
  if(id!==run.id)throw Error('no such run '+id);
  const row=base(id,run.hire?'hire':'ask','orchestrator',over?(run.failed?'error':'idle'):'invoking');row.turns=0;
  if(over&&run.failed)Object.assign(row,{failure_reason:run.failed,disposition:'needs-you'});
  if(run.hire){
    const claimed=t>=run.gate;
    row.hire_parent={voices:run.voices.length,voice_engagement_ids:run.voices.map(v=>v.id),gate_claimed_by:claimed?run.voices[run.voices.length-1].id:null,...(claimed?{gate_claimed_at:at(run.gate)}:{}),winner_engagement_id:over&&!run.failed?run.voices[0].id:null,...(over&&!run.failed?{gate_source:run.voices.some(v=>v.fail)?'single-success':'tests_passed'}:{}),stuck:false,
      voice_detail:run.voices.map(v=>{const s=stateOf(v,t);return{engagement_id:v.id,seat:v.seat,state:over&&!run.failed&&v!==run.voices[0]?'retired':s,terminal:s==='idle'||s==='error',branch:'hire/'+v.id,lease_state:s==='idle'||s==='error'?null:s,pid:null,has_output:s==='idle'||s==='error',failure_reason:s==='error'?v.fail:null,age_seconds:t,...timing(run,v,t)}})};
  }else row.panel={voices:run.voices.map(v=>{const s=stateOf(v,t);return{engagement_id:v.id,seat:v.seat,...(v.label?{label:v.label}:{}),state:s,terminal:s==='idle'||s==='error',...(v.synthesis?{synthesis:true}:{}),...(s==='invoking'||s==='minting'?{lease_state:s}:{}),has_output:s==='idle',...(s==='error'?{failure_reason:v.fail}:{}),...timing(run,v,t)}})};
  return wrap(row,t,15);
}
module.exports={RUNS,ZERO,status};
