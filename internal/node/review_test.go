package node

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/betterbotbureau/linkus/internal/identity"
)

// A presence connection refused with a 403 means Link.us suspended the
// node; anything else doesn't.
func TestPresenceSuspended(t *testing.T) {
	status := http.StatusForbidden
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "this node is suspended", status)
	}))
	defer srv.Close()
	id, _, err := identity.LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id.NodeID = "58310427"
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	presenceSuspended.Store(false)
	t.Cleanup(func() { presenceSuspended.Store(false) })
	if err := runPresence(ctx, srv.URL, id, nil, quiet, func() {}); err == nil {
		t.Fatal("a refused connection succeeded")
	}
	if !Suspended() {
		t.Fatal("a 403 was not taken as a suspension")
	}
	status = http.StatusServiceUnavailable
	runPresence(ctx, srv.URL, id, nil, quiet, func() {}) //nolint:errcheck
	if !Suspended() {
		t.Fatal("an outage cleared the suspension")
	}
}
