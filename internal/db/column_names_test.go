package db

import (
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

// TestColumnNames pins the database columns of fields whose Go names follow
// the Go initialism rules (EventID, URL, ...). GORM derives the column from the
// field name, so a rename must not change the column the migrations created.
func TestColumnNames(t *testing.T) {
	tests := []struct {
		model  any
		field  string
		column string
	}{
		{&Bookmark{}, "EventID", "event_id"},
		{&Note{}, "EventID", "event_id"},
		{&NotesAndProfiles{}, "EventID", "event_id"},
		{&Reaction{}, "TargetEventID", "target_event_id"},
		{&Reaction{}, "FromEventID", "from_event_id"},
		{&Relay{}, "URL", "url"},
		{&Tree{}, "EventID", "event_id"},
		{&Tree{}, "RootEventID", "root_event_id"},
		{&Tree{}, "ReplyEventID", "reply_event_id"},
	}

	cache := &sync.Map{}
	for _, tt := range tests {
		s, err := schema.Parse(tt.model, cache, schema.NamingStrategy{})
		if err != nil {
			t.Fatalf("schema.Parse(%T) error = %v", tt.model, err)
		}
		t.Run(s.Name+"."+tt.field, func(t *testing.T) {
			f := s.LookUpField(tt.field)
			if f == nil {
				t.Fatalf("%s has no field %s", s.Name, tt.field)
			}
			if f.DBName != tt.column {
				t.Errorf("column = %q, want %q", f.DBName, tt.column)
			}
		})
	}
}
