// Package nostr wraps go-nostr: it fetches events and profiles from the
// configured relays and signs and publishes notes, replies and profile
// metadata.
package nostr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"amavis442/nostr-reader/internal/db"
	"amavis442/nostr-reader/internal/logger"

	"github.com/nbd-wtf/go-nostr"
)

// WrapperConfig holds the user's keys and NIP-05 address from config.json and
// the relays to use, keyed by URL.
type WrapperConfig struct {
	Relays     map[string]db.Relay
	PubKey     string
	Npub       string
	PrivateKey string
	Nip05      string
	Nsec       string
	Filter     []string
}

// Wrapper talks to the configured relays: it fetches events and profiles and
// signs and publishes notes, replies and profile metadata.
type Wrapper struct {
	Cfg WrapperConfig
}

// SetConfig replaces the wrapper's configuration with a copy of cfg.
func (wrapper *Wrapper) SetConfig(cfg *WrapperConfig) {
	wrapper.Cfg = *cfg
}

// GetConfig returns a pointer to the wrapper's configuration.
func (wrapper *Wrapper) GetConfig() *WrapperConfig {
	return &wrapper.Cfg
}

// Do connects to each configured relay that matches r in its own goroutine,
// calls f with that relay and closes the connection, and returns when all
// relays are done. With r.Write set it uses the write relays, otherwise the
// read relays; with r.Search set only relays that also allow search. Relays
// that cannot be reached are skipped. The return value of f is not used. Based
// on https://github.com/mattn/algia/blob/main/main.go.
func (wrapper *Wrapper) Do(ctx context.Context, r db.Relay, f func(context.Context, *nostr.Relay) bool) {
	var wg sync.WaitGroup
	for relayURL, v := range wrapper.Cfg.Relays {
		if r.Write && !v.Write {
			continue
		}
		if r.Search && !v.Search {
			continue
		}
		if !r.Write && !v.Read {
			continue
		}
		wg.Add(1)

		go func(wg *sync.WaitGroup, relayURL string) {
			defer wg.Done()

			relay, err := nostr.RelayConnect(ctx, relayURL)
			if err != nil {
				slog.Info("can't connect to relay: " + relayURL)
				return
			}

			if !f(ctx, relay) {
				ctx.Done()
			}

			if err := relay.Close(); err != nil {
				slog.Debug("cannot close relay connection", "relay", relayURL, "error", err.Error())
			}
		}(&wg, relayURL)
	}
	wg.Wait()
}

// DoPost returns a new text note (kind 1) with content, signed with the
// configured private key. It does not publish the note; see BroadCast. It
// returns an error when the key is invalid or signing fails.
func (wrapper *Wrapper) DoPost(content string) (db.Event, error) {
	var err error
	ev := db.Event{}
	ev.Event = &nostr.Event{}
	ev.Event.Tags = nostr.Tags{}
	ev.Event.PubKey, err = nostr.GetPublicKey(wrapper.Cfg.PrivateKey)
	if err != nil {
		return db.Event{}, err
	}
	ev.Event.CreatedAt = nostr.Now()
	ev.Event.Kind = nostr.KindTextNote
	ev.Event.Content = content

	if err := ev.Event.Sign(wrapper.Cfg.PrivateKey); err != nil {
		return db.Event{}, err
	}

	return ev, nil
}

