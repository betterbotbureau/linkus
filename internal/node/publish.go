package node

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// The publish switch: a file in the data directory,
// so the CLI, the owner and an agent can all flip it, and a running node
// notices without IPC. Unpublished, the site is not served: Link.us
// shows visitors the offline page, and the node refuses the site's
// channels. The node stays connected to Link.us either way, and the
// local preview keeps working.

const (
	publishFile  = "published"
	publishPoll  = 2 * time.Second
	publishOn    = "on"
	publishOff   = "off"
	publishOnB   = publishOn + "\n"
	publishOffB  = publishOff + "\n"
	publishPerms = 0o600
)

// LoadPublished reports the publish state. A missing or unreadable file
// means published: identities that predate the switch stay live.
func LoadPublished(dataDir string) bool {
	data, err := os.ReadFile(filepath.Join(dataDir, publishFile))
	if err != nil {
		return true
	}
	return strings.TrimSpace(string(data)) != publishOff
}

// SavePublished writes the publish state.
func SavePublished(dataDir string, on bool) error {
	content := publishOffB
	if on {
		content = publishOnB
	}
	return os.WriteFile(filepath.Join(dataDir, publishFile), []byte(content), publishPerms)
}

// EnsurePublishDefault writes the initial state once: a brand-new identity
// starts unpublished (going live is a deliberate flip), while an existing
// identity that predates the switch is recorded as published.
func EnsurePublishDefault(dataDir string, newIdentity bool) error {
	path := filepath.Join(dataDir, publishFile)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return SavePublished(dataDir, !newIdentity)
}

// sitePublished, once FollowPublished set it, says whether the site is
// published; until then it counts as published.
var sitePublished atomic.Pointer[func() bool]

// FollowPublished makes the publish state in dataDir decide whether the
// site is served: the node stays connected either way (messages, calls),
// but unpublished it serves no site and Link.us shows visitors its
// offline page.
func FollowPublished(dataDir string) {
	f := func() bool { return LoadPublished(dataDir) }
	sitePublished.Store(&f)
}

// SiteOn reports whether the site is published (see FollowPublished).
func SiteOn() bool {
	if f := sitePublished.Load(); f != nil {
		return (*f)()
	}
	return true
}

// OnlineSupervisor keeps start running (with a cancellable context) for
// as long as this copy of the node is not refused because another copy is
// running (see displaced.go): online whether or not the site is
// published. start must return when its context ends. The supervisor
// returns when ctx ends.
func OnlineSupervisor(ctx context.Context, dataDir string, start func(context.Context), log *slog.Logger) {
	var stop func() // cancels the running start and waits for it
	for {
		displaced, _ := Displaced(dataDir)
		switch {
		case !displaced && stop == nil:
			log.Info("going online")
			subCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				defer close(done)
				start(subCtx)
			}()
			stop = func() {
				cancel()
				<-done
			}
		case displaced && stop != nil:
			log.Warn("another copy of this node is running on another computer; staying offline here (to run it here: quit the other copy, then restart Link Node here)")
			stop()
			stop = nil
		}
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return
		case <-time.After(publishPoll):
		}
	}
}
