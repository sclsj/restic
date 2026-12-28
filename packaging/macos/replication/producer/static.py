"""Read only the installed system images and our own APFS.framework mapping.
Emit call edges, identifiers and offsets only. No IOConnect or stream calls."""
from pathlib import Path
import capstone as cs
import os, subprocess as sp, struct, re, collections, bisect, mmap
assert os.environ['RUNNER_ENVIRONMENT']=='github-hosted' and os.geteuid()!=0
src=Path(__file__).parents[1]/'interfaces.py'
exec(src.read_text().split('strings=sectionData')[0].replace('print("EXPORT",symbol)','pass'))
print("BUILD",sp.check_output(["sw_vers","-buildVersion"],text=True).strip())
print("ENTRIES",*[x for x in allnames if x.startswith("_APFSStream")])
def sx(x,bits):return (x^(1<<(bits-1)))-(1<<(bits-1))
def branches(code,start):
    for i,(w,) in enumerate(struct.iter_unpack("<I",code[:len(code)//4*4])):
        if w>>26 in (5,37):
            yield i*4,"bl" if w>>26==37 else "b",start+4*i+4*sx(w&0x3ffffff,26)
def recent(code,i):
    for j in range(i-4,max(-1,i-100),-4):
        w=struct.unpack_from("<I",code,j)[0]
        if w&0x7f80001f==0x52800001:return hex(((w>>5)&65535)<<(16*((w>>21)&3)))
        if w>>26==37:break
    return "-"
textva,textlen=sections[b"__TEXT",b"__text"]
def stub(dst):
    try:
        seq=list(cs.Cs(cs.CS_ARCH_ARM64,cs.CS_MODE_LITTLE_ENDIAN).disasm(mapped(dst,16),dst))
        if len(seq)<3 or seq[0].mnemonic!="adrp":return
        loc=int(seq[0].op_str.split("#")[-1],0)
        if seq[1].mnemonic=="add":loc+=int(seq[1].op_str.split("#")[-1],0)
        elif seq[1].mnemonic=="ldr":loc+=int(seq[1].op_str.split("#")[-1].rstrip("]"),0) if "#" in seq[1].op_str else 0
        else:return
        ptr=loc if seq[2].mnemonic=="br" and seq[1].mnemonic=="add" else struct.unpack("<Q",mapped(loc,8))[0]&0xffffffffffff
        hit=locate(ptr)
        if hit and hit.symbol and hit.entry==ptr:return hit.symbol.decode(errors="replace")
    except (ValueError,IndexError):pass
def framework(fn):
    start=address(fn)
    a=locate(start)
    if not a or a.base!=base:return
    limit=min(16384,textva+slide+textlen-start)
    if limit<=0:return
    for off in range(4,limit,4):
        d=locate(start+off)
        if d and d.entry and d.entry>start:
            limit=off
            break
    code=mapped(start,limit)
    print("FUNCTION",fn,hex(start-base),limit)
    if fn in ("APFSStreamCreateRead","APFSStreamRestoreWrite","APFSStreamRestorePrepare","APFSStreamRestoreFinish"):
        engine=cs.Cs(cs.CS_ARCH_ARM64,cs.CS_MODE_LITTLE_ENDIAN)
        ins=list(engine.disasm_lite(code,start))
        for pc,_,mn,ops in ins:
            if mn in ("cmp","cmn","ccmp","tst","mvn") or mn.startswith("crc32") or any(x in ops for x in ("#0x89]","#0x81]","#0x8d]")):
                print("CHECK",fn,hex(pc-base),mn,ops)

    for i,op,dst in branches(code,start):
        if start<=dst<start+limit:continue
        target=locate(dst)
        if not target:continue
        name=target.symbol.decode(errors="replace") if target.symbol and target.entry==dst else "internal+"+hex(dst-base) if target.base==base else "unknown"
        if name.startswith("internal+"):
            name=stub(dst) or name
            if recent(code,i) in ("0x24","0x25","0x26","0x27","0x28","0x31"):
                print("DISPATCH",fn,hex(start+i-base),hex(dst-base),recent(code,i),name," ".join(l[2] for l in cs.Cs(cs.CS_ARCH_ARM64,cs.CS_MODE_LITTLE_ENDIAN).disasm_lite(mapped(dst,16),dst)))
        if name=="delta_validate_op" and fn=="APFSStreamRestoreWrite":
            end=next((off for off in range(4,4096,4) if (dl:=locate(dst+off)) and dl.entry and dl.entry>dst),4096)
            asm=list(cs.Cs(cs.CS_ARCH_ARM64,cs.CS_MODE_LITTLE_ENDIAN).disasm_lite(mapped(dst,end),dst))
            for pc,_,mn,ops in asm:
                if mn in ("cmp","cmn","ccmp","tst","mvn","ldur","ldr","ldrb","ldrh") or mn.startswith("crc32"):
                    print("VALIDATOR",hex(pc-base),mn,ops)

        if name.startswith(("internal+","unknown")) or re.search("IOConnect|apfs|delta|uuid|checksum|crc|stream|SHA|memcmp|IOService|compression",name,re.I):
            print("EDGE",fn,hex(start+i-base),op,name,"recent_mov_w1",recent(code,i))
for sym in sorted(allnames):
    if sym.startswith("_APFSStream") and not sym.startswith("_APFSStreamError"):
        try:framework(sym[1:])
        except (AttributeError,ValueError) as exc: print("UNRESOLVED",sym,str(exc)[:80])
for s in sorted(set(sectionData(b"__TEXT",b"__cstring").split(b"\0"))):
    if re.search(rb"stream\.(restore|create)|delta_(restore|create)|invalid (record|stream)|mismatched (snapshot|volume)|stream (crc|checksum)",s,re.I):
        print("DIAGNOSTIC",s[:175].decode(errors="replace"))
tool="/usr/sbin/asr"
for l in sp.check_output(["otool","-tvV",tool],text=True,errors="replace").splitlines():
    if re.search(r"\b(?:bl|b)\s.*stub for: _APFSStream",l):print("ASR",l.strip())
# Publicly readable standalone Mach-O / fileset images, if present.
def commands(m,pos):
    magic,_,_,kind,n,size=struct.unpack_from("<6I",m,pos)
    assert magic==0xfeedfacf and n<100000 and size<len(m)
    cur=pos+32
    for j in range(n):
        op,width=struct.unpack_from("<II",m,cur)
        assert width>=8 and cur+width<=pos+32+size
        yield op,cur
        cur+=width
def inspect(m,start):
    cpu=struct.unpack_from("<I",m,start+4)[0]
    print("KARCH",hex(cpu))
    syms=None
    sections=[]
    for op,i in commands(m,start):
        if op==0x2:syms=struct.unpack_from("<4I",m,i+8)
        if op==0x1b:print("KEXT_UUID",m[i+8:i+24].hex())
        if op==0x19:
            n=struct.unpack_from("<I",m,i+64)[0]
            assert n<200
            for j in range(n):
                name,seg,va,length,off=struct.unpack_from("<16s16sQQI",m,i+72+j*80)
                if name.rstrip(b"\0")==b"__text":sections.append((va,length,off))
    print("KEXT_TABLE",syms,"TEXT",sections)
    if not syms:return
    off,count,strings,size=syms
    assert count<1000000 and strings+size<=len(m)
    symbols={}
    for j in range(count):
        k,typ,sec,_,addr=struct.unpack_from("<IBBHQ",m,off+16*j)
        if k>=size or not addr or not sec:continue
        end=m.find(b"\0",strings+k,strings+size)
        if end<0:continue
        symbols[addr]=m[strings+k:end].decode("ascii",errors="replace")
    keys=sorted(symbols)
    print("DELTA_NAMES",*[s for a,s in symbols.items() if "delta" in s.lower() and "kalloc" not in s][:100])
    targets={a:s for a,s in symbols.items() if "kalloc" not in s and re.search("delta|stream_(?:restore|create)|delta_(?:create|restore|emit|apply|parse|validate|receive|compare|write|read|finish|verify|process|replay|commit|check|canonical)|stream_(?:restore|create)",s,re.I)}
    print("KEXT_SYMBOLS",len(keys),len(targets))
    for addr,name in sorted(targets.items()):
        print("KFUNCTION",hex(addr),name)
        for va,length,offset in sections:
            if not va<=addr<va+length:continue
            p=bisect.bisect_right(keys,addr)
            end=min(keys[p] if p<len(keys) else va+length,addr+65536)
            code=m[offset+addr-va:offset+end-va]
            if cpu==0x1000007:
                engine=cs.Cs(cs.CS_ARCH_X86,cs.CS_MODE_64)
                instructions=list(engine.disasm_lite(code,addr))
                if "_delta_restore_verify_compatibility"==name:
                    for pc,_,mn,ops in instructions:
                        if mn in ("cmp","test","and","xor","or","sub","shr","movzx"):
                            print("COMPAT",hex(pc),mn,ops)
                hits=[]
                for num,(pc,sz,mn,operands) in enumerate(instructions):
                    if mn not in ("call","jmp") or not operands.startswith("0x"):continue
                    dst=int(operands,16)
                    if dst in symbols and not addr<=dst<end:
                        hits.append((pc-addr,mn,dst))
                        if re.search("emit_dstream_write|key_compare|verify_compatibility|clone_dstream_range|delta_validate_op|memcmp",symbols[dst]):
                            if "methodDeltaCreateChunk" in name and symbols[dst] in ("_delta_emit_dstream_write","_apfs_key_compare"):
                                for j,(_,_,kind,args) in enumerate(instructions[max(0,num-38):num+24]):
                                    if kind in ("cmp","test","sub","add","imul","shl","shr","je","jne","call","and","xor","lea","cmova","cmovb"):
                                        print("DECISION",hex(pc),j-38,kind,args)
                            # Keep operation names and control flow only.
                            print("CONTEXT",name,hex(pc),symbols[dst]," ".join(k[2] for k in instructions[max(0,num-14):num+4]))
                print("ROUTINE",name,len(instructions),len(hits))
            elif cpu==0x100000c:
                hits=branches(code,addr)
            else:continue
            for i,op,dst in hits:
                if dst in symbols and not addr<=dst<end:
                    print("KEDGE",name,hex(addr+i),op,symbols[dst])
    return len(targets)
for file in dict.fromkeys([Path("/System/Library/Extensions/apfs.kext/Contents/MacOS/apfs"),*Path("/System/Library/KernelCollections").glob("*.kc"),Path("/System/Library/KernelCollections/BootKernelExtensions.kc")]):
    print("PATH",file)
    try:
        with file.open("rb") as f,mmap.mmap(f.fileno(),0,access=mmap.ACCESS_READ) as m:
            print("FORMAT",m[:4].hex(),len(m))
            if m[:4]!=b"\xcf\xfa\xed\xfe":continue
            if file.name=="apfs":inspect(m,0)
            for op,i in commands(m,0):
                if op!=0x80000035: continue
                va,offset,key=struct.unpack_from("<QQI",m,i+8)
                name=m[i+key:m.find(b"\0",i+key,i+key+256)]
                if name.lower().endswith(b".apfs"):
                    print("FILESET_ENTRY",name,offset)
                    inspect(m,offset)
    except (OSError,ValueError,struct.error,AssertionError) as e:print("UNAVAILABLE",type(e).__name__,str(e)[:120])
print("INSPECTION_DONE")
