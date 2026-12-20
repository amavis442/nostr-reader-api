package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"amavis442/nostr-reader/internal/logger"
	"amavis442/nostr-reader/internal/tag"

	// Sqlite driver based on CGO
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/microcosm-cc/bluemonday"
	"github.com/nbd-wtf/go-nostr"
	sdk "github.com/nbd-wtf/nostr-sdk"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormLogger "gorm.io/gorm/logger"
)

// Config holds the PostgreSQL connection settings from config.json and
// Retention, the number of days notes are kept when cleaning.
type Config struct {
	User      string `json:"user"`
	Password  string `json:"password"`
	Dbname    string `json:"dbname"`
	Port      int    `json:"port"`
	Host      string `json:"host"`
	Retention int    `json:"retention"`
}

// Storage reads and writes notes, profiles, relays and related data through
// GORM. Filter holds regular expressions: a note whose content matches one is
// stored as garbage. Pubkey is the user's own pubkey.
type Storage struct {
	Filter   []string
	Count    int64
	GormDB   *gorm.DB
	Env      string
	Pubkey   string
	DbConfig *Config
}

// SetEnvironment sets the environment name; with "devel" the SQL queries are
// logged.
func (st *Storage) SetEnvironment(env string) {
	st.Env = env
}

// session returns a gorm handle that enables SQL query logging only in the
// development environment, so production logs are not flooded with queries.
func (st *Storage) session() *gorm.DB {
	if st.Env == "devel" {
		return st.GormDB.Debug()
	}
	return st.GormDB
}

// Connect opens a GORM connection to the PostgreSQL database in cfg and keeps
// cfg for Clean. It returns the error from opening the connection.
func (st *Storage) Connect(_ context.Context, cfg *Config) error {
	var err error

	st.DbConfig = cfg

	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%d sslmode=disable TimeZone=Europe/Amsterdam",
		cfg.Host,
		cfg.User,
		cfg.Password,
		cfg.Dbname,
		cfg.Port)

	st.GormDB, err = gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger:      gormLogger.Default.LogMode(gormLogger.Silent),
		PrepareStmt: true,
	})

	log.Println("Connect() -> Connected to database:", cfg.Dbname)
	return err
}

// Clean deletes the notes, with their reactions and notifications, that were
// stored more than DbConfig.Retention days ago, in one transaction. Errors are
// logged and returned; on an error nothing is deleted.
func (st *Storage) Clean(ctx context.Context) error {
	then := time.Now().AddDate(0, 0, -1*st.DbConfig.Retention)
	past := fmt.Sprintf("%d-%d-%d 00:00:00\n",
		then.Year(),
		then.Month(),
		then.Day())

	var err error
	return st.GormDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err = tx.Exec(`DELETE FROM reactions WHERE note_id in (SELECT id FROM notes WHERE created_at <= $1);`, past).Error
		if err != nil {
			log.Println(err.Error())
			return err
		}
		err = tx.Exec(`DELETE FROM notifications WHERE note_id in (SELECT id FROM notes WHERE created_at <= $1);`, past).Error
		if err != nil {
			log.Println(err.Error())
			return err
		}
		err = tx.Exec(`DELETE FROM notes WHERE created_at <= $1;`, past).Error
		if err != nil {
			log.Println(err.Error())
			return err
		}

		return nil
	})
}

// ErrNoEvent is returned when an Event without a nostr event is passed to be
// saved.
var ErrNoEvent = errors.New("no nostr event to save")

// SaveProfile parses the profile metadata in ev's content and creates or
// updates the profile of ev's author. When the profile already existed, the
// author's notes are linked to it. Authors whose picture comes from
// randomuser.me are blocked. It returns an error when the content is not valid
// JSON or a query fails, and ErrNoEvent when ev holds no nostr event.
func (st *Storage) SaveProfile(ctx context.Context, ev *Event) error {
	if ev == nil || ev.Event == nil {
		return ErrNoEvent
	}

	var data Profile
	content := ev.Event.Content
	err := json.Unmarshal([]byte(content), &data)
	if err != nil {
		slog.Error(fmt.Sprintf("%s SaveProfile() --> Unmarshal:: %s", logger.GetCallerInfo(1), err.Error()))
		return err
	}

	jsonbuf := bytes.NewBuffer(nil)
	jsonbuf.Reset()
	enc := json.NewEncoder(jsonbuf)
	// turn off stupid go json encoding automatically doing HTML escaping...
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ev.Event); err != nil {
		log.Println(err)
		return err
	}
	jsonBufBytes := jsonbuf.Bytes()
	newUUID, _ := uuid.NewV7()
	profile := &Profile{
		Pubkey:      ev.Event.PubKey,
		UID:         newUUID,
		Name:        data.Name,
		About:       data.About,
		Picture:     data.Picture,
		Website:     data.Website,
		Nip05:       data.Nip05,
		Lud16:       data.Lud16,
		DisplayName: data.DisplayName,
		Raw:         jsonBufBytes,
		Urls:        ev.Urls,
	}
	profile.UpdatedAt.Time = time.Now()

	slog.Info(fmt.Sprintf("SaveProfile() -> Adding or updating profile: pubkey = %s", profile.Pubkey))

	var searchProfile Profile
	if err := st.GormDB.Model(&Profile{}).Where(Profile{Pubkey: ev.Event.PubKey}).Find(&searchProfile).Error; err != nil {
		slog.Error(fmt.Sprintf("%s SaveProfile() -> Query error", logger.GetCallerInfo(1)), "pubkey", ev.Event.PubKey, "error", err.Error())
		return err
	}

	result := st.GormDB.Where(Profile{Pubkey: ev.Event.PubKey}).
		Assign(profile).
		FirstOrCreate(&profile)
	if result.Error != nil {
		return result.Error
	}

	if st.GormDB.Error != nil {
		log.Print(st.GormDB.Error.Error())
		return st.GormDB.Error
	}

	picture := data.Picture.String
	// Should be in a dynamic list, so you can add to it or remove items.
	if picture != "" && len(picture) > len("https://randomuser.me") && picture[0:len("https://randomuser.me")] == "https://randomuser.me" {
		if err := st.CreateBlock(ctx, ev.Event.PubKey); err != nil {
			return err
		}
	}
	if searchProfile.ID != 0 {
		st.GormDB.Model(&Note{}).Where(Note{Pubkey: ev.Event.PubKey}).Update("profile_id", searchProfile.ID)
	}
	return nil
}

