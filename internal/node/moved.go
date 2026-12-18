package node

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/websocket"

	"github.com/betterbotbureau/linkus/internal/identity"
	"github.com/betterbotbureau/linkus/internal/protocol"
)

// A node's ID can change while it runs: its owner gave this device
// another of their IDs from their Link.us account (the service closes the
// connection with protocol.CloseMoved), or an unused registration was
// reclaimed. The node then takes the ID its key holds now and starts
// again, since much of a running node was set up with the old one.

// ErrMoved reports that the service moved this node's ID.
var ErrMoved = errors.New("this node's ID was moved to another device from its owner's Link.us account")

func isMoved(err error) bool {
	return websocket.CloseStatus(err) == websocket.StatusCode(protocol.CloseMoved)
}

// idChangedFile notes the last change of ID, for the settings page.
const idChangedFile = "id_changed.json"

// IDChange is a change of this node's ID.
type IDChange struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
}

// AdoptID makes got this node's ID when it differs from the one it has:
// stored, noted for the owner, and the offline page sent again under the
// new ID. It reports whether the ID changed.
func AdoptID(dataDir string, id *identity.Identity, got string, log *slog.Logger) bool {
	if got == "" || got == id.NodeID {
		return false
	}
	old := id.NodeID
	if err := id.SetNodeID(got); err != nil {
		log.Error("store node ID", "error", err)
		return false
	}
	log.Warn("this node has a new ID", "old", old, "new", got)
	if data, err := json.Marshal(IDChange{From: old, To: got, At: time.Now().UTC()}); err == nil {
		os.WriteFile(filepath.Join(dataDir, idChangedFile), data, 0o600) //nolint:errcheck // a note only
	}
	saveMirroredHash(dataDir, "", log)
	return true
}

// LastIDChange returns the node's last change of ID, if any.
func LastIDChange(dataDir string) (IDChange, bool) {
	var c IDChange
	data, err := os.ReadFile(filepath.Join(dataDir, idChangedFile))
	if err != nil || json.Unmarshal(data, &c) != nil || c.To == "" {
		return IDChange{}, false
	}
	return c, true
}
