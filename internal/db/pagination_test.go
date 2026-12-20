package db

import "testing"

func TestTimestampCursor(t *testing.T) {
	tests := map[string]struct {
		ts   int64
		want uint64
	}{
		"zero":     {0, 0},
		"positive": {1797784862, 1797784862},
		"negative": {-1, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := timestampCursor(tt.ts); got != tt.want {
				t.Errorf("timestampCursor(%d) = %d, want %d", tt.ts, got, tt.want)
			}
		})
	}
}
