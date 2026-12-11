package cache

import (
	"context"
	"io"
	"sync/atomic"

	"github.com/restic/restic/internal/backend"
)

// UpstreamReadStats counts calls through the cache to its underlying backend
// and bytes actually delivered to consumers. These are not provider HTTP
// request counts or wire bytes (listing responses/retries may differ).
type UpstreamReadStats struct{
	LoadCalls,ListCalls,PackBytes,IndexBytes,SnapshotBytes,OtherBytes uint64
}
type upstreamCounters struct{
	loads,lists,pack,index,snapshot,other atomic.Uint64
}

func (c *Cache) UpstreamReadStats()UpstreamReadStats{
	s:=&c.upstream
	return UpstreamReadStats{s.loads.Load(),s.lists.Load(),s.pack.Load(),s.index.Load(),s.snapshot.Load(),s.other.Load()}
}

type upstreamReader struct{io.Reader; count *atomic.Uint64}
func (r upstreamReader) Read(p []byte)(int,error){
	n,err:=r.Reader.Read(p)
	r.count.Add(uint64(n))
	return n,err
}

func (b *cacheBackend) upstreamLoad(ctx context.Context,h backend.Handle,length int,offset int64,fn func(io.Reader)error)error{
	s:=&b.Cache.upstream
	s.loads.Add(1)
	counter:=&s.other
	switch h.Type{
	case backend.PackFile:counter=&s.pack
	case backend.IndexFile:counter=&s.index
	case backend.SnapshotFile:counter=&s.snapshot
	}
	return b.Backend.Load(ctx,h,length,offset,func(r io.Reader)error{return fn(upstreamReader{r,counter})})
}