// SaveProfiles calls SaveProfile for each event and stops at the first error,
// which it returns.
func (st *Storage) SaveProfiles(ctx context.Context, evs []*Event) error {
	for _, ev := range evs {
		err := st.SaveProfile(ctx, ev)
		if err != nil {
			return err
		}
	}

	return nil
}

// SaveEvents stores evs by kind: profiles (kind 0) with SaveProfile, text
// notes (kind 1) with SaveNote, and reactions (kind 7) with SaveReaction when
// the note they react to is stored. Events from the future or older than
// maxAgeDays are skipped. It returns the authors of the saved notes and the
// ids of the root and reply notes that are referred to but not stored yet. It
// stops at the first error.
func (st *Storage) SaveEvents(ctx context.Context, evs []*Event, maxAgeDays int) (pubkeys []string, missingEventIDs []string, err error) {
	pubkeys = make([]string, 0)
	missingEventIDs = make([]string, 0)
	past := time.Now().AddDate(0, 0, -maxAgeDays)

	for _, ev := range evs {

		if ev.Event.CreatedAt.Time().Unix() > time.Now().Unix() || ev.Event.CreatedAt.Time().Unix() < past.Unix() { // Ignore events with timestamp in the future or to far in the past.
			continue
		}

		etags, _, _, _, _, _ := tag.ProcessTags(ev.Event, st.Pubkey)

		if ev.Event.Kind == 0 {
			if err := st.SaveProfile(ctx, ev); err != nil {
				return nil, nil, err
			}
		}

		if ev.Event.Kind == 1 {
			note, missing, err := st.SaveNote(ctx, ev)
			if err != nil {
				return nil, nil, err
			}
			pubkeys = append(pubkeys, note.Pubkey)
			missingEventIDs = append(missingEventIDs, missing...)
		}

		// votes
		if ev.Event.Kind == 7 && len(etags) > 0 {
			t := ev.Event.Tags.GetFirst([]string{"e"})
			if t != nil {
				targetEventID := t.Value()

				var result Note
				st.GormDB.WithContext(ctx).Where("event_id = ?", targetEventID).Find(&result) // only add votes for existing

				if result.ID > 0 {
					st.SaveReaction(ctx, ev.Event, targetEventID, result.ID)
				}
			}
		}
	}
	return pubkeys, missingEventIDs, nil
}

// SaveNote cleans the content of event (HTML stripped, entities decoded),
// marks it as garbage when it matches a Filter pattern or mentions more than
// four npubs, keeps at most 8 e and 8 p tags, and stores it as a Note linked
// to its author's profile.
//
// A duplicate, by event id or by content fingerprint, is not stored again: its
// relay URLs are added to the stored note instead. For a new reply it stores
// the thread tree, a notification when the reply mentions the user, and
// returns the ids of the root and reply notes that are not stored yet.
func (st *Storage) SaveNote(ctx context.Context, event *Event) (Note, []string, error) {
	var tree tag.EventTree
	var missing []string
	ev := event.Event
	etags, ptags, hasNotification, isRoot, tree, _ := tag.ProcessTags(ev, st.Pubkey)
	ptagsNum := len(ptags)
	etagsNum := len(etags)

	tagJSON, err := json.Marshal(ev.Tags)
	if err != nil {
		slog.Warn(logger.GetCallerInfo(1), "error", err.Error())
	}

	p := bluemonday.StrictPolicy()

	// The policy can then be used to sanitize lots of input and it is safe to use the policy in multiple goroutines
	ev.Content = p.Sanitize(ev.Content)
	ev.Content = strings.ReplaceAll(ev.Content, "&#39;", "'")
	ev.Content = strings.ReplaceAll(ev.Content, "&#34;", "\"")
	ev.Content = strings.ReplaceAll(ev.Content, "&lt;", "<")
	ev.Content = strings.ReplaceAll(ev.Content, "&gt;", ">")
	ev.Content = strings.ReplaceAll(ev.Content, "&amp;", "&")
	ev.Content = strings.ReplaceAll(ev.Content, "<br>", "\n")
	ev.Content = strings.ReplaceAll(ev.Content, "<br/>", "\n")

	Garbage := false
	for _, f := range st.Filter {
		matched, _ := regexp.MatchString(f, ev.Content)
		if matched {
			Garbage = true
		}
	}
	if strings.Count(ev.Content, "@npub") > 4 {
		Garbage = true
	}
	// re.MatchString(ev.Content)

	ev.Content = strings.ReplaceAll(ev.Content, "\u0000", "")
	ptagsSliceSize := ptagsNum
	if ptagsNum > 8 {
		ptagsSliceSize = 8
	}
	etagsSliceSize := etagsNum
	if etagsNum > 8 {
		etagsSliceSize = 8
	}
	ptags = ptags[0:ptagsSliceSize] // Idiots who put a lot of ptags in it. Bad clients
	etags = etags[0:etagsSliceSize] // Same story as with ptags.

	jsonbuf := bytes.NewBuffer(nil)
	jsonbuf.Reset()
	enc := json.NewEncoder(jsonbuf)
	// turn off stupid go json encoding automatically doing HTML escaping...
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ev); err != nil {
		slog.Warn(logger.GetCallerInfo(1), "error", err.Error())
		return Note{}, nil, err
	}

	// Root notes deduplicate on author + content. Replies additionally fold in
	// their root and reply ids, so the same text copied into another branch is
	// kept instead of being dropped as a false duplicate of the first reply.
	fingerprint := contentFingerprint(ev.PubKey, ev.Content)
	if !isRoot {
		fingerprint = replyFingerprint(ev.PubKey, ev.Content, tree.RootTag, tree.ReplyTag)
	}

	newUUID, _ := uuid.NewV7()
	note := Note{}
	note.EventID = ev.ID
	note.UID = newUUID
	note.Pubkey = ev.PubKey
	note.Kind = ev.Kind
	note.EventCreatedAt = ev.CreatedAt.Time().Unix()
	note.Content = ev.Content
	note.ContentHash = fingerprint
	note.TagsFull = string(tagJSON)
	note.Sig = ev.Sig
	note.Ptags = ptags
	note.Etags = etags
	note.Garbage = Garbage
	note.Raw = jsonbuf.Bytes()
	note.Root = isRoot
	note.Urls = event.Urls
	note.UpdatedAt.Time = time.Now()

	var searchProfile Profile
	if err := st.GormDB.Model(&Profile{}).Where(Profile{Pubkey: ev.PubKey}).Find(&searchProfile).Error; err != nil {
		slog.Error(fmt.Sprintf("%s SaveNote() -> Query error", logger.GetCallerInfo(1)), "pubkey", ev.PubKey, "error", err.Error())
		return Note{}, nil, err
	}
	if searchProfile.ID > 0 {
		note.ProfileID = &searchProfile.ID
	}

	tx := st.GormDB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true})
	if st.Env == "devel" {
		tx = tx.Debug()
	}

	result := tx.Create(&note)
	if result.Error != nil {
		slog.Warn(logger.GetCallerInfo(1), "error", result.Error.Error())
		return Note{}, nil, result.Error
	}

	// Duplicate: the note already exists, either the same event from another
	// relay (event_id conflict) or a repost with identical content
	// (content_hash conflict). Merge this copy's relay URLs onto the stored
	// note and skip re-processing its thread and notification.
	if result.RowsAffected == 0 {
		if err := st.mergeNoteUrls(ctx, fingerprint, note.Urls); err != nil {
			slog.Warn(logger.GetCallerInfo(1), "error", err.Error())
		}
		return note, missing, nil
	}

	if note.ID > 0 && len(tree.RootTag) > 0 {
		treeData := Tree{EventID: ev.ID, RootEventID: tree.RootTag, ReplyEventID: tree.ReplyTag}
		err = st.GormDB.Model(&Tree{}).WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&treeData).Error
		if err != nil {
			slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		}

		if hasNotification {
			notification := Notification{NoteID: note.ID}
			err = st.GormDB.Model(&Notification{}).WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&notification).Error
			if err != nil {
				slog.Error(logger.GetCallerInfo(1), "error", err.Error())
			}
		}

		// Check if we already have the root Note
		var searchNoteRootNote Note
		err = st.GormDB.Model(&Note{}).Where(&Note{EventID: tree.RootTag}).Find(&searchNoteRootNote).Error
		if err != nil {
			slog.Error(logger.GetCallerInfo(1), "error", err.Error())
			return Note{}, nil, err
		}
		if searchNoteRootNote.ID == 0 {
			missing = append(missing, tree.RootTag)
		}

		// Same goes for reply which is replied to
		if len(tree.ReplyTag) > 0 {
			var searchNoteReplyNote Note
			err = st.GormDB.Model(&Note{}).Where(&Note{EventID: tree.ReplyTag}).Find(&searchNoteReplyNote).Error
			if err != nil {
				slog.Error(logger.GetCallerInfo(1), "error", err.Error())
				return Note{}, nil, err
			}
			if searchNoteReplyNote.ID == 0 {
				missing = append(missing, tree.ReplyTag)
			}
		}
	}

	return note, missing, nil
}

