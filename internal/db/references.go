package db

import (
	"regexp"

	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip19"
)

// mentionRegex matches NIP-27 mentions of profiles and notes in note content.
var mentionRegex = regexp.MustCompile(`\bnostr:((note|npub|nevent|nprofile)1\w+)\b`)

// mention is a nostr: URI found in note content. Pointer is a
// nostr.ProfilePointer for npub and nprofile, and a nostr.EventPointer for
// note and nevent.
type mention struct {
	Text    string
	Pointer nostr.Pointer
}

// parseMentions returns the profile and note mentions in content (NIP-27) in
// the order they appear. Mentions that do not decode are left out.
func parseMentions(content string) []mention {
	var mentions []mention
	for _, m := range mentionRegex.FindAllStringSubmatchIndex(content, -1) {
		prefix, data, err := nip19.Decode(content[m[2]:m[3]])
		if err != nil {
			continue
		}

		var pointer nostr.Pointer
		switch prefix {
		case "npub":
			pk, ok := data.(string)
			if !ok || !nostr.IsValidPublicKey(pk) {
				continue
			}
			pointer = nostr.ProfilePointer{PublicKey: pk}
		case "nprofile":
			pp, ok := data.(nostr.ProfilePointer)
			if !ok {
				continue
			}
			pointer = pp
		case "note":
			id, ok := data.(string)
			if !ok {
				continue
			}
			pointer = nostr.EventPointer{ID: id}
		case "nevent":
			ep, ok := data.(nostr.EventPointer)
			if !ok {
				continue
			}
			pointer = ep
		}
		mentions = append(mentions, mention{Text: content[m[0]:m[1]], Pointer: pointer})
	}
	return mentions
}
