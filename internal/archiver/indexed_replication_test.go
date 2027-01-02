package archiver

import (
	"context"
	"testing"

	"github.com/restic/restic/internal/data"
)

func TestIndexedPassIsolation(t *testing.T) {
	validate := func(context.Context) error { return nil }
	begin := func(p *indexedPass, o Options) error {
		return p.begin(o, []string{"src"}, SnapshotOptions{ParentSnapshot: p.parent, ValidateSource: validate})
	}
	for _, o := range []Options{{}, {ForceReadFiles: true, BootstrapParent: true}, {ForceReadFiles: true, NativeChanged: func(uint64) bool { panic("native called") }}, {ForceReadFiles: true, ResumeJournal: &ResumeJournal{}}} {
		if begin(&indexedPass{root: "/src"}, o) == nil {
			t.Fatal("accepted incompatible options")
		}
	}
	p := &indexedPass{root: "/src", marked: map[string]bool{"/src/dirty": true}}
	o := Options{ForceReadFiles: true}
	if begin(p, o) != nil || begin(p, o) == nil {
		t.Fatal("pass must be single use")
	}
	n := &data.Node{Type: data.NodeTypeDir}
	if p.reuse("/src/quiet", n) {
		t.Fatal("seed cannot reuse")
	}
	p.parent = &data.Snapshot{}
	for _, name := range []string{"/src/dirty", "/src2/quiet", "/src/../src/quiet", "/src//quiet", "relative"} {
		if p.reuse(name, n) {
			t.Fatal("unsafe reuse", name)
		}
	}
	if p.reuse("/src/quiet", nil) || !p.reuse("/src/quiet", n) {
		t.Fatal("incorrect proposal reuse")
	}
}
