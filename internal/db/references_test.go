package db

import (
	"context"
	"testing"

	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip19"
)

// TestParseMentions checks that profile mentions come back as a
// nostr.ProfilePointer value and note mentions as a nostr.EventPointer value,
// with the full mention as Text, which is what parseReferences relies on.
func TestParseMentions(t *testing.T) {
	pk, err := nostr.GetPublicKey(nostr.GeneratePrivateKey())
	if err != nil {
		t.Fatal(err)
	}
	id := "f7234bd4c1394dda46d09f35bd384dd30cc552ad5541990f98844fb06676e9ca"

	npub, _ := nip19.EncodePublicKey(pk)
	nprofile, _ := nip19.EncodeProfile(pk, nil)
	note, _ := nip19.EncodeNote(id)
	nevent, _ := nip19.EncodeEvent(id, nil, "")

	tests := map[string]struct {
		mention string
		profile bool
	}{
		"npub":     {"nostr:" + npub, true},
		"nprofile": {"nostr:" + nprofile, true},
		"note":     {"nostr:" + note, false},
		"nevent":   {"nostr:" + nevent, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			refs := parseMentions("hi " + tt.mention + " bye")
			if len(refs) != 1 {
				t.Fatalf("got %d references, want 1", len(refs))
			}
			ref := refs[0]
			if ref.Text != tt.mention {
				t.Errorf("Text = %q, want %q", ref.Text, tt.mention)
			}
			if tt.profile {
				pp, ok := ref.Pointer.(nostr.ProfilePointer)
				if !ok || pp.PublicKey != pk {
					t.Errorf("Pointer = %#v, want ProfilePointer for %s", ref.Pointer, pk)
				}
				return
			}
			ep, ok := ref.Pointer.(nostr.EventPointer)
			if !ok || ep.ID != id {
				t.Errorf("Pointer = %#v, want EventPointer for %s", ref.Pointer, id)
			}
		})
	}
}

// TestParseMentionsSkipsInvalid checks that mentions that do not decode and
// legacy #[n] mentions are left out.
func TestParseMentionsSkipsInvalid(t *testing.T) {
	content := "nostr:npub1invalid nostr:note1qqqq #[0] npub1 without prefix"
	if got := parseMentions(content); len(got) != 0 {
		t.Errorf("parseMentions(%q) = %#v, want none", content, got)
	}
}

// TestParseReferencesWithoutMentions checks that a note without nostr:
// mentions keeps its content and gets empty reference maps, without touching
// the database.
func TestParseReferencesWithoutMentions(t *testing.T) {
	st := &Storage{}
	note := &Event{Event: &nostr.Event{Content: "plain note #[0] without mentions"}}

	got := st.parseReferences(context.Background(), note)
	if got != note.Event.Content {
		t.Errorf("parseReferences() = %q, want content unchanged", got)
	}
	if note.Refs.Profile == nil || note.Refs.Event == nil {
		t.Errorf("Refs maps not initialised: %#v", note.Refs)
	}
	if len(note.Refs.Profile) != 0 || len(note.Refs.Event) != 0 {
		t.Errorf("Refs = %#v, want empty", note.Refs)
	}
}
