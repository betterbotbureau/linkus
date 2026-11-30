package node

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/betterbotbureau/linkus/internal/identity"
	"github.com/betterbotbureau/linkus/internal/protocol"
)

// presenceSuspended is true while Link.us refuses this node's presence
// connection because it suspended the node.
var presenceSuspended atomic.Bool

// Suspended reports whether Link.us last refused this node as suspended.
func Suspended() bool { return presenceSuspended.Load() }

// suspendedRetry is how often a suspended node asks again whether it may
// come back.
const suspendedRetry = 15 * time.Minute

// SendReview asks Link.us to look at this node's suspension again; the
// message is the owner's own words. Signed with the node's key, so only
// the node's owner can ask.
func SendReview(ctx context.Context, server string, id *identity.Identity, message string) error {
	message = strings.TrimSpace(message)
	if len(message) < protocol.MinReviewMessage {
		return fmt.Errorf("say in a few words why the site should be online (at least %d characters)", protocol.MinReviewMessage)
	}
	if len(message) > protocol.MaxReviewMessage {
		return fmt.Errorf("the message is too long (at most %d characters)", protocol.MaxReviewMessage)
	}
	ts := time.Now().UTC().Format(time.RFC3339)
	body, err := json.Marshal(protocol.ReviewRequest{
		Message:   message,
		Timestamp: ts,
		Signature: base64.StdEncoding.EncodeToString(id.Sign(protocol.ReviewSigningBytes(id.NodeID, ts, message))),
	})
	if err != nil {
		return err
	}
	url := strings.TrimSuffix(server, "/") + "/v1/nodes/" + id.NodeID + "/review"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var why struct {
			Error string `json:"error"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if json.Unmarshal(data, &why) == nil && why.Error != "" {
			return fmt.Errorf("Link.us: %s", clipRunes(why.Error, 200))
		}
		return fmt.Errorf("Link.us replied %s", resp.Status)
	}
	return nil
}
