package db

import (
	"context"
	"errors"
	"testing"
)

func TestSaveProfileWithoutEventReturnsErrNoEvent(t *testing.T) {
	st := &Storage{}

	tests := map[string]*Event{
		"nil event":        nil,
		"event without ev": {},
	}
	for name, ev := range tests {
		t.Run(name, func(t *testing.T) {
			err := st.SaveProfile(context.Background(), ev)
			if !errors.Is(err, ErrNoEvent) {
				t.Fatalf("SaveProfile() error = %v, want ErrNoEvent", err)
			}
		})
	}
}
