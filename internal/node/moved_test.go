package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/betterbotbureau/linkus/internal/identity"
)

// A new ID is stored, noted for the settings page, and the offline page
// is sent again under it.
func TestAdoptID(t *testing.T) {
	dir := t.TempDir()
	id, _, err := identity.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := id.SetNodeID("11111111"); err != nil {
		t.Fatal(err)
	}
	saveMirroredHash(dir, "abc", testLogger())
	if AdoptID(dir, id, "11111111", testLogger()) || AdoptID(dir, id, "", testLogger()) {
		t.Fatal("the same ID, or none, is no change")
	}
	if _, ok := LastIDChange(dir); ok {
		t.Fatal("a change noted without one")
	}
	if !AdoptID(dir, id, "22222222", testLogger()) {
		t.Fatal("not adopted")
	}
	again, err := identity.Load(dir)
	if err != nil || again.NodeID != "22222222" {
		t.Fatalf("stored: %v %v", again, err)
	}
	c, ok := LastIDChange(dir)
	if !ok || c.From != "11111111" || c.To != "22222222" {
		t.Fatalf("noted %+v", c)
	}
	if h := readMirroredHash(dir); h != "" {
		t.Fatalf("the offline page isn't sent again: %q", h)
	}
	if _, err := os.Stat(filepath.Join(dir, idChangedFile)); err != nil {
		t.Fatal(err)
	}
}