// mergeNoteUrls appends the given relay URLs to the stored note carrying this
// content fingerprint, de-duplicating the resulting array. It is used when a
// duplicate event is skipped on insert so we still record every relay the
// content was seen on.
func (st *Storage) mergeNoteUrls(ctx context.Context, contentHash string, urls []string) error {
	if len(urls) == 0 {
		return nil
	}
	return st.GormDB.WithContext(ctx).
		Model(&Note{}).
		Where("content_hash = ?", contentHash).
		Update("urls", gorm.Expr("ARRAY(SELECT DISTINCT unnest(urls || ?::text[]))", pq.Array(urls))).Error
}

// SaveReaction stores ev as a reaction to the note with id notesID: a dislike
// when the content is "-", otherwise a like. A reaction that already exists is
// ignored; query errors are logged.
func (st *Storage) SaveReaction(ctx context.Context, ev *nostr.Event, targetEventID string, notesID uint) {
	vote := Reaction{
		Pubkey:        ev.PubKey,
		Content:       ev.Content,
		CurrentVote:   Like,
		TargetEventID: targetEventID,
		FromEventID:   ev.ID,
		NoteID:        notesID,
	}
	if ev.Content == "-" {
		vote.CurrentVote = Dislike
	}

	err := st.GormDB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&vote).Error
	if err != nil {
		slog.Error(logger.GetCallerInfo(1), "Query error", err.Error())
	}
}

// Options selects a feed: the bookmarks when BookMark is set, otherwise the
// notes of followed (Follow) or other (global) authors.
type Options struct {
	Follow   bool
	BookMark bool
	Renew    bool
}

// feedFilter returns the WHERE clause and its arguments that select the notes
// of the feed described by options. The bookmark feed only checks the
// bookmarked flag, so bookmarked notes of followed authors are included too.
// The other feeds select on both followed and bookmarked.
func feedFilter(options Options) (string, []any) {
	if options.BookMark {
		return "bookmarked = ?", []any{true}
	}
	return "followed = ? AND bookmarked = ?", []any{options.Follow, false}
}

// GetCaughtUpAt returns the read watermark (an event_created_at Unix time)
// stored for feedContext. When none is stored, or it is 0, it returns the time
// 24 hours ago.
func (st *Storage) GetCaughtUpAt(ctx context.Context, feedContext string) (int64, error) {
	var watermark Watermark
	result := st.GormDB.WithContext(ctx).Where("context = ?", feedContext).First(&watermark)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return time.Now().Add(-24 * time.Hour).Unix(), nil
		}
		return 0, result.Error
	}
	if watermark.EventCreatedAt == 0 {
		return time.Now().Add(-24 * time.Hour).Unix(), nil
	}
	return watermark.EventCreatedAt, nil
}

// SetCaughtUpAt stores the newest event_created_at of the feed selected by
// options as the read watermark for feedContext, or 0 when the feed is empty.
func (st *Storage) SetCaughtUpAt(ctx context.Context, feedContext string, options Options) error {
	var maxAt int64
	feedQuery, feedArgs := feedFilter(options)
	st.GormDB.WithContext(ctx).Model(&NotesAndProfiles{}).
		Select("COALESCE(MAX(event_created_at), 0)").
		Where(feedQuery, feedArgs...).
		Scan(&maxAt)

	watermark := Watermark{
		Context:        feedContext,
		EventCreatedAt: maxAt,
		UpdatedAt:      time.Now(),
	}
	return st.GormDB.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "context"}},
			DoUpdates: clause.AssignmentColumns([]string{"event_created_at", "updated_at"}),
		}).Create(&watermark).Error
}

// GetNewNotesCount returns how many notes of the feed selected by options are
// newer than the read watermark of feedContext.
func (st *Storage) GetNewNotesCount(ctx context.Context, feedContext string, options Options) (int, error) {
	caughtUpAt, err := st.GetCaughtUpAt(ctx, feedContext)
	if err != nil {
		return 0, err
	}
	var count int
	feedQuery, feedArgs := feedFilter(options)
	tx := st.GormDB.WithContext(ctx).Model(&NotesAndProfiles{}).
		Select(`COUNT(id)`).
		Where("event_created_at > ?", caughtUpAt).
		Where(feedQuery, feedArgs...).
		Find(&count)

	if tx.Error != nil {
		return 0, tx.Error
	}
	return count, nil
}

