// Reduce downloaded text logs from completed CI jobs. No APFS access.
import { readFileSync, readdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { join } from 'node:path';

const directory = fileURLToPath(new URL('./evidence/',import.meta.url));

function select(log) {
  return log.replace(/^\S+Z /gm,'').split(/\r?\n/)
    .filter(line => /^(RESOURCE |WORKLOAD |MAPPING |NATIVE |SNAPSHOT |RESULT |PAIR |FINISHED |FALLBACK |STREAM |BACKEND |DARWIN_METADATA_OK |RESTORE |WITNESSES |SUPPRESSED |SPLIT_CHANGED |SPARSE_VERIFIED |COUNTS |UNSUPPORTED |Verified |BuildVersion:)|WORKLOAD mode=/.test(line))
    .map(line => line.includes('WORKLOAD mode=') ? line.slice(line.indexOf('WORKLOAD mode=')) : line);
}

function summarize(id) {
  const lines = select(readFileSync(join(directory,id+'.txt'),'utf8'));
  const fields = line => Object.fromEntries([...line.matchAll(/(\w+)=(\S+)/g)].map(
    ([,key,value]) => [key, /^-?\d+(\.\d+)?$/.test(value) ? Number(value) : value]));
  const all = name => lines.filter(x => x.startsWith(name+' ')).map(fields);
  const rs=all('RESOURCE'), jobs=all('WORKLOAD'), back=all('BACKEND'), res=all('RESULT');
  const maps=all('MAPPING'), streams=all('STREAM');
  const rows=[];
  if (!lines.some(l => l.startsWith('Verified ')) || lines.some(l => l.startsWith('FALLBACK '))) {
    throw Error('Unverified job '+id);
  }
  for (const r of res) {
    const {phase,mode}=r;
    const same=x=>x.phase===phase && x.mode===mode;
    const resources=rs.filter(same).filter(x=>x.step!=='fork');
    const w=jobs.find(same), b=back.find(same), s=streams.find(x=>x.phase===phase);
    const m=maps.find(same), seed=maps.find(x=>x.phase===phase && x.mode==='seed');
    if (!w || !resources.length || r.fallback!=='false' || r.equal!=='true' ||
        !lines.includes('FINISHED phase='+phase+' modes=4 failed=false')) {
      throw Error('Incomplete comparison '+id+' '+phase);
    }
    const t=k=>resources.find(x=>x.step===k)?.ms??0;
    const sum=k=>resources.every(x=>Number.isFinite(x[k]) && x[k]>=0)
      ? resources.reduce((n,v)=>n+v[k],0) : '';
    const f=n=>Number(n.toFixed(3));
    rows.push({
      job:id,phase,mode,total_ms:f(sum("ms")),query_ms:t("discovery"),join_ms:t("join"),
      archive_ms:t("archive"),commit_ms:t("commit"),cpu_ms:f(sum("cpu_ms")),
      peak_to_date_B:Math.max(...resources.map(x=>x.rss_B)),
      task_read_B:sum("read_B"),task_write_B:sum("write_B"),
      driver_read_B:sum("driver_read_B"),driver_write_B:sum("driver_write_B"),
      opens:w.opens,file_starts:w.reads,sent_B:w.sent,received_B:w.received,puts:w.puts,gets:w.gets,
      repo_alloc_B:w.disk,load_calls_ms:b?.load_ms??"",save_calls_ms:b?.save_ms??"",
      prior_mapping_B:m?seed?.bytes:"",next_mapping_B:m?.bytes??"",positive_names:m?.positive??"",
      stream_B:m?s?.bytes:"",payload_B:m?s?.payload:"",rechunked:r.rechunked,tree:r.tree
    });
  }
  return rows;
}

if (process.argv[2]==='select') {
  console.log(select(readFileSync(0,'utf8')).join('\n'));
} else {
  const rows = readdirSync(directory).filter(x=>/^\d+\.txt$/.test(x))
    .map(x=>Number(x.slice(0,-4))).sort((a,b)=>a-b).flatMap(summarize);
  console.log([Object.keys(rows[0]),...rows.map(Object.values)].map(row=>row.join('\t')).join('\n'));
}
