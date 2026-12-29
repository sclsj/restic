"""Cross-check retained hosted evidence. No raw streams or binary images."""
from pathlib import Path
import re
assert __debug__
here=Path(__file__).parent
for build,static,live,catalog,fuzz,compression in [
    ("24H241",161810214052,161809742262,161814190544,162166425223,162168669367),
    ("25G342",161810213459,161809741768,161814191230,162166424651,162168669760),
]:
    def read(job):
        text=(here/f"{job}.txt").read_text()
        assert build in text,job
        return text
    def count(text,pattern,n):
        hits=re.findall("^"+pattern,text,re.M)
        assert len(hits)==n,(build,pattern,len(hits),n)
        return hits
    image=read(static)
    count(image,"KARCH 0x1000007",1)
    count(image,"DISPATCH APFSStream",6)
    count(image,"EDGE APFSStreamRestore.* bl delta_validate_op",2)
    count(image,"KEDGE .*methodDeltaCreateChunk.* call _delta_emit_dstream_write$",3)
    count(image,"KEDGE .*methodDeltaRestoreChunk.* call _delta_restore_clone_dstream_range$",1)
    first=read(live)
    count(first,"WITNESS ",3)
    count(first,"QUESTION AB ",2)
    count(first,"QUESTION AC ",1)
    count(first,"RECEIVER ",0)
    def framing(text,n):
        count(text,"ENDPOINT_MATCH True",n)
        for wire,actual in count(text,r"CHECKSUM (\S+) (\S+)",n):assert wire==actual
        count(text,r"WIRE .*unsupported \[\]",n)
    small=read(catalog)
    framing(small,4)
    count(small,r"INHERIT AB right/1 .*size 131072 write_bytes 0$",1)
    count(small,r"INHERIT AB snapshot-child .*size 131072 write_bytes 32768$",1)
    count(small,r"CATALOG_DIFF (ZA|AB|BC|AC) 0 \{\}",4)
    count(small,r"COMPOSITION 0$",1)
    count(small,"CATALOG_OK",1)
    full=read(fuzz)
    framing(full,3)
    count(full,"COUNTS 723 applied 722 ",1)
    count(full,r"ACL_DECODED 68 1 > ",4)
    count(full,"NATIVE_SILENT 26 stale 0",1)
    count(full,"MODEL (AB|ZB) entries 1542 ",2)
    count(full,r"CATALOG_DIFF (ZA|AB|ZB) 0 \{\}",3)
    count(full,"COMPOSITION 0",1)
    count(full,"MUTATION_CATALOG_OK",1)
    zipdata=read(compression)
    framing(zipdata,4)
    count(zipdata,r"RAW_BOUNDARY .*mismatch [1-9]",4)
    count(zipdata,r"LOGICAL_BOUNDARY .* differences 0 \[\]",4)
    count(zipdata,r"CANDIDATES .* unexplained \[\]",3)
    count(zipdata,r"COMPRESSION_BOUNDARY_CONFIRMED",1)
    print("CHECKED",build,"catalog=4 mutation=3 compression=4 receiver=unconfirmed")