// NotesAndProfiles is a row of the notes_and_profiles view: a note with its
// author's profile and whether the author is followed and the note
// bookmarked.
type NotesAndProfiles struct {
	ID             uint64          `gorm:"type:bigint"`
	NoteUUID       uuid.UUID       `gorm:"type:uuid"`
	EventID        string          `gorm:"type:text"`
	Pubkey         string          `gorm:"type:varchar(100)"`
	Kind           int             `gorm:"type:int"`
	EventCreatedAt nostr.Timestamp `gorm:"type:bigint"`
	Content        string          `gorm:"type:text"`
	TagsFull       nostr.Tags      `gorm:"type:text"`
	Sig            string          `gorm:"type:varchar(200)"`
	Etags          pq.StringArray  `gorm:"type:text[]"`
	Ptags          pq.StringArray  `gorm:"type:text[]"`
	ProfileUUID    uuid.UUID       `gorm:"type:uuid"`
	Name           NullString      `gorm:"type:varchar(255)"`
	About          NullString      `gorm:"type:text"`
	Picture        NullString      `gorm:"type:varchar(255)"`
	Website        NullString      `gorm:"type:varchar(255)"`
	Nip05          NullString      `gorm:"type:varchar(255)"`
	Lud16          NullString      `gorm:"type:varchar(255)"`
	DisplayName    NullString      `gorm:"type:varchar(255)"`
	Followed       bool            `gorm:"type:bool;"`
	Bookmarked     bool            `gorm:"type:bool;"`
}

// ServerState is the kind of page request GetNotes handles.
type ServerState int

// The page requests: the first page, the next (older) or previous (newer)
// page, and a refresh from the current cursor.
const (
	StateInit ServerState = iota
	StateNext
	StatePrev
	StateRefresh
)

var stateName = map[ServerState]string{
	StateInit:    "init",
	StateNext:    "next",
	StatePrev:    "prev",
	StateRefresh: "refresh",
}

// GetNotes returns one page of root notes from the feed selected by options,
// newest first, each with its replies. Garbage notes and notes of blocked
// authors are left out by the notes_and_profiles view. The page starts at
// p.Cursor in p.Direction; afterwards p.Cursor is the oldest timestamp on the
// page and p.HasNext and p.HasPrev say whether there are newer and older
// notes. The context argument is not used.
func (st *Storage) GetNotes(ctx context.Context, _ string, p *Pagination, options Options) (*[]Event, error) {
	var state string
	if p.Cursor == 0 {
		state = stateName[StateInit]
	}
	if p.Cursor > 0 {
		state = stateName[StateRefresh]
	}
	if p.Direction == "next" {
		state = stateName[StateNext]
	}
	if p.Direction == "prev" {
		state = stateName[StatePrev]
	}
	slog.Info("State is: ", "state", state)

	feedQuery, feedArgs := feedFilter(options)
	tx := st.session().Where(feedQuery, feedArgs...)

	switch state {
	case stateName[StateInit], stateName[StateRefresh]:
		tx = tx.Order("event_created_at DESC")
	case stateName[StateNext]:
		tx = tx.Where("event_created_at > ?", p.Cursor).Order("event_created_at ASC")
	case stateName[StatePrev]:
		tx = tx.Where("event_created_at < ?", p.Cursor).Order("event_created_at DESC")
	}

	tx = tx.Limit(int(p.GetPerPage()))

	var rows []NotesAndProfiles
	tx.Find(&rows)
	if len(rows) == 0 {
		return &[]Event{}, nil
	}

	// Sort DESC by event timestamp for consistent display regardless of query order.
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].EventCreatedAt > rows[j].EventCreatedAt
	})

	if len(rows) > 0 {
		maxTS := uint64(rows[0].EventCreatedAt)
		minTS := uint64(rows[len(rows)-1].EventCreatedAt)

		// Return the oldest timestamp on the page as cursor — the frontend uses it
		// for "prev" navigation (event_created_at < minTS).
		// For "next", the frontend extracts the newest timestamp from the event list.
		p.Cursor = minTS

		// A partial page means no more results in the direction we were paginating.
		partialPage := len(rows) < int(p.GetPerPage())

		if !partialPage || state == stateName[StatePrev] {
			var count int64
			st.session().Model(&NotesAndProfiles{}).
				Where(feedQuery, feedArgs...).
				Where("event_created_at > ?", maxTS).
				Limit(1).Count(&count)
			p.HasNext = count > 0
		}

		if !partialPage || state != stateName[StatePrev] {
			var count int64
			st.session().Model(&NotesAndProfiles{}).
				Where(feedQuery, feedArgs...).
				Where("event_created_at < ?", minTS).
				Limit(1).Count(&count)
			p.HasPrev = count > 0
		}
	}

	eventMap, keys, _, err := st.procesEventRows(&rows)
	if err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		return &[]Event{}, err
	}

	if err := st.getChildren(ctx, eventMap); err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		return &[]Event{}, err
	}

	events := make([]Event, 0)
	// Make sure the order stays the same
	for _, k := range keys {
		events = append(events, eventMap[k])
	}

	return &events, nil
}

