package document

import (
	"runtime"
	"testing"
)

func TestDetachedNodeLifetime(t *testing.T) {
	doc := New()
	held := doc.CreateElement("button")
	held.SetHostData(held)
	doc.Root().SetHostData("root")
	// Model a wrapper pointing back at its node. The key registry must
	// allow collection of the cycle when the script drops its last handle.
	for range 4096 {
		n := doc.CreateElement("button")
		n.SetHostData(n)
		if _, err := doc.Root().AppendChild(n); err != nil {
			t.Fatal(err)
		}
		n.Remove()
	}
	runtime.GC()
	runtime.GC()
	live := 0
	for _, ref := range doc.nodes {
		if ref.Value() != nil {
			live++
		}
	}
	t.Logf("after 4096 detachments: %d live nodes (document + held)", live)
	if live > 3 {
		t.Fatalf("retained %d nodes after detachments", live)
	}
	if n, ok := doc.NodeByKey(held.Key()); !ok || n.HostData() != held {
		t.Fatal("lost held wrapper")
	}
	doc.ClearHostData()
	if held.HostData() != nil || doc.Root().HostData() != nil {
		t.Fatal("retained wrapper after disposal")
	}
}
