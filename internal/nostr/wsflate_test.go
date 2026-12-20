package nostr

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"testing"

	"github.com/gobwas/ws/wsflate"
)

// TestWebsocketCompressionWritesMessages writes messages the way go-nostr's
// Connection.WriteMessage does when a relay negotiates permessage-deflate.
// gobwas/ws before v1.5.0 fails here with Go 1.27 ("wsflate: bad compressor:
// unexpected stream tail"), which made publishing to those relays fail.
func TestWebsocketCompressionWritesMessages(t *testing.T) {
	fw := wsflate.NewWriter(nil, func(w io.Writer) wsflate.Compressor {
		f, err := flate.NewWriter(w, 4)
		if err != nil {
			t.Fatalf("flate.NewWriter() error = %v", err)
		}
		return f
	})

	for i := range 3 {
		var buf bytes.Buffer
		fw.Reset(&buf)
		msg := fmt.Sprintf(`["EVENT",{"kind":0,"content":"message %d"}]`, i)
		if _, err := io.Copy(fw, bytes.NewReader([]byte(msg))); err != nil {
			t.Fatalf("message %d: write error = %v", i, err)
		}
		if err := fw.Close(); err != nil {
			t.Fatalf("message %d: Close() error = %v", i, err)
		}
	}
}
