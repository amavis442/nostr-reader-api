package db

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/nbd-wtf/go-nostr"
	"gorm.io/gorm"
)

// Event is a nostr event as the API returns it: the signed event with its
// author's profile, its replies in Children, the profiles and events it refers
// to in Refs, and Content with those references replaced by markers. Tree is
// the reply depth (0 for a root note) and Garbage marks spam.
type Event struct {
	Event    *nostr.Event      `json:"event"`
	Profile  Profile           `json:"profile"`
	Etags    []string          `json:"-"`
	Ptags    []string          `json:"-"`
	Garbage  bool              `json:"garbage"`
	Children map[string]*Event `json:"children"`
	Tree     int64             `json:"tree"`
	RootID   string            `json:"-"`
	Bookmark bool              `json:"bookmark"`
	Content  string            `json:"content"`
	Refs     Refs              `json:"refs"`
	Urls     pq.StringArray    `json:"urls"`
}

// Relay is a stored relay URL with the directions it is used for: Read for
// fetching events and Write for publishing. Search is stored, but no lookup
// selects relays by it yet.
type Relay struct {
	ID        uint      `json:"-"`
	URL       string    `gorm:"not null; unique; index,type:btree;type:varchar(255)" json:"url"`
	Read      bool      `gorm:"default: false;" json:"read"`
	Write     bool      `gorm:"default: false;" json:"write"`
	Search    bool      `gorm:"default: false;" json:"search"`
	CreatedAt time.Time `gorm:"default:current_timestamp" json:"-"`
	UpdatedAt time.Time `gorm:"default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the relay is updated.
func (entity *Relay) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Note is a stored text note (kind 1) in the notes table. ContentHash is the
// fingerprint used to drop duplicates; Garbage marks spam.
type Note struct {
	ID             uint           `gorm:"primaryKey" json:"-" db:"id"`
	UID            uuid.UUID      `gorm:"type:uuid;" db:"uid"`
	EventID        string         `gorm:"type:text;not null; unique; index;" json:"event_id" db:"event_id"`
	Pubkey         string         `gorm:"type:varchar(100);index,type:btree;not null;" json:"pubkey" db:"pubkey"`
	Kind           int            `gorm:"type:int;not null;index;" json:"kind" db:"kind"`
	EventCreatedAt int64          `gorm:"type:bigint; not null" json:"event_created_at" db:"event_created_at"`
	Content        string         `gorm:"type:text;" json:"content" db:"content"`
	TagsFull       string         `gorm:"type:text;" json:"tags" db:"tags_full"`
	ContentHash    string         `gorm:"type:text; unique; index;comment:content hash" json:"hash" db:"hash"`
	Ptags          pq.StringArray `gorm:"type:text[];index:idx_notes_ptags,type:gin" json:"-" db:"ptags"`
	Etags          pq.StringArray `gorm:"type:text[];index:idx_notes_etags,type:gin" json:"-" db:"etags"`
	Sig            string         `gorm:"type:varchar(200);not null;" json:"sig" db:"sig"`
	Garbage        bool           `gorm:"type:bool;not null;default:false" json:"-" db:"garbage"`
	Raw            []byte         `gorm:"type:jsonb;not null;" json:"-" db:"raw"`
	CreatedAt      sql.NullTime   `gorm:"type:TIMESTAMPTZ;default:current_timestamp" json:"-" db:"created_at"`
	UpdatedAt      sql.NullTime   `gorm:"type:TIMESTAMPTZ;default:null" json:"-" db:"updated_at"`
	Root           bool           `gorm:"type:bool;not null;default:false;index;comment:Is this the root note" json:"-" db:"root"`
	Urls           pq.StringArray `gorm:"type:text[];index:idx_notes_urls,type:gin" json:"urls" db:"urls"`
	ProfileID      *uint          `gorm:"type:bigint;default null;" json:"profile_id,omitempty" db:"profile_id"`
}

// BeforeCreate is a GORM hook that gives a new note a UUIDv7 in its uid
// column. It returns the error when no UUID can be generated.
func (entity *Note) BeforeCreate(tx *gorm.DB) error {
	newUUID, err := uuid.NewV7()
	tx.Statement.SetColumn("uid", newUUID)
	return err
}

// BeforeUpdate is a GORM hook that sets updated_at to the current time before
// the note is updated.
func (entity *Note) BeforeUpdate(tx *gorm.DB) error {
	entity.UpdatedAt.Time = time.Now()
	tx.Statement.SetColumn("updated_at", time.Now())
	return nil
}

// Notification marks a stored note that mentions the user; Seen is set once it
// has been read.
type Notification struct {
	ID        uint `gorm:"primaryKey" json:"id"`
	NoteID    uint `gorm:"not null"  json:"note_id"`
	Note      Note
	Seen      bool      `gorm:"default:false" json:"seen"`
	CreatedAt time.Time `gorm:"default:current_timestamp" json:"-"`
	UpdatedAt time.Time `gorm:"default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the notification is updated.
func (entity *Notification) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Profile is the stored profile metadata (kind 0) of a pubkey.
type Profile struct {
	ID          uint           `gorm:"primaryKey" json:"-" db:"id"`
	UID         uuid.UUID      `gorm:"type:uuid;" db:"uid"`
	Pubkey      string         `gorm:"index,type:btree;not null;unique;type:varchar(100)" json:"pubkey" db:"pubkey"`
	Name        NullString     `gorm:"type:varchar(255)" json:"name" db:"name" swaggertype:"string"`
	About       NullString     `gorm:"type:text" json:"about" db:"about" swaggertype:"string"`
	Picture     NullString     `gorm:"type:varchar(255)" json:"picture" db:"picture" swaggertype:"string"`
	Website     NullString     `gorm:"type:varchar(255)" json:"website" db:"website" swaggertype:"string"`
	Nip05       NullString     `gorm:"type:varchar(255)" json:"nip05" db:"nip05" swaggertype:"string"`
	Lud16       NullString     `gorm:"type:varchar(255)" json:"lud16" db:"lud16" swaggertype:"string"`
	DisplayName NullString     `gorm:"type:varchar(255)" json:"display_name" db:"display_name" swaggertype:"string"`
	Raw         []byte         `gorm:"not null;type:jsonb" json:"-" db:"raw"`
	Urls        pq.StringArray `gorm:"type:text[];index:idx_profile_urls,type:gin" json:"urls" db:"urls" swaggertype:"array,string"`
	CreatedAt   sql.NullTime   `gorm:"type:timestamp;default:current_timestamp" json:"-" db:"created_at"`
	UpdatedAt   sql.NullTime   `gorm:"type:timestamp;default:null" json:"-" db:"updated_at"`
	Followed    bool           `gorm:"type:bool;default:false;not null" json:"followed" db:"-"`
	Blocked     bool           `gorm:"type:bool;default:false;not null" json:"blocked" db:"-"`
	// Notes       []Note         `gorm:"foreignKey:ProfileID;references:ID"`
}

// BeforeCreate is a GORM hook that gives a new profile a UUIDv7 in UID. It
// returns the error when no UUID can be generated.
func (profile *Profile) BeforeCreate(_ *gorm.DB) (err error) {
	newUUID, err := uuid.NewV7()
	profile.UID = newUUID
	// tx.Statement.SetColumn("uid", newUUID)
	return
}

// BeforeUpdate is a GORM hook that sets UpdatedAt.Time to the current time
// before the profile is updated. It leaves UpdatedAt.Valid unchanged.
func (profile *Profile) BeforeUpdate(_ *gorm.DB) (err error) {
	profile.UpdatedAt.Time = time.Now()
	// tx.Statement.SetColumn("updated_at", time.Now())
	return
}

// Refs holds the events and profiles a note refers to, keyed by event id and
// by pubkey.
type Refs struct {
	Event   map[string]*nostr.Event `json:"event"`
	Profile map[string]*Profile     `json:"profile"`
}

// Block is a pubkey whose notes are hidden.
type Block struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	Pubkey    string    `gorm:"index,type:btree;not null;unique;type:varchar(100)" json:"pubkey"`
	CreatedAt time.Time `gorm:"type:timestamp;default:current_timestamp" json:"-"`
	UpdatedAt time.Time `gorm:"type:timestamp;default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the block is updated.
func (entity *Block) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Follow is a pubkey the user follows; its notes make up the follow feed.
type Follow struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	Pubkey    string    `gorm:"index,type:btree;unique;type:varchar(100)"  json:"pubkey"`
	CreatedAt time.Time `gorm:"type:timestamp;default:current_timestamp" json:"-"`
	UpdatedAt time.Time `gorm:"type:timestamp;default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the follow is updated.
func (entity *Follow) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Watermark is the read position of a feed: the event_created_at of the
// newest note the user has caught up to in that feed context.
type Watermark struct {
	Context        string    `gorm:"primaryKey;type:varchar(20)" json:"context"`
	EventCreatedAt int64     `gorm:"type:bigint;not null;default:0" json:"event_created_at"`
	UpdatedAt      time.Time `gorm:"type:TIMESTAMPTZ;default:current_timestamp" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the watermark is updated.
func (entity *Watermark) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Tree links a reply (EventID) to the root note of its thread and to the note
// it replies to; ReplyEventID is empty for a direct reply to the root.
type Tree struct {
	ID           uint      `gorm:"primaryKey" json:"-"`
	EventID      string    `gorm:"type:varchar(100);index,type:btree;not null;unique;" json:"event_id"`
	RootEventID  string    `gorm:"type:varchar(100);index,type:btree;not null;" json:"root_event_id"`
	ReplyEventID string    `gorm:"type:varchar(100);index,type:btree;not null;" json:"reply_event_id"`
	CreatedAt    time.Time `gorm:"type:timestamp;default:current_timestamp" json:"-"`
	UpdatedAt    time.Time `gorm:"type:timestamp;default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the tree is updated.
func (entity *Tree) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Bookmark is a note the user bookmarked.
type Bookmark struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	EventID   string    `gorm:"index;not null;unique;type:varchar(100)" json:"event_id"`
	NoteID    *uint     `gorm:"type:bigint;index,type:btree;not null;unique;" json:"-"`
	CreatedAt time.Time `gorm:"default:current_timestamp" json:"-"`
	UpdatedAt time.Time `gorm:"default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the bookmark is updated.
func (entity *Bookmark) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}

// Vote is the value of a reaction: Like or Dislike.
type Vote string

// The votes a reaction can hold.
const (
	Like    Vote = "like"
	Dislike Vote = "dislike"
)

// Scan implements sql.Scanner. It reads a vote from a []byte or string
// column, reads NULL as "", and returns an error for any other type.
func (p *Vote) Scan(value interface{}) error {
	switch v := value.(type) {
	case []byte:
		*p = Vote(v)
	case string:
		*p = Vote(v)
	case nil:
		*p = ""
	default:
		return fmt.Errorf("unsupported type for Vote: %T", value)
	}
	return nil
}

// Value implements driver.Valuer and stores the vote as its string.
func (p Vote) Value() (driver.Value, error) {
	return string(p), nil
}

// Reaction is a stored reaction (kind 7) of Pubkey to the note
// TargetEventID, sent in the event FromEventID.
type Reaction struct {
	ID            uint      `gorm:"primaryKey" json:"-"`
	Pubkey        string    `gorm:"index:idx_vote_tables_pubkey_target;unique;not null" json:"pubkey"`
	Content       string    `gorm:"not null"  json:"content"`
	CurrentVote   Vote      `gorm:"type:vote;not null"  json:"vote"`
	TargetEventID string    `gorm:"index:idx_vote_tables_pubkey_target;unique;not null" json:"target_event_id"`
	FromEventID   string    `gorm:"index;not null"  json:"from_event_id"`
	NoteID        uint      `gorm:"type:bigint;index,type:btree;not null;" json:"-"`
	CreatedAt     time.Time `gorm:"default:current_timestamp" json:"-"`
	UpdatedAt     time.Time `gorm:"default:null" json:"-"`
}

// BeforeUpdate is a GORM hook that sets UpdatedAt to the current time before
// the reaction is updated.
func (entity *Reaction) BeforeUpdate(_ *gorm.DB) error {
	entity.UpdatedAt = time.Now()
	return nil
}