// GetNotifications returns one page of notifications (notes that mention the
// user), newest first, as the root notes of their threads with their replies.
// Afterwards p.Cursor, p.HasNext and p.HasPrev are set as in GetNotes, but
// here next means older notes. On a query error it returns nil and no error.
func (st *Storage) GetNotifications(ctx context.Context, p *Pagination) (*[]Event, error) {
	var state string
	if p.Cursor == 0 {
		state = stateName[StateInit]
	}
	if p.Cursor > 0 {
		state = stateName[StateRefresh]
	}
	if p.Direction == "next" {
		state = stateName[StateNext]
	}
	if p.Direction == "prev" {
		state = stateName[StatePrev]
	}
	slog.Info("State is: ", "state", state)

	tx := st.session().Model(&Note{}).
		Joins("JOIN notifications ON (notifications.note_id = notes.id)")

	switch state {
	case stateName[StateInit], stateName[StateRefresh]:
		tx = tx.Order("notes.event_created_at DESC")
	case stateName[StateNext]:
		tx = tx.Where("notes.event_created_at < ?", p.Cursor).Order("notes.event_created_at DESC")
	case stateName[StatePrev]:
		tx = tx.Where("notes.event_created_at > ?", p.Cursor).Order("notes.event_created_at ASC")
	}
	tx = tx.Limit(int(p.GetPerPage()))

	var notes []Note
	tx.Find(&notes)
	if len(notes) == 0 {
		return &[]Event{}, nil
	}

	// Sort DESC by event timestamp for consistent display regardless of query order.
	sort.Slice(notes, func(i, j int) bool {
		return notes[i].EventCreatedAt > notes[j].EventCreatedAt
	})

	perPage := int(p.GetPerPage())

	if len(notes) > 0 {
		maxTS := uint64(notes[0].EventCreatedAt)
		minTS := uint64(notes[len(notes)-1].EventCreatedAt)
		p.Cursor = minTS

		partialPage := len(notes) < perPage

		// GetNotifications displays newest first; "next" goes to older (lower timestamps).
		if !partialPage || state == stateName[StatePrev] {
			var count int64
			st.session().Model(&Note{}).
				Joins("JOIN notifications ON (notifications.note_id = notes.id)").
				Where("notes.event_created_at < ?", minTS).
				Limit(1).Count(&count)
			p.HasNext = count > 0
		}

		if !partialPage || state != stateName[StatePrev] {
			var count int64
			st.session().Model(&Note{}).
				Joins("JOIN notifications ON (notifications.note_id = notes.id)").
				Where("notes.event_created_at > ?", maxTS).
				Limit(1).Count(&count)
			p.HasPrev = count > 0
		}
	}

	var rootTags []string
	for _, row := range notes {
		// var etags []string
		var ev *nostr.Event
		if err := json.Unmarshal(row.Raw, &ev); err != nil || ev == nil {
			slog.Warn(logger.GetCallerInfo(1)+" skipping notification with invalid raw event", "error", err)
			continue
		}
		_, _, _, _, tree, _ := tag.ProcessTags(ev, st.Pubkey)

		rootTags = append(rootTags, tree.RootTag)
	}
	var rows []NotesAndProfiles
	err := st.session().Model(&NotesAndProfiles{}).Where("event_id IN (?)", rootTags).Find(&rows).Error
	if err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		return nil, nil
	}

	sort.Slice(rows, func(i, j int) bool {
		return rows[i].EventCreatedAt.Time().Unix() > rows[j].EventCreatedAt.Time().Unix()
	})

	eventMap, keys, _, err := st.procesEventRows(&rows)
	if err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		return &[]Event{}, err
	}

	if err := st.getChildren(ctx, eventMap); err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		return &[]Event{}, err
	}

	events := make([]Event, 0)
	// Make sure the order stays the same
	for _, k := range keys {
		events = append(events, eventMap[k])
	}

	return &events, nil
}

func (st *Storage) procesEventRows(rows *[]NotesAndProfiles) (map[string]Event, []string, map[uint64]string, error) {
	eventMap := make(map[string]Event)
	var keys []string
	seenMap := make(map[uint64]string)

	for _, item := range *rows {
		var note Event
		note.Event = &nostr.Event{}
		note.Profile = Profile{}
		note.Event.ID = item.EventID
		if _, ok := eventMap[note.Event.ID]; ok {
			continue
		}
		note.Event.Content = item.Content
		note.Event.Kind = item.Kind
		note.Event.PubKey = item.Pubkey
		note.Profile.Pubkey = item.Pubkey
		note.Event.Tags = item.TagsFull
		note.Event.Sig = item.Sig
		note.Event.CreatedAt = item.EventCreatedAt

		note.RootID = note.Event.ID
		note.Tree = 1

		if item.ProfileUUID.String() != "" {
			note.Profile.UID = item.ProfileUUID
		}

		if item.Name.Valid {
			note.Profile.Name = item.Name
		} else {
			note.Profile.Name.String = item.Pubkey
		}
		if item.About.Valid {
			note.Profile.About = item.About
		}
		if item.Picture.Valid {
			note.Profile.Picture = item.Picture
		}
		if item.Website.Valid {
			note.Profile.Website = item.Website
		}
		if item.Nip05.Valid {
			note.Profile.Nip05 = item.Nip05
		}
		if item.Lud16.Valid {
			note.Profile.Lud16 = item.Lud16
		}
		if item.DisplayName.Valid {
			note.Profile.DisplayName = item.DisplayName
		}

		note.Profile.Followed = item.Followed
		note.Bookmark = item.Bookmarked
		// nostr.Event = json.Unmarshal()
		note.Content = st.parseReferences(&note)

		seenMap[item.ID] = note.Event.ID
		note.Children = make(map[string]*Event, 0)
		eventMap[note.Event.ID] = note
		keys = append(keys, note.Event.ID) // Make sure the order stays the same @see https://go.dev/blog/maps
	}
	return eventMap, keys, seenMap, nil
}

func (st *Storage) parseReferences(note *Event) string {
	refs := sdk.ParseReferences(note.Event)
	note.Refs = Refs{}
	note.Refs.Profile = make(map[string]*Profile, 0)
	note.Refs.Event = make(map[string]*nostr.Event, 0)

	content := note.Event.Content
	for _, ref := range refs {
		if ref.Profile != nil {
			pubkey := ref.Profile.PublicKey
			if len(pubkey) == 64 {
				if profile, err := st.FindProfile(context.TODO(), pubkey); err == nil && profile.Name.String != "" {
					// content = event.Content[:ref.Start] + "[~" + profile.Name + "~]" + event.Content[ref.End:]
					content = strings.ReplaceAll(content, ref.Text, "[~["+profile.Pubkey+"]~]")
					note.Refs.Profile[profile.Pubkey] = &Profile{
						Name:        profile.Name,
						About:       profile.About,
						Picture:     profile.Picture,
						Website:     profile.Website,
						Nip05:       profile.Nip05,
						Lud16:       profile.Lud16,
						DisplayName: profile.DisplayName,
						Pubkey:      profile.Pubkey,
						Blocked:     false,
						Followed:    false,
					}

				}
			}
		}
		if ref.Event != nil {
			if len(ref.Event.ID) == 64 {
				refEv, err := st.FindRawEvent(context.Background(), ref.Event.ID)
				if err == nil && refEv != nil {
					content = strings.ReplaceAll(content, ref.Text, "[~~["+refEv.Event.ID+"]~~]")
					note.Refs.Event[refEv.Event.ID] = refEv.Event

					// content = event.Content[:ref.Start] + "[~" + refEv.Content[0:end] + "~]" + event.Content[ref.End:]
				}
				if refEv == nil || errors.Is(err, sql.ErrNoRows) {
					content = strings.ReplaceAll(content, ref.Text, "[~~["+ref.Text[0:40]+"....]~~]")
					// content = event.Content[:ref.Start] + "[~" + ref.Text[0:40] + "....~]" + event.Content[ref.End:]
				}
			}
		}
	}
	return content
}