// DoReply returns a signed text note with content that replies to replyEv.
// When replyEv has no e tags it becomes the root; otherwise the root e tag of
// replyEv (or its first e tag, for clients that do not mark the root) is kept
// as root and replyEv is added as reply. The p tags of replyEv and its author
// are copied. It does not publish the reply and returns an error when replyEv
// has no id or signing fails.
func (wrapper *Wrapper) DoReply(content string, replyEv db.Event) (db.Event, error) {
	if replyEv.Event.ID == "" {
		log.Println("Reply::Wrong function call. needs event_id since it is a reply")
		return db.Event{}, errors.New("no reply event in call")
	}
	var err error
	ev := db.Event{}
	ev.Event = &nostr.Event{}
	ev.Event.Tags = nostr.Tags{}
	replyETags := slices.Collect(replyEv.Event.Tags.FindAll("e"))

	ev.Event.PubKey, err = nostr.GetPublicKey(wrapper.Cfg.PrivateKey)
	if err != nil {
		return db.Event{}, err
	}
	ev.Event.CreatedAt = nostr.Now()
	ev.Event.Kind = nostr.KindTextNote
	ev.Event.Content = content

	hasRootTag := false

	// We reply to the root of the Thread
	if len(replyETags) == 0 {
		ev.Event.Tags = appendUniqueTag(ev.Event.Tags, nostr.Tag{"e", replyEv.Event.ID, "", "root"})
		ev.Event.Tags = appendUniqueTag(ev.Event.Tags, nostr.Tag{"p", replyEv.Event.PubKey})
	}

	// We reply to a reply which should have tags
	if len(replyEv.Event.Tags) > 0 {
		for _, tag := range replyEv.Event.Tags {
			if tag[0] == "e" && len(tag) > 2 {
				if tag[3] == "root" {
					ev.Event.Tags = appendUniqueTag(ev.Event.Tags, nostr.Tag{tag[0], tag[1], tag[2], "root"})
					hasRootTag = true
				}
			}

			if tag[0] == "p" {
				ev.Event.Tags = appendUniqueTag(ev.Event.Tags, tag)
			}
		}
		// For the clients that do not use the root/reply tags which is a rubbish
		if !hasRootTag && len(replyETags) > 0 {
			ev.Event.Tags = appendUniqueTag(ev.Event.Tags, nostr.Tag{"e", replyETags[0][1], "", "root"})
			hasRootTag = true
		}
		if hasRootTag && len(replyETags) > 0 {
			ev.Event.Tags = appendUniqueTag(ev.Event.Tags, nostr.Tag{"e", replyEv.Event.ID, "", "reply"})
		}
		ev.Event.Tags = appendUniqueTag(ev.Event.Tags, nostr.Tag{"p", replyEv.Event.PubKey})
	}

	if err := ev.Event.Sign(wrapper.Cfg.PrivateKey); err != nil {
		return db.Event{}, err
	}

	return ev, nil
}

// BroadCast publishes ev to every write relay. A relay that rejects the event
// is replaced in the configuration by one with read and write switched off. It
// returns false and an error when no relay accepted the event.
func (wrapper *Wrapper) BroadCast(ctx context.Context, ev db.Event) (bool, error) {
	var success atomic.Int64
	wrapper.Do(ctx, db.Relay{Write: true}, func(ctx context.Context, relay *nostr.Relay) bool {
		err := wrapper.publish(ctx, relay, *ev.Event)
		if err != nil {
			slog.Error(logger.GetCallerInfo(1), "broadcast", relay.URL, "error", err.Error())
			wrapper.Cfg.Relays[relay.URL] = db.Relay{Write: false}
		} else {
			success.Add(1)
		}
		slog.Info(logger.GetCallerInfo(1), "broadcast", relay.URL, "data", ev.Event)
		return true
	})

	if success.Load() == 0 {
		slog.Warn(logger.GetCallerInfo(1) + " cannot broadcast")
		return false, errors.New("cannot Broadcast")
	}

	return true, nil
}

// GetEvents queries all read relays with filter, waiting at most 5 seconds,
// and returns each event once, with Urls listing the relays it was found on.
// Text notes with empty content are left out.
func (wrapper *Wrapper) GetEvents(ctx context.Context, filter nostr.Filter) []*db.Event {
	var m sync.Map
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	wrapper.Do(ctx, db.Relay{Read: true}, func(ctx context.Context, relay *nostr.Relay) bool {
		evs, err := wrapper.querySync(ctx, relay, filter)
		slog.Info("connecting to relay", "relay", relay.URL)
		if err != nil {
			return true
		}
		for _, ev := range evs {
			resultEv, ok := m.Load(ev.ID)
			if !ok {
				// log.Println(relay.URL, "::", ev.CreatedAt.Time().UTC())
				// log.Println("Kind:", ev.Kind, "Event ID:", ev.ID)

				myEvent := &db.Event{}
				myEvent.Event = &nostr.Event{}
				myEvent.Event = ev
				myEvent.Urls = append(myEvent.Urls, relay.URL)

				m.LoadOrStore(ev.ID, myEvent)
			}
			if ok && resultEv != nil { // Event already exists but i want to store of all relays where this can be found.
				existingEv := resultEv.(*db.Event)
				existingEv.Urls = append(existingEv.Urls, relay.URL)
				m.LoadOrStore(existingEv.Event.ID, existingEv)
			}
		}

		return true
	})

	var evs []*db.Event
	m.Range(func(_, v any) bool {
		event := v.(*db.Event)
		if event.Event.Kind == 1 && len(event.Event.Content) > 0 {
			evs = append(evs, event)
		}
		if event.Event.Kind > 1 {
			evs = append(evs, event)
		}
		return true
	})

	return evs
}

