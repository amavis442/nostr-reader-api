package nostr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/nbd-wtf/go-nostr"
)

const testChallenge = "challenge-123"

// authRelay is a fake relay that answers REQ and EVENT with auth-required
// until the client has sent a valid NIP-42 AUTH event for its challenge.
type authRelay struct {
	t      *testing.T
	stored nostr.Event
	auths  atomic.Int64
	reqs   atomic.Int64
	events atomic.Int64
}

func newAuthRelay(t *testing.T) (*authRelay, *httptest.Server) {
	t.Helper()
	stored := nostr.Event{Kind: nostr.KindTextNote, Content: "hello", CreatedAt: nostr.Now()}
	if err := stored.Sign(nostr.GeneratePrivateKey()); err != nil {
		t.Fatalf("sign stored event: %v", err)
	}
	r := &authRelay{t: t, stored: stored}
	srv := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(srv.Close)
	return r, srv
}

func (r *authRelay) serve(w http.ResponseWriter, req *http.Request) {
	conn, _, _, err := ws.UpgradeHTTP(req, w)
	if err != nil {
		r.t.Errorf("upgrade: %v", err)
		return
	}
	defer conn.Close()

	send := func(msg ...any) {
		b, _ := json.Marshal(msg)
		_ = wsutil.WriteServerText(conn, b)
	}
	// go-nostr v0.28.3 drops bytes that arrive together with the handshake
	// response, so wait before sending the challenge, as a remote relay would.
	time.Sleep(20 * time.Millisecond)
	send("AUTH", testChallenge)

	authed := false
	for {
		data, err := wsutil.ReadClientText(conn)
		if err != nil {
			return
		}
		var msg []json.RawMessage
		if err := json.Unmarshal(data, &msg); err != nil || len(msg) < 2 {
			continue
		}
		var typ string
		_ = json.Unmarshal(msg[0], &typ)

		switch typ {
		case "AUTH":
			r.auths.Add(1)
			var ev nostr.Event
			_ = json.Unmarshal(msg[1], &ev)
			ok, _ := ev.CheckSignature()
			challenge := ev.Tags.GetFirst([]string{"challenge", ""})
			authed = ok && ev.Kind == nostr.KindClientAuthentication &&
				challenge != nil && challenge.Value() == testChallenge
			send("OK", ev.ID, authed, "")
		case "REQ":
			r.reqs.Add(1)
			var subID string
			_ = json.Unmarshal(msg[1], &subID)
			if !authed {
				send("CLOSED", subID, "auth-required: log in first")
				continue
			}
			send("EVENT", subID, r.stored)
			send("EOSE", subID)
		case "EVENT":
			r.events.Add(1)
			var ev nostr.Event
			_ = json.Unmarshal(msg[1], &ev)
			if !authed {
				send("OK", ev.ID, false, "auth-required: log in first")
				continue
			}
			send("OK", ev.ID, true, "")
		}
	}
}

func connectTestRelay(t *testing.T, srv *httptest.Server) (*Wrapper, *nostr.Relay) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	relay, err := nostr.RelayConnect(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	// Give the relay's read loop time to store the AUTH challenge.
	time.Sleep(100 * time.Millisecond)
	return &Wrapper{Cfg: WrapperConfig{PrivateKey: nostr.GeneratePrivateKey()}}, relay
}

func TestQuerySyncAuthenticatesOnAuthRequired(t *testing.T) {
	fake, srv := newAuthRelay(t)
	wrapper, relay := connectTestRelay(t, srv)

	start := time.Now()
	evs, err := wrapper.querySync(context.Background(), relay, nostr.Filter{Kinds: []int{nostr.KindTextNote}})
	if err != nil {
		t.Fatalf("querySync() error = %v", err)
	}
	if len(evs) != 1 || evs[0].ID != fake.stored.ID {
		t.Fatalf("querySync() = %v, want the stored event", evs)
	}
	if got := fake.auths.Load(); got != 1 {
		t.Errorf("AUTH messages = %d, want 1", got)
	}
	if got := fake.reqs.Load(); got != 2 {
		t.Errorf("REQ messages = %d, want 2", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("querySync() took %v, it should not wait for the timeout", d)
	}
}

func TestPublishAuthenticatesOnAuthRequired(t *testing.T) {
	fake, srv := newAuthRelay(t)
	wrapper, relay := connectTestRelay(t, srv)

	ev := nostr.Event{Kind: nostr.KindTextNote, Content: "note", CreatedAt: nostr.Now()}
	if err := ev.Sign(wrapper.Cfg.PrivateKey); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := wrapper.publish(context.Background(), relay, ev); err != nil {
		t.Fatalf("publish() error = %v", err)
	}
	if got := fake.auths.Load(); got != 1 {
		t.Errorf("AUTH messages = %d, want 1", got)
	}
	if got := fake.events.Load(); got != 2 {
		t.Errorf("EVENT messages = %d, want 2", got)
	}
}

func TestIsAuthRequired(t *testing.T) {
	tests := map[string]bool{
		"auth-required: log in first": true,
		"auth-required:":              true,
		"restricted: not allowed":     false,
		"":                            false,
		"error: auth-required:":       false,
	}
	for reason, want := range tests {
		if got := isAuthRequired(reason); got != want {
			t.Errorf("isAuthRequired(%q) = %v, want %v", reason, got, want)
		}
	}
}