// getChildren loads the replies of the notes in eventMap, with their authors'
// profiles, and adds them to the Children of those notes. It returns the first
// query or scan error.
func (st *Storage) getChildren(ctx context.Context, eventMap map[string]Event) error {
	/**
	 * Get all child notes
	 */

	tx := st.GormDB.WithContext(ctx).Table("notes").
		Select(`trees.root_event_id, trees.reply_event_id, notes.id, notes.event_id, notes.pubkey, notes.kind, notes.event_created_at,
		notes.content, notes.tags_full::json, notes.sig, notes.etags, notes.ptags,
		profiles.name, profiles.about , profiles.picture,
		profiles.website, profiles.nip05, profiles.lud16, profiles.display_name,
		CASE WHEN length(follows.pubkey) > 0 THEN TRUE ELSE FALSE END followed,
		CASE WHEN length(bookmarks.event_id) > 0 THEN TRUE ELSE FALSE END bookmarked`).
		Joins("JOIN trees ON (trees.event_id = notes.event_id)").
		Joins("LEFT JOIN profiles ON (profiles.pubkey = notes.pubkey)").
		Joins("LEFT JOIN blocks ON (blocks.pubkey = notes.pubkey)").
		// Joins("LEFT JOIN seens on (seens.event_id = notes.event_id)").
		Joins("LEFT JOIN follows ON (follows.pubkey = notes.pubkey)").
		Joins("LEFT JOIN bookmarks ON (bookmarks.event_id = notes.event_id)").
		Where("notes.kind = 1").
		Where("blocks.pubkey IS NULL").
		// Where("seens.event_id IS NULL").
		Where("notes.garbage = false")

	eventIDs := make([]string, 0, len(eventMap))
	for k := range eventMap {
		eventIDs = append(eventIDs, k)
	}

	if len(eventIDs) < 1 {
		return nil
	}

	tx = tx.Where("trees.root_event_id IN ?", eventIDs)

	treeRows, err := tx.Rows()
	if err != nil {
		return err
	}
	defer func() {
		if err := treeRows.Close(); err != nil {
			log.Println(err)
		}
	}()
	for treeRows.Next() {
		var childEvent Event
		var id int
		var rootEventID string
		var replyEventID sql.NullString
		var name NullString
		var about NullString
		var picture NullString

		var website NullString
		var nip05 NullString
		var lud16 NullString
		var displayname NullString
		var followed bool
		var bookmarked bool
		childEvent.Event = &nostr.Event{}

		if err := treeRows.Scan(&rootEventID, &replyEventID, &id,
			&childEvent.Event.ID, &childEvent.Event.PubKey, &childEvent.Event.Kind, &childEvent.Event.CreatedAt, &childEvent.Event.Content, &childEvent.Event.Tags, &childEvent.Event.Sig,
			pq.Array(&childEvent.Etags), pq.Array(&childEvent.Ptags), &name, &about, &picture,
			&website, &nip05, &lud16, &displayname, &followed, &bookmarked); err != nil {
			return err
		}

		childEvent.Tree = 2
		childEvent.RootID = rootEventID
		childEvent.Profile = Profile{}
		childEvent.Profile.Pubkey = childEvent.Event.PubKey
		if name.Valid {
			childEvent.Profile.Name = name
		} else {
			childEvent.Profile.Name.String = childEvent.Event.PubKey
		}
		if about.Valid {
			childEvent.Profile.About = about
		}
		if picture.Valid {
			childEvent.Profile.Picture = picture
		}

		if website.Valid {
			childEvent.Profile.Website = website
		}
		if nip05.Valid {
			childEvent.Profile.Nip05 = nip05
		}
		if lud16.Valid {
			childEvent.Profile.Lud16 = lud16
		}
		if displayname.Valid {
			childEvent.Profile.DisplayName = displayname
		}

		childEvent.Profile.Followed = followed

		childEvent.Bookmark = bookmarked

		/*
			if childEvent.Event.PubKey == "39fa74ddf269649ce45d40b9de4ae8a8f94e7713d74d18901f1f24906c97e3e4" {
				log.Fatal("Pubkey: ", childEvent.Event.PubKey, childEvent.Profile.Name)
			}
		*/
		childEvent.Content = st.parseReferences(&childEvent)

		if item, ok := eventMap[rootEventID]; ok {
			if replyEventID.Valid {
				if replyEventID.String == "" {
					childEvent.Tree = 1
					childEvent.Children = make(map[string]*Event, 0)
					item.Children[childEvent.Event.ID] = &childEvent
					// eventMap[root_event_id] = item
				}
				if replyEventID.String != "" {
					// fmt.Println("Child [", childEvent.Event.ID, "] :: replied to ["+reply_event_id.String+"] "+childEvent.Event.Content)
					walk(&item, childEvent, replyEventID.String, 1)
				}
			}
		}
	}
	return treeRows.Err()
}

func walk(parent *Event, payload Event, replyEventID string, level int64) bool {
	if level > 8 {
		return false
	}

	if parent.Event.ID == replyEventID {
		// fmt.Println("Found parent:: [", parent.Event.ID, "] :: ", parent.Event.Content)
		payload.Tree = level
		if parent.Children == nil {
			parent.Children = make(map[string]*Event, 0)
		}
		parent.Children[payload.Event.ID] = &payload
		return true
	}

	if len(parent.Children) > 0 {
		for _, Node := range parent.Children {
			if ok := walk(Node, payload, replyEventID, level+1); ok {
				return true
			}
		}
	}
	return false
}

// GetInbox returns up to 100 root notes of threads in which pubkey replied,
// newest first, each with its replies. The context and p arguments are not
// used. An error in the inbox query is logged; an error loading the replies
// is returned.
func (st *Storage) GetInbox(ctx context.Context, _ string, _ *Pagination, pubkey string) (*[]Event, error) {
	qry := `
	SELECT
        np.*
        FROM
        notes_and_profiles np
        JOIN
        (
			SELECT
        	DISTINCT e1.event_id
        	FROM
        	notes e1
        	JOIN (
		        SELECT t.root_event_id, t.event_id, t.reply_event_id FROM trees t, notes e2
       		 	WHERE e2.pubkey = $1
        		AND e2.event_id = t.event_id
			) t0 ON e1.event_id = t0.root_event_id
        ) tbl
        ON
        (tbl.event_id = np.event_id)
        ORDER BY np.event_created_at DESC`

	var rows []NotesAndProfiles
	// rows, err := tx.Query(ctx, qry, pubkey)
	err := st.session().WithContext(ctx).Raw(qry, pubkey).Limit(100).Find(&rows).Error
	if err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err)
	}

	eventMap, keys, _, _ := st.procesEventRows(&rows)

	if err := st.getChildren(ctx, eventMap); err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
		return &[]Event{}, err
	}
	events := make([]Event, 0)
	// Make sure the order stays the same
	for _, k := range keys {
		events = append(events, eventMap[k])
	}

	return &events, nil
}

