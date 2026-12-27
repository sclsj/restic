import {readFileSync,readdirSync} from "node:fs";
const base=new URL("./shadow-evidence/",import.meta.url);

function reduceJob(id, lines) {
  const fields = line => Object.fromEntries([...line.matchAll(/(\w+)=(\S+)/g)].map(
    ([,k,v])=>[k,/^-?\d+(\.\d+)?$/.test(v) ? Number(v) : v]));
  const build=lines.find(x=>x.startsWith('BuildVersion:')).split(/\s+/)[1];
  const modes=['forced','walk','indexed','neighborhood'];
  const completed=lines.filter(x=>x.startsWith('FINISHED ')).map(fields);
  if(!completed.length || !lines.some(x=>x.startsWith('Verified ')) ||
     lines.some(x=>x.startsWith('FALLBACK '))) throw Error('incomplete '+id);
  const out=[];
  for (const {phase,modes:n,failed} of completed) {
    const all=key=>lines.filter(x=>x.startsWith(key+' ')).map(fields).filter(x=>x.phase===phase);
    const results=all('RESULT');
    if(n!==4 || failed!=='false' || results.length!==4 || new Set(results.map(x=>x.tree)).size!==1 ||
       results.some(x=>x.tree_equal!=='true' || x.fallback!=='false' || x.equal!=='true')) throw Error('tree '+id);
    if(all('SHADOW').some(x=>x.mode.startsWith('omit-') && (x.rejected!=='true' || !x.differences))) throw Error('bad omission '+id);
    const resource=(mode,step)=>all('RESOURCE').find(x=>x.mode===mode && x.step===step);
    const common=[resource('replication','discovery'),resource('replication','join'),resource('indexed','plan')];
    const f=n=>Number(n.toFixed(3));
    const marker=lines.findIndex(x=>x.startsWith('PAIR '+phase+' '));
    const capture=f(Number(lines.slice(0,marker).filter(x=>x.startsWith('SNAPSHOT ')).at(-1).split(' ')[3])*1000);
    const seed=all('INDEX')[0], owners=all('MAPPING').find(x=>x.mode==='seed');
    for(const mode of modes) {
      const candidate=mode==='indexed'||mode==='neighborhood';
      const w=all('WORKLOAD').find(x=>x.mode===mode), a=resource(mode,'archive');
      const b=all('BACKEND').find(x=>x.mode===mode), s=all('SHADOW').find(x=>x.mode===mode);
      if(!results.find(x=>x.mode===mode) || !w || (candidate && (!s || s.rejected!=='false'||s.differences))) throw Error('bad result '+id);
      const parts=candidate?[...common,a]:[a];
      const sum=k=>parts.every(x=>Number.isFinite(x[k])&&x[k]>=0)?f(parts.reduce((acc,x)=>acc+x[k],0)):'';
      const total=sum('ms'),mount=resource('shared','mount').ms,fork=resource(mode,'fork').ms;
      out.push({job:id,build,phase,mode,
        capture_ms:capture,mount_ms:mount,fork_ms:fork,
        stream_ms:candidate?common[0].ms:0,join_ms:candidate?common[1].ms:0,plan_ms:candidate?common[2].ms:0,
        archive_ms:a.ms,measured_ms:total,with_setup_ms:f(capture+mount+fork+total),
        cpu_ms:sum('cpu_ms'),peak_to_date_B:a.rss_B,task_read_B:sum('read_B'),task_write_B:sum('write_B'),
        driver_read_B:sum('driver_read_B'),driver_write_B:sum('driver_write_B'),
        opens:w.opens,file_starts:w.reads,visited_dirs:s?.visited_dirs??'',listed:s?.listed??'',
        reused_dirs:s?.reused_dirs??'',reused_leaves:s?.reused_leaves??'',
        puts:w.puts,gets:w.gets,sent_B:w.sent,received_B:w.received,repo_alloc_B:w.disk,
        load_ms:b.load_ms,save_ms:b.save_ms,
        stream_B:candidate?all('STREAM')[0].bytes:'',payload_B:candidate?all('STREAM')[0].payload:'',
        seed_ms:f(resource('seed','archive').ms+resource('seed','commit').ms),
        paths_B:seed.bytes,paths:seed.rows,exception_B:owners.bytes,prior_stream_ms:resource('prior','discovery')?.ms??'',
        tree:results[0].tree});
    }
  }
  return out;
}

const rows=readdirSync(base).filter(name=>/^\d+\.txt$/.test(name))
 .sort((a,b)=>parseInt(a)-parseInt(b))
 .flatMap(name=>reduceJob(parseInt(name),readFileSync(new URL(name,base),"utf8").split(/\r?\n/)));
console.log([Object.keys(rows[0]),...rows.map(Object.values)].map(x=>x.join("\t")).join("\n"));
