package archiver

import (
	"encoding/binary"
	"encoding/json"
	"path"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
)

type watchSource interface {
	ReplicationStream(uint64) uint64
	VetoParentReuse(uint64) bool
}

// This check runs before observe replaces a posting in the writable transaction.
// A marked file needs a separate, positive inode-only proof. A watch alone can never override a direct mark.
func (p *indexedPass) refreshCandidate(name string, previous *data.Node, fi *fs.ExtendedFileInfo, meta fs.File) bool {
	if p.policy == nil || p.parent == nil || p.delta == nil || p.rebuilding || p.ranges != nil || p.nameMarks[name] || p.blockedDirs[path.Dir(name)] || !indexedName(p.root, name) {
		return false
	}
	if !fi.Mode.IsRegular() || fi.Size <= 0 || !canReuseParentFile(fi, previous, 0) || !plainWatch(previous) {
		return false
	}
	src, ok := meta.(watchSource)
	if !ok || src.VetoParentReuse(fi.Inode) || p.tx == nil || p.tx.DB() == nil {
		return false
	}
	id := src.ReplicationStream(fi.Inode)
	if id == 0 || p.delta.CheckIndexedStream(fi.Inode, id) != nil {
		return false
	}
	b, w := p.tx.Bucket(postingsBucket), p.tx.Bucket(watchesBucket)
	if b == nil || w == nil || p.checkPosting(fi.Inode, name, 1, true) != nil {
		return false
	}
	if binary.BigEndian.Uint64(b.Get(posting(fi.Inode, name))[1:]) != id {
		return false
	}
	if p.marked[name] {
		return p.policy.AccessMatch != nil && id == fi.Inode && p.delta.SingleOwnerUpdate(id) && p.policy.AccessMatch(name, id, fi.Size)
	}
	return p.policy.RefreshWatch && p.watches > 0 && len(previous.ExtendedAttributes) != 0 && validWatch(w.Get([]byte(name))) && !p.delta.Contains(id) && !p.delta.Contains(fi.Inode)
}

func plainWatch(n *data.Node) bool {
	if n == nil || n.Error != "" || n.Type != data.NodeTypeFile || n.Links != 1 || n.Inode == 0 || n.GenericAttributes[data.TypeDarwinSparseExtents] != nil || n.GenericAttributes[data.TypeDarwinSparse] != nil {
		return false
	}
	var md struct{ Flags *uint32 }
	if json.Unmarshal(n.GenericAttributes[data.TypeDarwinFileMetadata], &md) != nil || md.Flags == nil || *md.Flags != 0 {
		return false
	}
	for _, attr := range n.ExtendedAttributes {
		if attr.Name == "com.apple.decmpfs" {
			return false
		}
	}
	return true
}
