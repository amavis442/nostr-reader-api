package nostr

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nbd-wtf/go-nostr"
)

// authRequiredPrefix is the machine-readable prefix a relay puts in a CLOSED
// or OK message when it wants the client to authenticate first (NIP-42).
const authRequiredPrefix = "auth-required:"

// isAuthRequired reports whether a CLOSED or OK reason from a relay asks for
// NIP-42 authentication.
func isAuthRequired(reason string) bool {
	return strings.HasPrefix(reason, authRequiredPrefix)
}

// authenticate answers the relay's last NIP-42 challenge with a kind 22242
// event signed with the configured private key and waits for the relay's OK.
func (wrapper *Wrapper) authenticate(ctx context.Context, relay *nostr.Relay) error {
	err := relay.Auth(ctx, func(ev *nostr.Event) error {
		return ev.Sign(wrapper.Cfg.PrivateKey)
	})
	if err != nil {
		return fmt.Errorf("nip-42 auth with %s: %w", relay.URL, err)
	}
	slog.Info("authenticated with relay", "relay", relay.URL)
	return nil
}

// querySync fetches the stored events that match filter from relay and stops
// at EOSE, at CLOSED or when ctx is done; without a deadline on ctx it waits
// at most 7 seconds. When the relay closes the subscription with
// auth-required, it authenticates (NIP-42) and asks once more. Unlike
// nostr.Relay.QuerySync it does not wait for the timeout after a CLOSED.
func (wrapper *Wrapper) querySync(ctx context.Context, relay *nostr.Relay, filter nostr.Filter) ([]*nostr.Event, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 7*time.Second)
		defer cancel()
	}

	evs, reason, err := subscribeOnce(ctx, relay, filter)
	if err != nil || !isAuthRequired(reason) {
		return evs, err
	}
	if err := wrapper.authenticate(ctx, relay); err != nil {
		return evs, err
	}
	evs, reason, err = subscribeOnce(ctx, relay, filter)
	if err == nil && reason != "" {
		slog.Info("relay closed subscription", "relay", relay.URL, "reason", reason)
	}
	return evs, err
}

// subscribeOnce runs one subscription for filter on relay and returns the
// events it got and, when the relay sent CLOSED, the reason it gave.
func subscribeOnce(ctx context.Context, relay *nostr.Relay, filter nostr.Filter) ([]*nostr.Event, string, error) {
	sub, err := relay.Subscribe(ctx, nostr.Filters{filter})
	if err != nil {
		return nil, "", fmt.Errorf("subscribe to %s: %w", relay.URL, err)
	}
	defer sub.Unsub()

	var evs []*nostr.Event
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				// go-nostr also closes Events after a CLOSED, so the
				// reason may be waiting.
				select {
				case reason := <-sub.ClosedReason:
					return evs, reason, nil
				default:
					return evs, "", nil
				}
			}
			evs = append(evs, ev)
		case <-sub.EndOfStoredEvents:
			return evs, "", nil
		case reason := <-sub.ClosedReason:
			return evs, reason, nil
		case <-ctx.Done():
			return evs, "", nil
		}
	}
}

// publish sends ev to relay and waits for its OK. When the relay rejects the
// event with auth-required, it authenticates (NIP-42) and sends it once more.
func (wrapper *Wrapper) publish(ctx context.Context, relay *nostr.Relay, ev nostr.Event) error {
	err := relay.Publish(ctx, ev)
	if err == nil || !isAuthRequired(strings.TrimPrefix(err.Error(), "msg: ")) {
		return err
	}
	if err := wrapper.authenticate(ctx, relay); err != nil {
		return err
	}
	return relay.Publish(ctx, ev)
}
