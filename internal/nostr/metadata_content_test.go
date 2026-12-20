package nostr

import (
	"encoding/json"
	"reflect"
	"testing"

	"amavis442/nostr-reader/internal/db"
)

func TestMetadataContentUsesNIPFieldNames(t *testing.T) {
	tests := map[string]struct {
		body string
		want map[string]string
	}{
		"all fields": {
			body: `{"name":"alice","display_name":"Alice","about":"hi","picture":"https://p/a.png",` +
				`"website":"https://a.example","nip05":"alice@a.example","lud16":"alice@ln.example"}`,
			want: map[string]string{
				"name":         "alice",
				"display_name": "Alice",
				"about":        "hi",
				"picture":      "https://p/a.png",
				"website":      "https://a.example",
				"nip05":        "alice@a.example",
				"lud16":        "alice@ln.example",
			},
		},
		"empty fields are left out": {
			body: `{"name":"alice","display_name":"","about":"","picture":"","website":"","nip05":"","lud16":""}`,
			want: map[string]string{"name": "alice"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// The profile is decoded the way the SetMetaData handler does.
			var user db.Profile
			if err := json.Unmarshal([]byte(tt.body), &user); err != nil {
				t.Fatalf("decode body: %v", err)
			}

			content, err := metadataContent(&user)
			if err != nil {
				t.Fatalf("metadataContent() error = %v", err)
			}

			var got map[string]string
			if err := json.Unmarshal([]byte(content), &got); err != nil {
				t.Fatalf("content is not a JSON object of strings: %v (%s)", err, content)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("metadataContent() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMetadataContentRoundTripsThroughProfile(t *testing.T) {
	user := db.Profile{}
	user.DisplayName.String, user.DisplayName.Valid = "Alice", true

	content, err := metadataContent(&user)
	if err != nil {
		t.Fatalf("metadataContent() error = %v", err)
	}

	// SaveProfile reads the content of a kind 0 event into a db.Profile.
	var read db.Profile
	if err := json.Unmarshal([]byte(content), &read); err != nil {
		t.Fatalf("decode content: %v", err)
	}
	if read.DisplayName.String != "Alice" {
		t.Errorf("display name read back = %q, want %q", read.DisplayName.String, "Alice")
	}
}
