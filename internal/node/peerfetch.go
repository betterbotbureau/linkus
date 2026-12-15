package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/betterbotbureau/linkus/internal/protocol"
)

// The agent client: a program, not a browser, reads another node's public
// files over the same direct connection a visitor's browser makes. The
// hub only passes the connection details; the other node proves its key
// in its signed answer, so a wrong node is never read.

// Peer fetch bounds.
const (
	DefaultPeerFetchMax = 5 << 20 // bytes kept from one file
	peerFetchTimeout    = 60 * time.Second
)

// PeerFile is one file read from another node.
type PeerFile struct {
	Node        string
	Path        string
	ContentType string
	Size        int64 // as the node announced it
	Body        []byte
	Truncated   bool // Body stops at the caller's limit
}

// NodeLookup is what Link.us says about a node: whether it is online and
// its card, if it has one.
type NodeLookup struct {
	Status protocol.NodeStatus
	Card   *protocol.NodeCard // nil: none
}

var reNodeAddr = regexp.MustCompile(`^(?:https?://)?([0-9a-z]{8})(?:\.[a-z0-9.-]+)?(?::\d+)?(/.*)?$`)

// ParseNodeRef reads a node reference as people write it: "58310427",
// "58310427.mdoc.us", "https://58310427.mdoc.us/photos/". It returns the
// node ID and the path ("" when none was given).
func ParseNodeRef(ref string) (id, path string, err error) {
	ref = strings.TrimSpace(strings.ToLower(ref))
	if i := strings.Index(ref, "#"); i >= 0 {
		// The shell's own page addresses: https://<id>.mdoc.us/#/path
		frag := ref[i+1:]
		ref = ref[:i]
		if strings.HasPrefix(frag, "/") {
			path = frag
		}
	}
	m := reNodeAddr.FindStringSubmatch(ref)
	if m == nil || !protocol.ValidNodeID(m[1]) {
		return "", "", fmt.Errorf("%q is not a Link Node address (8 characters, like 58310427)", ref)
	}
	if path == "" && m[2] != "" && m[2] != "/" {
		path = m[2]
	}
	if i := strings.IndexAny(path, "?"); i >= 0 {
		path = path[:i]
	}
	return m[1], path, nil
}

// LookupNode asks Link.us about a node: its status and its card.
func LookupNode(ctx context.Context, server, nodeID string) (NodeLookup, error) {
	st, err := peerStatus(ctx, server, nodeID)
	if err != nil {
		return NodeLookup{}, err
	}
	out := NodeLookup{Status: st}
	if card, err := fetchCard(ctx, server, nodeID); err == nil {
		out.Card = card
	}
	return out, nil
}

// FetchFromNode reads one file from another node's public folder. max
// bounds what is kept (DefaultPeerFetchMax when 0); a larger file comes
// back truncated.
func FetchFromNode(ctx context.Context, server string, stunServers []string, nodeID, path string, max int64) (*PeerFile, error) {
	if !protocol.ValidNodeID(nodeID) {
		return nil, fmt.Errorf("%q is not a node ID", nodeID)
	}
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") || len(path) > 1024 {
		return nil, errors.New("the path must start with /")
	}
	if max <= 0 {
		max = DefaultPeerFetchMax
	}
	ctx, cancel := context.WithTimeout(ctx, peerFetchTimeout)
	defer cancel()
	st, err := peerStatus(ctx, server, nodeID)
	if err != nil {
		return nil, fmt.Errorf("Link.us could not be reached: %w", err)
	}
	switch {
	case st.Suspended:
		return nil, errors.New("that node is suspended")
	case !st.Online:
		return nil, errors.New("that node is offline")
	}
	raw, err := base64.StdEncoding.DecodeString(st.PublicKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("Link.us gave no usable key for that node")
	}
	cfg := webrtc.Configuration{}
	for _, u := range stunServers {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: []string{u}})
	}

	// Messages arrive on Pion's goroutine; they are handed over in order.
	type msg struct {
		data []byte
		text bool
	}
	msgs := make(chan msg, 256)
	var overflow sync.Once
	failed := make(chan struct{})
	c, _, _, err := dialNode(ctx, cfg, server, nodeID, ed25519.PublicKey(raw), protocol.FetchProtocol, func(m webrtc.DataChannelMessage) {
		select {
		case msgs <- msg{append([]byte(nil), m.Data...), m.IsString}:
		default:
			overflow.Do(func() { close(failed) })
		}
	})
	if err != nil {
		return nil, err
	}
	defer c.close()
	req, _ := protocol.FetchRequest{V: 1, Type: protocol.FetchGet, Path: path}.Encode()
	if err := c.dc.SendText(string(req)); err != nil {
		return nil, errors.New("the connection closed")
	}
	out := &PeerFile{Node: nodeID, Path: path}
	gotHead := false
	for {
		var m msg
		select {
		case m = <-msgs:
		case <-failed:
			return nil, errors.New("the other node sent faster than this end could read")
		case <-c.closed:
			return nil, errors.New("the connection closed")
		case <-ctx.Done():
			return nil, errors.New("the other node took too long")
		}
		if !m.text {
			if !gotHead {
				return nil, errors.New("the other node answered out of order")
			}
			room := max - int64(len(out.Body))
			if int64(len(m.data)) > room {
				out.Body = append(out.Body, m.data[:room]...)
				out.Truncated = true
				return out, nil
			}
			out.Body = append(out.Body, m.data...)
			continue
		}
		var head struct {
			Type        string `json:"type"`
			Status      int    `json:"status"`
			Size        int64  `json:"size"`
			ContentType string `json:"content_type"`
		}
		if json.Unmarshal(m.data, &head) != nil {
			return nil, errors.New("the other node answered something unreadable")
		}
		switch head.Type {
		case protocol.FetchHead:
			gotHead = true
			out.Size, out.ContentType = head.Size, clipRunes(head.ContentType, 200)
		case protocol.FetchDone:
			if !gotHead {
				return nil, errors.New("the other node answered out of order")
			}
			return out, nil
		case protocol.FetchError:
			if head.Status == 404 {
				return nil, fmt.Errorf("%s: not found on node %s", path, nodeID)
			}
			return nil, fmt.Errorf("%s: the node answered %d", path, head.Status)
		}
	}
}

// fetchCard reads the card Link.us keeps for a node (it is there while
// the node is offline too) and checks its signature against the node's
// listed key.
func fetchCard(ctx context.Context, server, nodeID string) (*protocol.NodeCard, error) {
	st, err := peerStatus(ctx, server, nodeID)
	if err != nil {
		return nil, err
	}
	pub, err := base64.StdEncoding.DecodeString(st.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("no usable key")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(server, "/")+"/v1/nodes/"+nodeID+"/card", nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("no card (%s)", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	card, err := protocol.DecodeNodeCard(data, nodeID, ed25519.PublicKey(pub))
	if err != nil {
		return nil, err
	}
	return &card, nil
}