// FindEvent returns the note with event id id, with its author's profile and
// its replies. When no note is found the returned Event has an empty id.
func (st *Storage) FindEvent(ctx context.Context, id string) (Event, error) {
	qry := `SELECT e.event_id, e.pubkey, e.kind, e.event_created_at, e.content, e.tags_full::json, e.sig, e.etags, e.ptags,
	u.name, u.about , u.picture, u.website, u.nip05, u.lud16, u.display_name
	FROM notes e LEFT JOIN profiles u ON (u.pubkey = e.pubkey )
	LEFT JOIN blocks b on (b.pubkey = e.pubkey)
	WHERE e.event_id = $1`
	// qry = qry + "'" + id + "'"
	log.Println("Query:: ", qry)

	var event Event
	var name sql.NullString
	var about sql.NullString
	var picture sql.NullString

	var website sql.NullString
	var nip05 sql.NullString
	var lud16 sql.NullString
	var displayname sql.NullString
	event.Event = &nostr.Event{}

	row := st.GormDB.WithContext(ctx).Raw(qry, id).Row()
	err := row.Scan(&event.Event.ID, &event.Event.PubKey, &event.Event.Kind, &event.Event.CreatedAt, &event.Event.Content, &event.Event.Tags, &event.Event.Sig,
		pq.Array(&event.Etags), pq.Array(&event.Ptags), &name, &about, &picture, &website, &nip05, &lud16, &displayname)
	switch {
	case err == nil:
		// found
	case errors.Is(err, sql.ErrNoRows):
		log.Printf("FindEvent() -> Query:: 404 no event with id %s\n", id)
	default:
		log.Printf("FindEvent() -> Query:: 502 query error: %v\n", err)
	}
	event.Tree = 1
	event.RootID = event.Event.ID
	event.Children = make(map[string]*Event, 0)

	treeQry := `SELECT t.root_event_id, t.reply_event_id,
	e.id, e.event_id, e.pubkey, e.kind, e.event_created_at, e.content,e.tags_full::json,e.sig,
	e.etags, e.ptags , u.name, u.about , u.picture,
	u.website, u.nip05, u.lud16, u.display_name,
	CASE WHEN length(f.pubkey) > 0 THEN TRUE ELSE FALSE end followed,
	CASE WHEN length(bm.event_id) > 0 THEN TRUE ELSE FALSE end bookmarked
	FROM trees t, notes e
	LEFT JOIN profiles u ON (u.pubkey = e.pubkey )
	LEFT JOIN blocks b on (b.pubkey = e.pubkey)
	LEFT JOIN follows f ON (f.pubkey = e.pubkey)
	LEFT JOIN bookmarks bm ON (bm.note_id = e.id)
	WHERE root_event_id IN ($1)
	AND e.event_id = t.event_id
	AND e.kind = 1 AND b.pubkey IS NULL AND e.garbage = false;`

	var treeRows *sql.Rows
	treeRows, err = st.GormDB.WithContext(ctx).Raw(treeQry, event.Event.ID).Rows()
	if err != nil {
		log.Println("FindEvent() -> Query:: ", err)
		return event, err
	}
	for treeRows.Next() {
		var childEvent Event
		var id int
		var rootEventID string
		var replyEventID sql.NullString
		var name sql.NullString
		var about sql.NullString
		var picture sql.NullString

		var website sql.NullString
		var nip05 sql.NullString
		var lud16 sql.NullString
		var displayname sql.NullString
		var followed bool
		var bookmarked bool

		childEvent.Event = &nostr.Event{}

		if err := treeRows.Scan(&rootEventID, &replyEventID, &id,
			&childEvent.Event.ID, &childEvent.Event.PubKey, &childEvent.Event.Kind, &childEvent.Event.CreatedAt, &childEvent.Event.Content, &childEvent.Event.Tags, &childEvent.Event.Sig,
			pq.Array(&childEvent.Etags), pq.Array(&childEvent.Ptags), &name, &about, &picture,
			&website, &nip05, &lud16, &displayname, &followed, &bookmarked); err != nil {
			log.Println("FindEvent() -> Query:: ", err.Error())
			panic(err)
		}

		childEvent.RootID = event.Event.ID
		childEvent.Tree = 2
		childEvent.Children = make(map[string]*Event, 0)

		if name.Valid {
			childEvent.Profile.Name.String = name.String
		} else {
			childEvent.Profile.Name.String = event.Event.PubKey
		}
		if about.Valid {
			childEvent.Profile.About.String = about.String
		}
		if picture.Valid {
			childEvent.Profile.Picture.String = picture.String
		}

		if website.Valid {
			childEvent.Profile.Website.String = website.String
		}
		if nip05.Valid {
			childEvent.Profile.Nip05.String = nip05.String
		}
		if lud16.Valid {
			childEvent.Profile.Lud16.String = lud16.String
		}
		if displayname.Valid {
			childEvent.Profile.DisplayName.String = displayname.String
		}

		childEvent.Profile.Followed = followed
		childEvent.Bookmark = bookmarked
		event.Children[childEvent.Event.ID] = &childEvent
	}

	return event, err
}

// FindRawEvent returns the stored note with event id id as a nostr event,
// without profile or replies. It returns sql.ErrNoRows when there is no such
// note.
func (st *Storage) FindRawEvent(ctx context.Context, id string) (*Event, error) {
	qry := `SELECT e.event_id, e.pubkey, e.kind, e.event_created_at, e.content, e.sig, e.tags_full::json
	FROM notes e
	WHERE e.event_id = $1`

	event := Event{}
	event.Event = &nostr.Event{}
	// ev := event.Event{}
	row := st.GormDB.WithContext(ctx).Raw(qry, id).Row()

	err := row.Scan(&event.Event.ID, &event.Event.PubKey, &event.Event.Kind, &event.Event.CreatedAt,
		&event.Event.Content, &event.Event.Sig, &event.Event.Tags)

	return &event, err
}