// GetEventData returns a filter for the event kinds this app stores, newer
// than createdAt (the newest stored event), with a limit of 1000. A createdAt
// below 1 is replaced by one minute ago. With withOffset set, it returns an
// empty filter when createdAt is less than a minute ago, so the relays are not
// asked again right after a sync.
func (wrapper *Wrapper) GetEventData(createdAt int64, withOffset bool) nostr.Filter {
	createdAtOffset := time.Now().Unix() - 60
	if createdAt < 1 {
		createdAt = createdAtOffset
	}
	if createdAt > createdAtOffset && withOffset {
		log.Printf("Time lapse is to short for getting new data %d %d", createdAt, createdAtOffset)
		return nostr.Filter{}
	}
	timeStamp := nostr.Timestamp(createdAt + 1)

	filter := nostr.Filter{
		Kinds: []int{nostr.KindTextNote, nostr.KindReaction, nostr.KindArticle, nostr.KindDeletion, nostr.KindProfileMetadata, nostr.KindRecommendServer, 2003, 2004, 9802},
		Since: &timeStamp,
		Limit: 1000,
	}

	log.Println(filter)
	return filter
}

// UpdateProfiles fetches the profile metadata events (kind 0) of pubkeys from
// the read relays and returns each event once. It does not store them. It
// returns nil when pubkeys is empty.
func (wrapper *Wrapper) UpdateProfiles(ctx context.Context, pubkeys []string) []*db.Event {
	if len(pubkeys) < 1 {
		return nil
	}

	filter := nostr.Filter{
		Kinds:   []int{nostr.KindProfileMetadata},
		Authors: pubkeys,
	}

	var m sync.Map
	wrapper.Do(ctx, db.Relay{Read: true}, func(ctx context.Context, relay *nostr.Relay) bool {
		evs, err := wrapper.querySync(ctx, relay, filter)
		if err != nil {
			return false
		}
		for _, ev := range evs {
			if _, ok := m.Load(ev.ID); !ok {
				m.LoadOrStore(ev.ID, ev)
			}
		}
		return true
	})

	var evs []*db.Event
	m.Range(func(_, v any) bool {
		var event db.Event
		event.Event = &nostr.Event{}
		event.Event = v.(*nostr.Event)

		evs = append(evs, &event)
		return true
	})

	return evs
}

// SearchProfileByNpub fetches the profile metadata event (kind 0) of a pubkey
// from the read relays. Despite its name, npub must be a hex pubkey. It
// returns an empty Event and no error when no relay has one.
func (wrapper *Wrapper) SearchProfileByNpub(ctx context.Context, npub string) (db.Event, error) {
	filter := nostr.Filter{
		Kinds:   []int{nostr.KindProfileMetadata},
		Authors: []string{npub},
		Limit:   1,
	}

	var m sync.Map
	wrapper.Do(ctx, db.Relay{Read: true}, func(ctx context.Context, relay *nostr.Relay) bool {
		evs, err := wrapper.querySync(ctx, relay, filter)
		if err != nil {
			return false
		}
		for _, ev := range evs {
			if _, ok := m.Load(ev.PubKey); !ok {
				m.LoadOrStore(ev.PubKey, ev)
			}
		}
		return true
	})

	if v, ok := m.Load(npub); ok {
		var event db.Event
		event.Event = &nostr.Event{}
		event.Event = v.(*nostr.Event)
		return event, nil
	}

	return db.Event{}, nil
}

