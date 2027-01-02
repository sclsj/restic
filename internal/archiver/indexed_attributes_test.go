package archiver

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
)

func TestIndexedWatchAttributes(t *testing.T) {
	a := data.ExtendedAttribute{Name: "a", Value: []byte("bc")}
	b := data.ExtendedAttribute{Name: "ab", Value: []byte("c")}
	when := time.Unix(100, 11)
	digest := func(attrs ...data.ExtendedAttribute) ([32]byte, bool) {
		return WatchAttributeDigest(17, when, when, 501, 20, attrs)
	}
	one, ok := digest(a)
	if !ok {
		t.Fatal("refused eligible attribute")
	}
	for _, attrs := range [][]data.ExtendedAttribute{{b}, {a, b}, {{Name: "a", Value: []byte("ba")}}} {
		if got, ok := digest(attrs...); !ok || got == one {
			t.Fatal("lost key, length, count or content distinction")
		}
	}
	for _, attrs := range [][]data.ExtendedAttribute{nil, {a, a}, {{Name: ""}}, {{Name: "com.apple.ResourceFork"}}, {{Name: "com.apple.decmpfs"}}, {{Name: "oversized", Value: make([]byte, MaxWatchBytes+1)}}} {
		if _, ok := digest(attrs...); ok {
			t.Fatal("accepted ambiguous attribute set")
		}
	}
	n := &data.Node{Inode: 42, Type: data.NodeTypeFile, Links: 1, GenericAttributes: map[data.GenericAttributeType]json.RawMessage{}}
	for _, raw := range []string{"{}", "null", "{\"flags\":32}", "{\"flags\":64}", "{"} {
		n.GenericAttributes[data.TypeDarwinFileMetadata] = json.RawMessage(raw)
		if plainWatch(n) {
			t.Fatal("accepted unsupported flags")
		}
	}
	n.GenericAttributes[data.TypeDarwinFileMetadata] = json.RawMessage("{\"flags\":0}")
	if !plainWatch(n) {
		t.Fatal("expected plain file")
	}
	n.Links = 2
	if plainWatch(n) {
		t.Fatal("hard links require ordinary handling")
	}
}
