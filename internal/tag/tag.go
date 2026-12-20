// Package tag parses the e and p tags of nostr events to find mentions and
// the root and reply of a thread.
package tag

import (
	"errors"
	"log"

	"github.com/nbd-wtf/go-nostr"
)

// EventTree holds the ids of the root note of a thread and of the note an
// event replies to.
type EventTree struct {
	RootTag  string
	ReplyTag string
}

// ProcessTags collects the valid e tags (event ids) and p tags (pubkeys) of ev,
// skipping tags whose value is not 64 characters. hasNotification is true when
// a p tag names pubkey and ev was written by someone else. tree holds the root
// and reply event ids: from the "root" and "reply" markers when present,
// otherwise the first e tag is the root and the last one, when there are
// several, the reply. isRoot is false when ev refers to another event. err is
// set when ev.PubKey is not 64 characters, but the tags are still processed.
func ProcessTags(ev *nostr.Event, pubkey string) (etags []string, ptags []string, hasNotification bool, isRoot bool, tree EventTree, err error) {
	ptags, etags = make([]string, 0), make([]string, 0)
	isRoot = true

	if len(ev.PubKey) != 64 {
		err = errors.New("incorrect pubkey to long. max 64")
		// fmt.Println("Incorrect pubkey to long max 64: ", ev.PubKey, " Content:", ev.Content)
	}
	ptags = ptags[:0]
	etags = etags[:0]

	tree.RootTag = ""
	tree.ReplyTag = ""
	hasNotification = false
	hasRootOrReplyTag := false
	for _, tag := range ev.Tags {
		if len(tag) == 0 {
			continue
		}
		switch tag[0] {
		case "e":
			if len(tag) < 2 || len(tag[1]) != 64 {
				continue
			}
			etags = append(etags, tag[1])
			if len(tag) == 4 && tag[3] == "root" {
				tree.RootTag = tag[1]
				isRoot = false
				hasRootOrReplyTag = true
			}
			if len(tag) == 4 && tag[3] == "reply" {
				tree.ReplyTag = tag[1]
				isRoot = false
				hasRootOrReplyTag = true
			}
		case "p":
			if len(tag) < 2 || len(tag[1]) != 64 {
				log.Println("Tag:: P# tag not valid: ", tag)
				continue
			}
			ptags = append(ptags, tag[1])
			if tag[1] == pubkey && ev.PubKey != pubkey {
				hasNotification = true
			}
		default:
			continue
		}
	}

	if len(etags) > 0 && !hasRootOrReplyTag {
		tree.RootTag = etags[0]
		if len(etags) > 1 {
			tree.ReplyTag = etags[len(etags)-1]
		}
		isRoot = false
	}

	return etags, ptags, hasNotification, isRoot, tree, err
}