// GetMetaData fetches the profile metadata event (kind 0) of the configured
// pubkey from the read relays. It returns an empty Event and no error when no
// relay has one.
func (wrapper *Wrapper) GetMetaData(ctx context.Context) (db.Event, error) {
	pubkey := wrapper.Cfg.PubKey

	filter := nostr.Filter{
		Kinds:   []int{nostr.KindProfileMetadata},
		Authors: []string{pubkey},
		Limit:   1,
	}

	var m sync.Map
	wrapper.Do(ctx, db.Relay{Read: true}, func(ctx context.Context, relay *nostr.Relay) bool {
		evs, err := wrapper.querySync(ctx, relay, filter)
		if err != nil {
			return false
		}
		for _, ev := range evs {
			if _, ok := m.Load(ev.PubKey); !ok {
				m.LoadOrStore(ev.PubKey, ev)
			}
		}
		return true
	})

	if v, ok := m.Load(pubkey); ok {
		var event db.Event
		event.Event = &nostr.Event{}
		event.Event = v.(*nostr.Event)
		return event, nil
	}

	return db.Event{}, nil
}

// profileMetadata is the content of a profile metadata event (kind 0), with the
// field names NIP-01 and NIP-24 prescribe. Empty fields are left out.
type profileMetadata struct {
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	About       string `json:"about,omitempty"`
	Picture     string `json:"picture,omitempty"`
	Website     string `json:"website,omitempty"`
	Nip05       string `json:"nip05,omitempty"`
	Lud16       string `json:"lud16,omitempty"`
}

// metadataContent returns the JSON content of a profile metadata event for
// user.
func metadataContent(user *db.Profile) (string, error) {
	profile := profileMetadata{
		Name:        user.Name.String,
		DisplayName: user.DisplayName.String,
		About:       user.About.String,
		Picture:     user.Picture.String,
		Website:     user.Website.String,
		Nip05:       user.Nip05.String,
		Lud16:       user.Lud16.String,
	}

	c, err := json.Marshal(profile)
	if err != nil {
		return "", err
	}

	return string(c), nil
}

// DoPublishMetaData signs user's profile as a metadata event (kind 0) and
// publishes it to the write relays. It returns an error when the key is
// invalid, signing fails or no relay accepted the event.
func (wrapper *Wrapper) DoPublishMetaData(ctx context.Context, user *db.Profile) error {
	var err error
	ev := nostr.Event{}
	ev.Tags = nostr.Tags{}

	ev.PubKey, err = nostr.GetPublicKey(wrapper.Cfg.PrivateKey)
	if err != nil {
		log.Println(err)
		return err
	}

	ev.CreatedAt = nostr.Now()
	ev.Kind = nostr.KindProfileMetadata
	ev.Content, err = metadataContent(user)
	if err != nil {
		log.Println(err)
		return err
	}
	if err := ev.Sign(wrapper.Cfg.PrivateKey); err != nil {
		return err
	}

	fmt.Println(ev)

	var success atomic.Int64
	wrapper.Do(ctx, db.Relay{Write: true}, func(ctx context.Context, relay *nostr.Relay) bool {
		err := wrapper.publish(ctx, relay, ev)
		if err != nil {
			slog.Error(relay.URL, "error", err)
		} else {
			slog.Info("Publish to:", "relay", relay.URL)
			success.Add(1)
		}
		return true
	})

	if success.Load() == 0 {
		return errors.New("cannot send profile metadata")
	}

	return nil
}

// UpdateRelays replaces the configured relays with relays, keyed by URL with
// their read, write and search flags.
func (wrapper *Wrapper) UpdateRelays(relays []db.Relay) {
	wrapper.Cfg.Relays = make(map[string]db.Relay, 0)

	for _, relay := range relays {
		wrapper.Cfg.Relays[relay.URL] = db.Relay{Read: relay.Read, Write: relay.Write, Search: relay.Search}
	}
}

// appendUniqueTag appends tag to tags unless tags already has a tag with the
// same key and value.
func appendUniqueTag(tags nostr.Tags, tag nostr.Tag) nostr.Tags {
	if len(tag) >= 2 && tags.FindWithValue(tag[0], tag[1]) != nil {
		return tags
	}
	return append(tags, tag)
}
