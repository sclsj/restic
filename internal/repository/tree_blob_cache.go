package repository

import (
	"io"
	"os"
	"path/filepath"

	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/restic"
)

// EnableBackupTreeCache is called only by backup, before starting any
// concurrent repository work. Normal cache disabling is respected. Checks,
// restores and maintenance do not use this additional cache.
func (r *Repository) EnableBackupTreeCache() {
	if r.cache!=nil {
		r.treeBlobCacheDir=filepath.Join(r.cache.BaseDir(),r.cfg.ID.String(),"tree-blobs-v1")
	}
}

// BackupTreeCacheStats reports plaintext tree bytes served locally, not
// measured network bytes saved (the ordinary pack cache can also hit).
func (r *Repository) BackupTreeCacheStats()(hits,misses,bytes uint64,enabled bool){
	return r.treeCacheHits.Load(),r.treeCacheMisses.Load(),r.treeCacheBytes.Load(),r.treeBlobCacheDir!=""
}

const maxCachedTreeSize=64*1024*1024

func (r *Repository) cachedTreePath(id restic.ID) string {
	s:=id.String()
	return filepath.Join(r.treeBlobCacheDir,s[:2],s)
}

func (r *Repository) loadCachedTree(id restic.ID,size uint,buf []byte)([]byte,bool) {
	if size>maxCachedTreeSize || r.key==nil {return nil,false}
	f,err:=os.Open(r.cachedTreePath(id))
	if err!=nil {return nil,false}
	defer f.Close()
	st,err:=f.Stat()
	if err!=nil || !st.Mode().IsRegular() || st.Size()!=int64(size)+crypto.Extension {return nil,false}
	raw,err:=io.ReadAll(io.LimitReader(f,int64(size)+crypto.Extension+1))
	if err!=nil || len(raw)!=int(size)+crypto.Extension {return nil,false}
	n:=r.key.NonceSize()
	plain,err:=r.key.Open(buf[:0],raw[:n],raw[n:],nil)
	if err!=nil || len(plain)!=int(size) || restic.Hash(plain)!=id {return nil,false}
	return plain,true
}

// A cache write is never a repository commit. Only current index membership
// can authorize a later lookup. Cache I/O failures are misses, not backup errors.
func (r *Repository) storeCachedTree(id restic.ID,plain []byte,replace bool) {
	if len(plain)>maxCachedTreeSize || r.key==nil {return}
	p:=r.cachedTreePath(id)
	if !replace {if _,err:=os.Stat(p);err==nil{return}}
	if restic.Hash(plain)!=id {return}
	if err:=os.MkdirAll(filepath.Dir(p),0700);err!=nil{return}
	f,err:=os.CreateTemp(filepath.Dir(p),".tree-*")
	if err!=nil{return}
	defer os.Remove(f.Name())
	nonce:=crypto.NewRandomNonce()
	raw:=r.key.Seal(append([]byte(nil),nonce...),nonce,plain,nil)
	n,err:=f.Write(raw)
	closeErr:=f.Close()
	if err!=nil || n!=len(raw) || closeErr!=nil{return}
	_ = os.Rename(f.Name(),p)
}
