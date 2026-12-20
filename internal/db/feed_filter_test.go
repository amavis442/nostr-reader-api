package db

import (
	"reflect"
	"testing"
)

func TestFeedFilterBookmarkOnlyChecksBookmarked(t *testing.T) {
	// A bookmarked note must show up whether or not its author is followed.
	for _, follow := range []bool{false, true} {
		query, args := feedFilter(Options{Follow: follow, BookMark: true})

		if query != "bookmarked = ?" {
			t.Errorf("Follow=%v: query = %q, want %q", follow, query, "bookmarked = ?")
		}
		if want := []any{true}; !reflect.DeepEqual(args, want) {
			t.Errorf("Follow=%v: args = %v, want %v", follow, args, want)
		}
	}
}

func TestFeedFilterOtherFeedsCheckFollowedAndBookmarked(t *testing.T) {
	cases := []struct {
		name    string
		options Options
		want    []any
	}{
		{"follow feed", Options{Follow: true}, []any{true, false}},
		{"global feed", Options{Follow: false}, []any{false, false}},
	}
	for _, tc := range cases {
		query, args := feedFilter(tc.options)

		if query != "followed = ? AND bookmarked = ?" {
			t.Errorf("%s: query = %q, want %q", tc.name, query, "followed = ? AND bookmarked = ?")
		}
		if !reflect.DeepEqual(args, tc.want) {
			t.Errorf("%s: args = %v, want %v", tc.name, args, tc.want)
		}
	}
}