// CheckProfiles returns the pubkeys whose profile was not stored after
// epochtime (a Unix time), so their profiles can be fetched again. The order
// of the result is random.
func (st *Storage) CheckProfiles(ctx context.Context, pubkeys []string, epochtime int64) ([]string, error) {
	var found []string
	err := st.GormDB.WithContext(ctx).
		Model(&Profile{}).
		Where("EXTRACT(EPOCH FROM created_at) > ? AND pubkey IN ?", epochtime, pubkeys).
		Pluck("pubkey", &found).Error
	if err != nil {
		log.Println("CheckProfile() -> Query:: ", err)
		return []string{}, err
	}

	pubkeysMap := make(map[string]string)
	for _, pk := range pubkeys { // Put all pubkeys in a map
		pubkeysMap[pk] = pk
	}
	for _, pubkey := range found {
		delete(pubkeysMap, pubkey) // Ignore all pubkeys from the result
	}

	pubkeysFinal := make([]string, 0) // Create empty []string, i think you can also use []string{}
	for _, pk := range pubkeysMap {
		pubkeysFinal = append(pubkeysFinal, pk) // Transform it back to a []string
	}

	return pubkeysFinal, nil
}

// CreateBlock puts pubkey on the block list and marks its profile as blocked,
// so its notes are hidden. Errors are printed; it always returns nil.
func (st *Storage) CreateBlock(ctx context.Context, pubkey string) error {
	blockPubkey := Block{Pubkey: pubkey}
	// st.GormDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&blockPubkey)

	if err := st.GormDB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&blockPubkey).Error; err != nil {
		fmt.Println(err)
	}

	st.GormDB.WithContext(ctx).Model(&Profile{}).Where("pubkey = ?", pubkey).Update("blocked", true)

	return nil
}

// CreateFollow puts pubkey on the follow list and marks its profile as
// followed. Errors are logged; it always returns nil.
func (st *Storage) CreateFollow(ctx context.Context, pubkey string) error {
	followPubkey := Follow{Pubkey: pubkey}
	if tx := st.GormDB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&followPubkey); tx.Error != nil {
		log.Println("CreateFollow() -> Create follow: ", tx.Error.Error())
	}
	st.GormDB.Model(&Profile{}).Where("pubkey = ?", pubkey).Update("followed", true)
	return nil
}

// RemoveFollow takes pubkey off the follow list and marks its profile as not
// followed. Errors are logged; it always returns nil.
func (st *Storage) RemoveFollow(ctx context.Context, pubkey string) error {
	if tx := st.GormDB.WithContext(ctx).Where("pubkey = ?", pubkey).Delete(&Follow{}); tx.Error != nil {
		log.Println("RemoveFollow() -> Remove follow: ", tx.Error.Error())
	}
	st.GormDB.Model(&Profile{}).Where("pubkey = ?", pubkey).Update("followed", false)
	return nil
}

// GetFollowedProfiles returns the profiles of all followed pubkeys. Query
// errors are ignored.
func (st *Storage) GetFollowedProfiles(ctx context.Context) []Profile {
	var profiles []Profile
	st.GormDB.
		WithContext(ctx).
		Debug().
		Model(&Profile{}).
		Joins("JOIN follows ON (follows.pubkey = profiles.pubkey)").
		Scan(&profiles)

	return profiles
}

// CreateBookMark bookmarks the note with event id eventID. An existing
// bookmark is left as it is. It returns the error when storing fails.
func (st *Storage) CreateBookMark(ctx context.Context, eventID string) error {
	var note Note
	st.GormDB.WithContext(ctx).Where("event_id = ?", eventID).Find(&note)

	bookmark := Bookmark{EventID: eventID, NoteID: &note.ID}
	err := st.GormDB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&bookmark).Error
	if err != nil {
		log.Println("CreateBookMark() -> Query:: ", err)
		return err
	}

	return nil
}

// RemoveBookMark removes the bookmark of the note with event id eventID. It
// returns the error when deleting fails.
func (st *Storage) RemoveBookMark(ctx context.Context, eventID string) error {
	err := st.GormDB.WithContext(ctx).Where("event_id = ?", eventID).Delete(&Bookmark{}).Error
	if err != nil {
		log.Println("RemoveBookMark() -> Query:: ", err)
		return err
	}

	return nil
}

// CreateRelay stores relay; a relay with the same URL is left as it is. It
// returns the error when storing fails.
func (st *Storage) CreateRelay(ctx context.Context, relay *Relay) error {
	tx := st.GormDB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&relay)

	log.Println(relay)
	err := tx.Error
	if err != nil {
		log.Println("CreateRelay() -> Query:: ", err)
		return err
	}
	return nil
}

// RemoveRelay deletes the relay with url. It returns the error when deleting
// fails.
func (st *Storage) RemoveRelay(ctx context.Context, url string) error {
	err := st.GormDB.WithContext(ctx).Where("url = ?", url).Delete(&Relay{}).Error
	if err != nil {
		log.Println("RemoveRelay() -> Query:: ", err)
		return err
	}

	return nil
}

// GetRelays returns all stored relays. Query errors are ignored.
func (st *Storage) GetRelays(ctx context.Context) []Relay {
	var relays []Relay
	st.GormDB.WithContext(ctx).Model(&Relay{}).Scan(&relays)

	return relays
}

// GetLastTimeStamp returns the newest event_created_at of all stored notes, or
// 0 when there are none.
func (st *Storage) GetLastTimeStamp(ctx context.Context) int64 {
	var createdAt int64
	st.GormDB.WithContext(ctx).Raw("SELECT MAX(event_created_at) as MaxCreated FROM notes").Scan(&createdAt)

	return createdAt
}

// FindProfile returns the profile of pubkey, or an empty Profile when there is
// none. It returns the error when the query fails.
func (st *Storage) FindProfile(ctx context.Context, pubkey string) (Profile, error) {
	var profile Profile
	err := st.session().WithContext(ctx).Model(&Profile{}).Where("pubkey = ?", pubkey).Find(&profile).Error
	if err != nil {
		slog.Error(fmt.Sprintf("FindProfile() -> Query error for pubkey %s", pubkey), "error", err.Error())
	}

	return profile, err
}

// SearchProfiles returns the profiles whose pubkey equals searchStr or whose
// name contains it, ignoring case. It returns the error when the query fails.
func (st *Storage) SearchProfiles(ctx context.Context, searchStr string) (*[]Profile, error) {
	var profile []Profile
	err := st.GormDB.WithContext(ctx).Model(&Profile{}).Where("pubkey = $1 OR LOWER(name) LIKE LOWER($2)", searchStr, "%"+searchStr+"%").Find(&profile).Error
	if err != nil {
		slog.Error(fmt.Sprintf("SearchProfiles() -> Query error for %s", searchStr), "error", err.Error())
	}

	return &profile, err
}
