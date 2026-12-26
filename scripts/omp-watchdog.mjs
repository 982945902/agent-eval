import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync, renameSync, existsSync, mkdtempSync, rmSync } from 'node:fs'
import { homedir, tmpdir } from 'node:os'
import { pathToFileURL } from 'node:url'
import { basename, join } from 'node:path'
import { createHash } from 'node:crypto'

const home = homedir()
const tern = '/Applications/Tern.app/Contents/MacOS/tern'
const stateFile = home + '/.agent-autoloop/omp-liveness.json'
function run(bin, args) {
  return execFileSync(bin, args, {timeout: 5000, encoding: 'utf8', maxBuffer: 8 << 20, stdio: ['ignore','pipe','pipe']})
}
function query(path, sql) {
  return JSON.parse(run('/usr/bin/sqlite3', ['-readonly','-json',home+path,sql]) || '[]')
}
export function nativeJoin(sample, pid) {
  const main = sample.split('com.apple.main-thread')[1]?.split(/\n\s*\d+ Thread_/)[0]
  return sample.startsWith(`Analysis of sampling omp (pid ${pid}) `) && !!main && /pi_natives[^\n]*\.node[^]*?_pthread_join[^]*?__ulock_wait/.test(main)
}
export function check(row, previous, now, inspect) {
  const {offline,quiet,progress,working,pid} = row
  const same = previous?.pid === pid && previous.start === row.start && previous.progress === progress && previous.offline === offline && now-previous.at <= 240000 && now >= previous.at
  const since = same ? previous.since : now
  const out = {...row,at:now,since,state:working?'working':'idle'}
  if (!Number.isFinite(quiet) || quiet < 90000 || progress > now-90000) return out
  const disconnected = offline > 0 && offline <= now-90000
  if (!disconnected && !(working && quiet >= 300000)) return out
  out.state = disconnected?'disconnected':'waiting'
  if (!same || now-since<45000) return out
  if (previous.reported) return {...out,state:previous.state,reported:true}
  if (inspect()) out.state='native_join'
  else if (disconnected && working && now-since>=600000) out.state='unresponsive'
  return out
}
function sample(pid) {
  const dir=mkdtempSync(join(tmpdir(),'omp-live-'))
  try {
    const path=join(dir,'stack')
    run('/usr/bin/sample',[String(pid),'1','10','-file',path])
    return nativeJoin(readFileSync(path,'utf8'),pid)
  } finally {rmSync(dir,{recursive:true,force:true})}
}
function identify(pane) {
  const p=JSON.parse(run(tern,['process',String(pane),'--json']))
  const proc=p.foreground??p.child
  if(!proc || !/^(omp|\d+\.\d+\.\d+)$/.test(proc.name) || !Number.isSafeInteger(proc.pid) || proc.pid<=1) return
  const start=run('/bin/ps',['-p',String(proc.pid),'-o','lstart=']).trim()
  return {pid:proc.pid,start}
}
export function abandoned(task,now) {
  return task.offline_since > 0 && task.updated_at > 0 &&
    now - Math.max(task.offline_since,task.updated_at) >= 600000
}
function main() {
  const dry=process.argv.includes('--dry-run')
  const prior=existsSync(stateFile)?JSON.parse(readFileSync(stateFile)):{}
  const panes=JSON.parse(run(tern,['inspect','--json'])).panes
  const owners=query('/.agent-intercom/v2/intercom.sqlite',`select native_id,offline_since from sessions where adapter_kind='omp' and archived=0`)
  const activity=query('/.local/share/agent-eval/eval.sqlite',`select json_extract(event,'$.session_id') id,max(json_extract(event,'$.at')) last from events where seq>(select max(seq)-2048 from events) and json_extract(event,'$.source')='omp' group by 1`)
  const current={}
  for(const p of panes){
    if(p.hibernated||p.exited!=null||!p.omp_session_file||p.identity?.hops?.some(x=>x.method!=='local'))continue
    const id=basename(p.omp_session_file).match(/_([0-9a-f-]{36})\.jsonl$/)?.[1]
    if(!id)continue
    const owner=owners.filter(x=>x.native_id===id)
    const offline=owner.length===1?owner[0].offline_since:null
    if(!offline && (!p.working || p.quiet_ms<300000))continue
    let proc
    try{proc=identify(p.pane)}catch{continue}
    if(!proc)continue
    const last=activity.find(x=>x.id===id)?.last
    const snapshot=query('/.local/share/foldport/state/prompt-metrics.sqlite',`select json_extract(snapshot,'$.at') last from prompt_metrics where session='${id}'`)
    const progress=Math.max(Date.parse(last)||0,...snapshot.map(x=>Date.parse(x.last)||0))
    const row={...proc,offline,working:p.working,quiet:p.quiet_ms,progress,pane:p.pane}
    const item=check(row,prior[id],Date.now(),()=>dry?false:sample(proc.pid))
    current[id]=item
    if(dry||item.reported||!['native_join','unresponsive'].includes(item.state))continue
    const fresh=identify(p.pane)
    if(fresh?.pid!==proc.pid||fresh.start!==proc.start)continue
    const key=createHash('sha256').update([id,proc.pid,proc.start,item.since].join(':')).digest('hex')
    const evidence=`OMP ${id} pane ${p.pane} pid ${proc.pid}, quiet ${Math.floor(p.quiet_ms/1000)}s, offline ${offline??'unknown'}, last activity ${progress}. ${item.state==='native_join'?'main thread: pi_natives → pthread_join → ulock_wait':'疑似无进展，未确认阻塞位置'}。仅诊断，未经确认不要终止进程、重放或重载。`
    run(home+'/.local/bin/kata',['create',`OMP 存活告警 ${id.slice(0,8)} ${proc.pid} ${item.state}`,'--project','agent-eval','--label','eval-intake','--label','eval-signal','--priority','1','--body',evidence,'--idempotency-key',key,'--force-new','--json'])
    item.reported=true
  }
  const tasks=query('/.agent-intercom/v2/intercom.sqlite',`SELECT t.id,t.updated_at,s.offline_since,s.native_id FROM tasks t JOIN sessions s ON s.id=t.assignee_id WHERE t.state='in_progress' AND s.adapter_kind='omp' AND s.offline_since IS NOT NULL`)
  for(const task of tasks){
    if(!abandoned(task,Date.now()) || current[task.native_id]?.reported)continue
    const key=createHash('sha256').update(JSON.stringify([task.id,task.native_id,task.offline_since])).digest('hex')
    current[key]={state:'owner_offline',reported:prior[key]?.reported}
    if(dry||current[key].reported)continue
    run(home+'/.local/bin/kata',['create',`OMP 任务负责人离线 ${key.slice(0,12)}`,'--project','agent-eval','--label','eval-intake','--label','eval-signal','--priority','1','--body',`Intercom task ${task.id} 进行中，负责人离线时间戳 ${task.offline_since}，最后更新时间戳 ${task.updated_at}。请核实任务状态，不自动交接、重放或停止进程。`,'--idempotency-key',key,'--force-new','--json'])
    current[key].reported=true
  }
  if(!dry){const file=stateFile+'.'+process.pid;writeFileSync(file,JSON.stringify(current),{mode:0o600});renameSync(file,stateFile)}
  console.log(JSON.stringify({panes:panes.length,observed:Object.values(current).map(x=>[x.pid,x.state])}))
}
if(process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href)main()
