package nostr

import (
	"testing"

	"github.com/nbd-wtf/go-nostr"
)

func TestAppendUniqueTag(t *testing.T) {
	tags := nostr.Tags{{"e", "abc", "", "root"}, {"p", "pk1"}}

	tests := map[string]struct {
		tag  nostr.Tag
		want int
	}{
		"same key and value":      {nostr.Tag{"e", "abc", "", "reply"}, 2},
		"same key, other value":   {nostr.Tag{"e", "def"}, 3},
		"same value, other key":   {nostr.Tag{"p", "abc"}, 3},
		"duplicate without extra": {nostr.Tag{"p", "pk1"}, 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := appendUniqueTag(append(nostr.Tags{}, tags...), tt.tag)
			if len(got) != tt.want {
				t.Errorf("appendUniqueTag() = %v, want %d tags", got, tt.want)
			}
		})
	}
}
