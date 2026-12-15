package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/webrtc/v4"

	"github.com/betterbotbureau/linkus/internal/protocol"
)

// Dialing another node: the visitor side of a visit, for a program rather
// than a browser. The hub passes the offer and answer; the other node
// signs its answer, and it is checked against the key Link.us lists for
// the node's ID, so a connection is only ever made to the right node.

const (
	// peerStepTimeout bounds each wait while connecting.
	peerStepTimeout = 30 * time.Second
	// peerMaxBuffered is how far ahead data may be queued on a channel.
	peerMaxBuffered = 1 << 20
	// peerOfflineRetry is how soon an offline node is worth trying again.
	peerOfflineRetry = 5 * time.Minute
)

// deliveryError says what to do after a failed delivery.
type deliveryError struct {
	reason    string
	retry     time.Duration // 0: back off by attempts
	permanent bool          // the message is refused for good
	msgID     string        // the message it concerns, for a permanent refusal
	// noHub: Link.us could not be asked, or lists the node offline;
	// signalHook may still reach it.
	noHub bool
}

// Hooks other editions may set. signalHook carries an offer to a node
// when Link.us can't (noHub), returning the node's answer and signature;
// peerHook hears of every connection made to a verified node, with the
// address it was reached at ("" when unknown).
var (
	signalHook func(ctx context.Context, to string, pub ed25519.PublicKey, offerSDP string) (answerSDP, sig string, err error)
	peerHook   func(to string, pub ed25519.PublicKey, addr string)
)

func (e *deliveryError) Error() string { return e.reason }

// nodeConn is one delivery connection.
type nodeConn struct {
	pc     *webrtc.PeerConnection
	dc     *webrtc.DataChannel
	frames chan []byte
	low    chan struct{}
	closed chan struct{}
}

func (c *nodeConn) close() { c.pc.Close() }

// dialNode is dial for any caller: cfg holds the STUN servers, server is
// the hub. onMessage, when set, takes every message on the channel (text
// and binary) instead of the text frames next reads.
func dialNode(ctx context.Context, cfg webrtc.Configuration, server, to string, pub ed25519.PublicKey, label string,
	onMessage func(webrtc.DataChannelMessage)) (*nodeConn, string, string, error) {
	pc, err := webrtc.NewPeerConnection(cfg)
	if err != nil {
		return nil, "", "", err
	}
	c := &nodeConn{pc: pc, frames: make(chan []byte, 64), low: make(chan struct{}, 1), closed: make(chan struct{})}
	ok := false
	defer func() {
		if !ok {
			pc.Close()
		}
	}()
	dc, err := pc.CreateDataChannel(label, nil)
	if err != nil {
		return nil, "", "", err
	}
	c.dc = dc
	opened := make(chan struct{})
	var closeOnce sync.Once
	dc.OnOpen(func() { close(opened) })
	dc.OnClose(func() { closeOnce.Do(func() { close(c.closed) }) })
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if onMessage != nil {
			onMessage(msg)
			return
		}
		if !msg.IsString {
			return
		}
		select {
		case c.frames <- append([]byte(nil), msg.Data...):
		default: // a flooding receiver: dropped, and the wait times out
		}
	})
	dc.SetBufferedAmountLowThreshold(peerMaxBuffered / 2)
	dc.OnBufferedAmountLow(func() {
		select {
		case c.low <- struct{}{}:
		default:
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return nil, "", "", err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return nil, "", "", err
	}
	select {
	case <-gathered:
	case <-time.After(gatherTimeout):
	case <-ctx.Done():
		return nil, "", "", ctx.Err()
	}
	offerSDP := pc.LocalDescription().SDP
	answerSDP, err := signalNode(ctx, server, to, offerSDP, pub)
	var de *deliveryError
	if err != nil && signalHook != nil && errors.As(err, &de) && de.noHub {
		if a, sig, herr := signalHook(ctx, to, pub, offerSDP); herr == nil {
			if verr := verifyAnswer(pub, offerSDP, a, sig); verr != nil {
				return nil, "", "", verr
			}
			answerSDP, err = a, nil
		}
	}
	if err != nil {
		return nil, "", "", err
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answerSDP}); err != nil {
		return nil, "", "", &deliveryError{reason: "the other node's answer was unusable"}
	}
	select {
	case <-opened:
	case <-time.After(peerStepTimeout):
		return nil, "", "", &deliveryError{reason: "no direct connection could be made to the other node"}
	case <-ctx.Done():
		return nil, "", "", ctx.Err()
	}

	ok = true
	if h := peerHook; h != nil {
		h(to, pub, remoteAddr(pc))
	}
	return c, offerSDP, answerSDP, nil
}

// signalNode sends the offer through the hub and returns the verified answer.
func signalNode(ctx context.Context, server, to, offerSDP string, pub ed25519.PublicKey) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(server, "/"))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("invalid server URL scheme %q", u.Scheme)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/v1/visit"
	u.RawQuery = url.Values{"id": {to}}.Encode()
	sctx, cancel := context.WithTimeout(ctx, peerStepTimeout)
	defer cancel()
	ws, _, err := websocket.Dial(sctx, u.String(), nil)
	if err != nil {
		return "", &deliveryError{reason: "Link.us could not be reached", noHub: true}
	}
	defer ws.CloseNow()
	ws.SetReadLimit(protocol.MaxSignalMessageBytes)
	data, err := protocol.SignalMessage{V: protocol.SignalVersion, Type: protocol.SignalOffer, SDP: offerSDP}.Encode()
	if err != nil {
		return "", err
	}
	if err := ws.Write(sctx, websocket.MessageText, data); err != nil {
		return "", &deliveryError{reason: "Link.us could not be reached", noHub: true}
	}
	_, data, err = ws.Read(sctx)
	if err != nil {
		return "", &deliveryError{reason: "the other node did not answer"}
	}
	ans, err := protocol.DecodeSignalMessage(data)
	if err != nil {
		return "", &deliveryError{reason: "the other node did not answer"}
	}
	switch ans.Type {
	case protocol.SignalAnswer:
	case protocol.SignalOffline:
		return "", &deliveryError{reason: "the other node is offline", retry: peerOfflineRetry, noHub: true}
	case protocol.SignalBusy:
		return "", &deliveryError{reason: "the other node is busy"}
	case protocol.SignalSuspended:
		return "", &deliveryError{reason: "this Link Node is suspended", retry: time.Hour}
	default:
		return "", &deliveryError{reason: "the other node did not answer"}
	}
	if err := verifyAnswer(pub, offerSDP, ans.SDP, ans.Sig); err != nil {
		return "", err
	}
	return ans.SDP, nil
}

// verifyAnswer checks that the node holding pub signed answer for offer.
func verifyAnswer(pub ed25519.PublicKey, offerSDP, answerSDP, sig64 string) error {
	sig, err := base64.StdEncoding.DecodeString(sig64)
	if err != nil || answerSDP == "" || len(answerSDP) > protocol.MaxSDPBytes ||
		!ed25519.Verify(pub, protocol.AnswerSigningBytes(offerSDP, answerSDP), sig) {
		// Not the node the hub lists for this ID: never send to it.
		return &deliveryError{reason: "the other node could not prove its identity"}
	}
	return nil
}
