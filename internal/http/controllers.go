package http

import (
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"amavis442/nostr-reader/internal/db"
	domain "amavis442/nostr-reader/internal/domain"
	"amavis442/nostr-reader/internal/logger"
	wrapper "amavis442/nostr-reader/internal/nostr"

	"github.com/go-chi/render"
	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip19"
)

// Controller holds what the HTTP handlers need: the user's pubkey, the
// storage, the nostr wrapper and the maximum age of notes to store.
type Controller struct {
	Pubkey     string
	Db         *db.Storage
	Nostr      *wrapper.Wrapper
	MaxNoteAge *domain.MaxNoteAge
}

// Pubkey is a request body that names a pubkey, for blocking and following.
type Pubkey struct {
	Pubkey string `json:"pubkey"`
}

// BookMark is a request body that names the note to bookmark or unbookmark.
type BookMark struct {
	EventID string `json:"event_id"`
}

// Msg is a request body with a note to publish; EventID is set when it is a
// reply to that event.
type Msg struct {
	Msg     string `json:"msg"`
	EventID string `json:"event_id"` // If it is a reply
}

// URL is a request body that names a URL to preview.
type URL struct {
	URL string `json:"url"`
}

/**
 * Not all events are processed at once and we do not want to miss out on events, so put them in a queque and use FIFO to process.
 */
// var EventsQueue = make([]nostr.Event, 0)

// var ptagsQueue = make([]string, 0)
var syncHash string

// PageRequest is the paging request of the client, read from the query
// parameters.
type PageRequest struct {
	Cursor    uint64 `json:"cursor"`
	Direction string `json:"direction"`
	PerPage   uint   `json:"per_page"`
	Since     uint   `json:"since"`
	Renew     bool   `json:"renew"`
	Context   string `json:"context"`
}

// Response godoc
// @Description  Standard response to return to client
type Response struct {
	Status  string      `json:"status"`
	Message string      `json:"message"`
	Data    interface{} `json:"data"`
	Context string      `json:"context"`
}

// ResponseEventData godoc
// @Description  Paginated response to return to client
type ResponseEventData struct {
	Paging *db.Pagination `json:"paging"`
	Events *[]db.Event    `json:"events"`
}

func (c *Controller) parseURLParams(r *http.Request) PageRequest {
	var err error
	var p PageRequest
	cursor := r.URL.Query().Get("cursor")
	p.Cursor, _ = strconv.ParseUint(cursor, 10, 64)

	direction := r.URL.Query().Get("direction")
	p.Direction = direction

	perPage := r.URL.Query().Get("per_page")
	perpage, _ := strconv.ParseUint(perPage, 10, 64)
	p.PerPage = uint(perpage)

	renew := r.URL.Query().Get("renew")
	p.Renew, err = strconv.ParseBool(renew)
	if err != nil {
		p.Renew = false
	}

	p.Context = r.URL.Query().Get("context")

	since := r.URL.Query().Get("since")
	sinceI, _ := strconv.ParseUint(since, 10, 64)
	p.Since = uint(sinceI)

	return p
}

// GetNotes returns a handler that writes one page of notes as a JSON Response
// with ResponseEventData. The context query parameter picks the feed: follow
// (default), global or bookmark; refresh and refresh.global are the follow and
// global feeds. Status is "empty" when the page has no notes.
//
// @Summary      Retrieve stored Notes
// @Description  get Notes
// @Tags         notes
// @Accept       json
// @Produce      json
// @Param		cursor		query	int		false	"Unix timestamp cursor (event_created_at); 0 loads the latest page"
// @Param		direction	query	string	false	"Pagination direction" Enums(next,prev)
// @Param		per_page	query	int		false	"Results per page" Default(10)
// @Param		renew		query	bool	false	"Force refresh ignoring cache" Default(false)
// @Param		since		query	int		false	"Since timestamp"
// @Param		context		query	string	false	"Feed context" Enums(follow,bookmark,refresh,global)
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getnotes [get]
func (c *Controller) GetNotes() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		p := c.parseURLParams(r)

		var options db.Options
		switch p.Context {
		case "refresh":
			options = db.Options{Follow: true, BookMark: false, Renew: p.Renew}
		case "refresh.global":
			options = db.Options{Follow: false, BookMark: false, Renew: p.Renew}
		case "follow":
			options = db.Options{Follow: true, BookMark: false, Renew: p.Renew}
		case "bookmark":
			options = db.Options{Follow: false, BookMark: true, Renew: p.Renew}
		case "global":
			options = db.Options{Follow: false, BookMark: false, Renew: p.Renew}
		default:
			options = db.Options{Follow: true, BookMark: false, Renew: p.Renew}
		}

		c.renderNotes(ctx, w, r, p, p.Context, options)
	}
}

// GetBookMarked returns a handler that writes one page of bookmarked notes as
// JSON, in the same response format as GetNotes. The context query parameter
// is ignored, so the client's "refresh" context still yields the bookmark feed.
//
// @Summary      Retrieve bookmarked notes
// @Description  Returns one page of bookmarked notes. The context parameter is ignored: this endpoint always returns the bookmark feed.
// @Tags         bookmark
// @Accept       json
// @Produce      json
// @Param		cursor		query	int		false	"Unix timestamp cursor (event_created_at); 0 loads the latest page"
// @Param		direction	query	string	false	"Pagination direction" Enums(next,prev)
// @Param		per_page	query	int		false	"Results per page" Default(10)
// @Param		renew		query	bool	false	"Force refresh ignoring cache" Default(false)
// @Param		since		query	int		false	"Since timestamp"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getbookmarked [get]
func (c *Controller) GetBookMarked() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		p := c.parseURLParams(r)
		options := db.Options{Follow: false, BookMark: true, Renew: p.Renew}

		c.renderNotes(ctx, w, r, p, "bookmark", options)
	}
}

// renderNotes loads one page of notes that match options and writes it to w
// as a JSON Response. Status is "ok" when notes were found, "empty" when the
// page has no notes (paging then echoes the request) and "failed" on a
// database error.
func (c *Controller) renderNotes(ctx context.Context, w http.ResponseWriter, r *http.Request, p PageRequest, feedContext string, options db.Options) {
	pagination := db.Pagination{}
	pagination.SetCursor(p.Cursor)
	pagination.SetDirection(p.Direction)
	pagination.SetPerPage(p.PerPage)
	pagination.SetSince(p.Since)

	events, err := c.Db.GetNotes(ctx, feedContext, &pagination, options)
	if err != nil {
		slog.Error(logger.GetCallerInfo(1), "error", err.Error())
	}

	data := &ResponseEventData{Paging: &pagination, Events: events}
	response := &Response{}

	response.Status = "ok"
	response.Message = "Data ok"
	if len(*data.Events) == 0 {
		response.Status = "empty"
		response.Message = "No results"
		pagination.SetCursor(p.Cursor)
		pagination.SetDirection(p.Direction)
		pagination.SetPerPage(p.PerPage)
		pagination.SetSince(p.Since)
		data.Paging = &pagination
		data.Events = events
	}

	if err != nil {
		response.Status = "failed"
		response.Message = err.Error()
	}
	response.Data = data
	render.JSON(w, r, response)
}

// GetInbox returns a handler that writes one page of notes from threads the
// user (Controller.Pubkey) took part in, as a JSON Response with
// ResponseEventData.
//
// @Summary      Retrieve inbox notes
// @Description  Returns notes from threads the authenticated user has participated in
// @Tags         notes
// @Accept       json
// @Produce      json
// @Param		cursor		query	int		false	"Unix timestamp cursor (event_created_at); 0 loads the latest page"
// @Param		direction	query	string	false	"Pagination direction" Enums(next,prev)
// @Param		per_page	query	int		false	"Results per page" Default(10)
// @Param		since		query	int		false	"Since timestamp"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getinbox [get]
func (c *Controller) GetInbox() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		p := c.parseURLParams(r)

		pagination := db.Pagination{}
		pagination.SetCursor(p.Cursor)
		pagination.SetDirection(p.Direction)
		pagination.SetPerPage(p.PerPage)
		pagination.SetSince(p.Since)

		events, err := c.Db.GetInbox(ctx, p.Context, &pagination, c.Pubkey)

		data := &ResponseEventData{Paging: &pagination, Events: events}
		response := &Response{}
		response.Status = "ok"
		response.Message = "Pagination results"
		if err != nil {
			response.Status = "failed"
			response.Message = err.Error()
		}
		response.Data = data
		render.JSON(w, r, response)
	}
}

// GetNotifications returns a handler that writes one page of notes that
// mention or reply to the user, as a JSON Response with ResponseEventData.
//
// @Summary      Retrieve notifications
// @Description  Returns notes that mention or reply to the authenticated user
// @Tags         notes
// @Accept       json
// @Produce      json
// @Param		cursor		query	int		false	"Unix timestamp cursor (event_created_at); 0 loads the latest page"
// @Param		direction	query	string	false	"Pagination direction" Enums(next,prev)
// @Param		per_page	query	int		false	"Results per page" Default(10)
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getnotifications [get]
func (c *Controller) GetNotifications() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		p := c.parseURLParams(r)

		pagination := db.Pagination{}
		pagination.SetCursor(p.Cursor)
		pagination.SetDirection(p.Direction)
		pagination.SetPerPage(p.PerPage)
		pagination.SetSince(p.Since)

		events, err := c.Db.GetNotifications(ctx, &pagination)

		data := &ResponseEventData{Paging: &pagination, Events: events}
		response := &Response{}
		response.Status = "ok"
		response.Message = "Pagination results"
		if err != nil {
			response.Status = "failed"
			response.Message = err.Error()
		}
		response.Data = data
		render.JSON(w, r, response)
	}
}

// StartSync returns a handler that fetches new events from the relays since
// the newest stored note, saves them and refreshes the profiles of their
// authors. It answers with a Response whose Message is the sync hash (the Unix
// time of the sync); Status is "error" when saving events or profiles fails.
// When the newest stored note is less than a minute old, no new events are
// requested.
//
// @Summary      Sync notes from the relays
// @Description  Fetches new events from the relays since the newest stored note and saves them, then refreshes the profiles of their authors. Message holds the sync hash (Unix time of the sync).
// @Tags         notes
// @Accept       json
// @Produce      json
// @Success      200  {object}  Response
// @Failure      500  {string}  string    "error"
// @Router       /api/sync [get]
func (c *Controller) StartSync() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		response := &Response{}
		response.Status = "ok"
		syncHash = strconv.FormatInt(time.Now().Unix(), 10)
		response.Message = syncHash

		// EventsQueue = EventsQueue[:0]
		createdAt := c.Db.GetLastTimeStamp(ctx)

		filter := c.Nostr.GetEventData(createdAt, true)
		evs := c.Nostr.GetEvents(ctx, filter)
		pubkeys, _, err := c.Db.SaveEvents(ctx, evs, c.MaxNoteAge.Days)
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		// Todo build check for ttl so user data is not refreshed every time.
		tresholdTime := time.Now().Unix() - 60*60*24

		pubkeys, _ = c.Db.CheckProfiles(ctx, pubkeys, tresholdTime)
		// Last but not least, try to get the user metadata and persist it.
		profileEvents := c.Nostr.UpdateProfiles(ctx, pubkeys)
		err = c.Db.SaveProfiles(ctx, profileEvents)
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// SyncNote returns a handler that asks the relays for one event that refers to
// the event id in the JSON body, stores what it gets and writes the stored
// event with that id. Message holds the sync hash. The handler is not routed.
func (c *Controller) SyncNote() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		type Request struct {
			ID string
		}
		var j Request
		err := json.NewDecoder(r.Body).Decode(&j)
		if err != nil {
			panic(err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		log.Println("Sync event with Id: ", j.ID)
		tagMap := make(nostr.TagMap, 0)
		tagMap["e"] = []string{j.ID}
		filter := nostr.Filter{
			Tags:  tagMap,
			Limit: 1,
		}

		evs := c.Nostr.GetEvents(ctx, filter)

		if _, _, err := c.Db.SaveEvents(ctx, evs, c.MaxNoteAge.Days); err != nil {
			slog.Warn(logger.GetCallerInfo(1)+" cannot save synced events", "error", err.Error())
		}
		ev, _ := c.Db.FindEvent(ctx, j.ID)

		log.Println("Need to get it", j.ID, filter)

		syncHash = strconv.FormatInt(time.Now().Unix(), 10)

		response := &Response{}
		response.Status = "ok"
		response.Message = syncHash
		response.Data = ev
		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// BlockUser returns a handler that puts the pubkey from the JSON body on the
// block list. Status is "error" when storing the block fails; an invalid body
// makes the handler panic.
//
// @Summary      Block an annoying user
// @Description  Block user
// @Tags         user
// @Accept       json
// @Produce      json
// @Param        Body body Pubkey true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/blockuser [post]
func (c *Controller) BlockUser() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var user Pubkey
		err := json.NewDecoder(r.Body).Decode(&user)
		if err != nil {
			log.Println(err)
			panic(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Blocked pubkey: " + user.Pubkey
		response.Data = user.Pubkey

		if err := c.Db.CreateBlock(ctx, user.Pubkey); err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// Follow returns a handler that follows the pubkey from the JSON body, which
// may be hex or an npub. This is stored locally only; no contact list is
// published. Status is "error" when storing fails; an invalid body or npub
// makes the handler panic.
//
// @Summary      Follow a user
// @Description  Follow a user
// @Tags         user
// @Accept       json
// @Produce      json
// @Param        Body body Pubkey true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/followuser [post]
func (c *Controller) Follow() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var user Pubkey
		err := json.NewDecoder(r.Body).Decode(&user)
		if err != nil {
			log.Println(err)
			panic(err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		if strings.HasPrefix(user.Pubkey, "npub") {
			prefix, value, err := nip19.Decode(user.Pubkey)
			if err != nil {
				log.Println(prefix, value, err)
				panic(err)
			}
			user.Pubkey = value.(string)
			// log.Println(prefix, value, err)
		}

		err = c.Db.CreateFollow(ctx, user.Pubkey)
		response := &Response{}
		response.Status = "ok"
		response.Message = "Follow pubkey: " + user.Pubkey
		response.Data = user.Pubkey
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// Unfollow returns a handler that stops following the hex pubkey from the JSON
// body. Status is "error" when storing fails; an invalid body makes the
// handler panic.
//
// @Summary      Unfollow a user
// @Description  UnFollow a user
// @Tags         user
// @Accept       json
// @Produce      json
// @Param        Body body Pubkey true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/unfollowuser [post]
func (c *Controller) Unfollow() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var user Pubkey
		err := json.NewDecoder(r.Body).Decode(&user)
		if err != nil {
			log.Println(err)
			panic(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		err = c.Db.RemoveFollow(ctx, user.Pubkey)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Unfollow pubkey: " + user.Pubkey
		response.Data = user.Pubkey
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// GetFollowedProfiles returns a handler that writes the profiles of all
// followed users as a JSON Response.
//
// @Summary      Profiles of the followed users
// @Description  Profiles of the followed users
// @Tags         user
// @Accept       json
// @Produce      json
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getfollowed [get]
func (c *Controller) GetFollowedProfiles() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		profiles := c.Db.GetFollowedProfiles(ctx)

		response := &Response{}
		response.Data = profiles
		response.Status = "ok"
		response.Message = "Profiles"

		err := json.NewEncoder(w).Encode(&response)
		if err != nil {
			panic(err)
		}
	}
}

// AddBookMark returns a handler that bookmarks the note whose event id is in
// the JSON body. Status is "error" when storing fails; an invalid body makes
// the handler panic.
//
// @Summary      Bookmark a note
// @Description  Bookmark a note
// @Tags         bookmark
// @Accept       json
// @Produce      json
// @Param        Body body BookMark true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/bookmark [post]
func (c *Controller) AddBookMark() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var j BookMark
		err := json.NewDecoder(r.Body).Decode(&j)
		if err != nil {
			log.Println(err)
			panic(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		err = c.Db.CreateBookMark(ctx, j.EventID)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Bookmark"
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		response.Data = j.EventID

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// RemoveBookMark returns a handler that removes the bookmark of the note whose
// event id is in the JSON body. Status is "error" when removing fails; an
// invalid body makes the handler panic.
//
// @Summary      Remove bookmark from note
// @Description  Remove bookmark from note
// @Tags         bookmark
// @Accept       json
// @Produce      json
// @Param        Body body BookMark true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/removebookmark [post]
func (c *Controller) RemoveBookMark() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var j BookMark
		err := json.NewDecoder(r.Body).Decode(&j)
		if err != nil {
			log.Println(err)
			panic(err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		err = c.Db.RemoveBookMark(ctx, j.EventID)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Bookmark"

		response.Status = "ok"
		response.Message = "Remove bookmark"
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		response.Data = j.EventID

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// AddRelay returns a handler that stores the relay from the JSON body, then
// answers with the full relay list and hands that list to the nostr wrapper.
// Status is "error" when storing fails; an invalid body makes the handler
// panic.
//
// @Summary      Add relay
// @Description  Add relay
// @Tags         relay
// @Accept       json
// @Produce      json
// @Param        Body body db.Relay true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/addrelay [post]
func (c *Controller) AddRelay() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var j db.Relay
		err := json.NewDecoder(r.Body).Decode(&j)
		if err != nil {
			log.Println(err)
			panic(err)
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Relay added"

		err = c.Db.CreateRelay(ctx, &j)
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		relays := c.Db.GetRelays(ctx)
		response.Data = relays

		c.Nostr.UpdateRelays(relays)

		err = json.NewEncoder(w).Encode(&response)
		if err != nil {
			panic(err)
		}
	}
}

// RemoveRelay returns a handler that removes the relay with the URL from the
// JSON body, then answers with the remaining relays and hands that list to the
// nostr wrapper. Status is "error" when removing fails; an invalid body makes
// the handler panic.
//
// @Summary      Remove relay
// @Description  Remove relay
// @Tags         relay
// @Accept       json
// @Produce      json
// @Param        Body body db.Relay true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/removerelay [post]
func (c *Controller) RemoveRelay() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var j db.Relay
		err := json.NewDecoder(r.Body).Decode(&j)
		if err != nil {
			log.Println(err)
			panic(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Remove relay: " + j.URL
		err = c.Db.RemoveRelay(ctx, j.URL)
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		relays := c.Db.GetRelays(ctx)
		response.Data = relays

		c.Nostr.UpdateRelays(relays)

		err = json.NewEncoder(w).Encode(&response)
		if err != nil {
			panic(err)
		}
	}
}

// GetRelays returns a handler that writes all stored relays as a JSON
// Response.
//
// @Summary      Get relays
// @Description  Get relays
// @Tags         relay
// @Accept       json
// @Produce      json
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getrelays [get]
func (c *Controller) GetRelays() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Relays"
		relays := c.Db.GetRelays(ctx)
		response.Data = relays

		err := json.NewEncoder(w).Encode(&response)
		if err != nil {
			panic(err)
		}
	}
}

// GetNewNotesCount returns a handler that counts the notes of the feed in the
// context query parameter (the follow feed when unknown) that are newer than
// the read watermark stored for that context. Data holds the count as a
// string, "0" on error.
//
// @Summary      Get count of new notes
// @Description  Returns the number of notes newer than the stored read watermark for the given context
// @Tags         notes
// @Accept       json
// @Produce      json
// @Param		context	query	string	false	"Feed context" Enums(follow,bookmark,refresh,global)
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getnewnotescount [get]
func (c *Controller) GetNewNotesCount() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var err error
		var p PageRequest

		renew := r.URL.Query().Get("renew")
		p.Renew, _ = strconv.ParseBool(renew)

		p.Context = r.URL.Query().Get("context")

		var options db.Options
		switch p.Context {
		case "refresh":
			options = db.Options{Follow: true, BookMark: false, Renew: p.Renew}
		case "follow":
			options = db.Options{Follow: true, BookMark: false, Renew: p.Renew}
		case "bookmark":
			options = db.Options{Follow: false, BookMark: true, Renew: p.Renew}
		case "global":
			options = db.Options{Follow: false, BookMark: false, Renew: p.Renew}
		default:
			options = db.Options{Follow: true, BookMark: false, Renew: p.Renew}
		}

		response := &Response{}
		response.Status = "ok"
		response.Message = "new notes count"
		response.Context = p.Context

		count, err := c.Db.GetNewNotesCount(ctx, p.Context, options)

		response.Data = strconv.Itoa(count)

		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
			response.Data = "0"
		}

		err = json.NewEncoder(w).Encode(&response)
		if err != nil {
			panic(err)
		}
	}
}

// MarkCaughtUp returns a handler that stores the newest event_created_at of
// the feed in the context query parameter (follow when empty) as its read
// watermark.
//
// @Summary      Mark feed as caught up
// @Description  Stores the current MAX(event_created_at) for the given context as the read watermark. Call this when paginating forward yields no more notes.
// @Tags         notes
// @Accept       json
// @Produce      json
// @Param        context  query  string  false  "Feed context" Enums(follow,bookmark,global)
// @Success      200  {object}  Response
// @Failure      500  {string}  string  "error"
// @Router       /api/notes/caught-up [post]
func (c *Controller) MarkCaughtUp() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		feedContext := r.URL.Query().Get("context")
		if feedContext == "" {
			feedContext = "follow"
		}

		var options db.Options
		switch feedContext {
		case "bookmark":
			options = db.Options{Follow: false, BookMark: true}
		case "global":
			options = db.Options{Follow: false, BookMark: false}
		default:
			options = db.Options{Follow: true, BookMark: false}
		}

		response := &Response{Status: "ok", Message: "caught up", Context: feedContext}

		if err := c.Db.SetCaughtUpAt(ctx, feedContext, options); err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		render.JSON(w, r, response)
	}
}

// GetCaughtUp returns a handler that writes the read watermark of the feed in
// the context query parameter (follow when empty). Without a stored watermark
// Data is the time 24 hours ago.
//
// @Summary      Get read watermark
// @Description  Returns the event_created_at timestamp that was last stored as the read watermark for the given context.
// @Tags         notes
// @Accept       json
// @Produce      json
// @Param        context  query  string  false  "Feed context" Enums(follow,bookmark,global)
// @Success      200  {object}  Response
// @Failure      500  {string}  string  "error"
// @Router       /api/notes/caught-up [get]
func (c *Controller) GetCaughtUp() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		feedContext := r.URL.Query().Get("context")
		if feedContext == "" {
			feedContext = "follow"
		}

		at, err := c.Db.GetCaughtUpAt(ctx, feedContext)

		response := &Response{Status: "ok", Message: "caught up at", Context: feedContext, Data: at}

		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
			response.Data = 0
		}

		render.JSON(w, r, response)
	}
}

// SearchEvent returns a handler that writes the event with the id in the JSON
// body. When it is not stored yet it is fetched from the relays and stored
// first. The handler is not routed.
func (c *Controller) SearchEvent() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		type Request struct {
			ID string
		}
		var j Request
		err := json.NewDecoder(r.Body).Decode(&j)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*") // for CORS
		w.WriteHeader(http.StatusOK)

		log.Println("Searching event with Id: ", j.ID)
		ev, _ := c.Db.FindEvent(ctx, j.ID)
		if ev.Event.ID == "" {
			filter := nostr.Filter{
				IDs:   []string{j.ID},
				Limit: 1,
			}

			evs := c.Nostr.GetEvents(ctx, filter)

			if _, _, err := c.Db.SaveEvents(ctx, evs, c.MaxNoteAge.Days); err != nil {
				slog.Warn(logger.GetCallerInfo(1)+" cannot save found events", "error", err.Error())
			}

			log.Println("Need to get it", j.ID, filter)
		}
		ev, _ = c.Db.FindEvent(ctx, j.ID)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Result find for event: " + j.ID
		response.Data = ev

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// PreviewLink returns a handler that writes the URLPreview result for the
// first line of the URL in the JSON body. The fetch is given 2 seconds. An
// invalid body makes the handler panic.
// TODO: cancel this request when a new next or refresh page comes in.
func (c *Controller) PreviewLink() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var url URL
		err := json.NewDecoder(r.Body).Decode(&url)
		if err != nil {
			panic(err)
		}

		w.WriteHeader(http.StatusOK)

		t := strings.TrimSpace(url.URL)
		s := strings.Split(t, "\n")

		result, _ := URLPreview(ctx, s[0])

		err = json.NewEncoder(w).Encode(result)
		if err != nil {
			panic(err)
		}
	}
}

// Publish returns a handler that signs the message from the JSON body as a new
// note, or as a reply when event_id is set, stores it and broadcasts it to the
// relays. It answers before the broadcast finishes but returns only after both
// are done. Data holds the signed event as a JSON string; an invalid body
// makes the handler panic.
//
// @Summary      Publish a note or reply
// @Description  Publishes a new note or a reply to an existing note and broadcasts it to relays
// @Tags         publish
// @Accept       json
// @Produce      json
// @Param        Body body Msg true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/publish [post]
func (c *Controller) Publish() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()

		var msg Msg
		err := json.NewDecoder(r.Body).Decode(&msg)
		if err != nil {
			panic(err)
		}

		w.WriteHeader(http.StatusOK)

		log.Println("Msg to publish: ", msg.Msg)
		var postEv db.Event

		if msg.EventID == "" {
			postEv, err = c.Nostr.DoPost(msg.Msg)
			if err != nil {
				slog.Warn("something went wrong creating post for broadcasting", "error", err.Error())
			}
		}

		if msg.EventID != "" {
			replyEv, err := c.Db.FindRawEvent(ctx, msg.EventID)
			if err != nil {
				slog.Warn(logger.GetCallerInfo(1)+" Something went wrong", "error", err.Error())
			}
			postEv, err = c.Nostr.DoReply(msg.Msg, *replyEv)
			if err != nil {
				slog.Warn("Something went wrong creating post for broadcasting: ", "error", err.Error())
			}

		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func(wg *sync.WaitGroup, c *Controller, postEv *db.Event) {
			if _, _, err := c.Db.SaveNote(ctx, postEv); err != nil {
				slog.Warn(logger.GetCallerInfo(1), "error", err.Error())
			}
			wg.Done()
		}(&wg, c, &postEv)

		wg.Add(1)

		go func(ctx context.Context, c *Controller, postEv *db.Event) {
			success, err := c.Nostr.BroadCast(ctx, *postEv)
			if err != nil {
				slog.Warn(logger.GetCallerInfo(1)+"cannot broadcast", "error", err.Error())
			}
			if !success {
				slog.Warn(logger.GetCallerInfo(1) + "cannot broadcast successfully")
			}
			wg.Done()
		}(ctx, c, &postEv)

		response := &Response{}
		response.Status = "ok"
		response.Message = msg.Msg

		jsonPostEv, err := json.Marshal(postEv)
		response.Data = string(jsonPostEv)

		if err != nil {
			log.Println(err)
			response.Status = "error"
			response.Message = err.Error()
		}

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}

		wg.Wait()
	}
}

// GetMetaData returns a handler that fetches the user's profile metadata from
// the relays, stores it and writes it as a JSON Response. Status is "error"
// when fetching or storing fails.
//
// @Summary      Get your profile data
// @Description  Fetches the authenticated user's profile metadata from relays
// @Tags         profile
// @Accept       json
// @Produce      json
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getmetadata [get]
func (c *Controller) GetMetaData() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		response := &Response{}
		event, err := c.Nostr.GetMetaData(ctx)
		response.Data = event
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
			render.JSON(w, r, response)
			return
		}
		if event.Event == nil {
			response.Status = "error"
			response.Message = "no profile metadata found on the read relays"
			render.JSON(w, r, response)
			return
		}

		err = c.Db.SaveProfiles(ctx, []*db.Event{&event})
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
			render.JSON(w, r, response)
			return
		}

		data := &event
		response.Status = "ok"
		response.Message = "Metadata"
		response.Data = data
		render.JSON(w, r, response)
	}
}

// SetMetaData returns a handler that publishes the profile in the JSON body as
// the user's metadata to the relays. The pubkey in the body is replaced by the
// user's own. An invalid body makes the handler panic.
//
// @Summary      Publish your profile data
// @Description  Publish your profiledata to relays
// @Tags         profile
// @Accept       json
// @Produce      json
// @Param        Body body db.Profile true "Body for the retrieval of data"
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/setmetadata [post]
func (c *Controller) SetMetaData() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		var user db.Profile
		err := json.NewDecoder(r.Body).Decode(&user)
		if err != nil {
			log.Println(err)
			panic(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		user.Pubkey = c.Pubkey
		err = c.Nostr.DoPublishMetaData(ctx, &user)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Set metadata"
		response.Data = &user

		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		err = json.NewEncoder(w).Encode(response)
		if err != nil {
			panic(err)
		}
	}
}

// GetProfile returns a handler that writes the user's stored profile as a JSON
// Response. When no profile is stored Data is an empty profile.
//
// @Summary      Get your profile data
// @Description  Get your profile data
// @Tags         profile
// @Accept       json
// @Produce      json
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/getprofile [get]
func (c *Controller) GetProfile() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		profile, _ := c.Db.FindProfile(r.Context(), c.Pubkey)

		response := &Response{}
		response.Status = "ok"
		response.Message = "Profile"
		response.Data = &profile

		jsonStr, err := json.Marshal(profile)
		slog.Info(string(jsonStr))
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}
		render.JSON(w, r, response)
	}
}

// SearchProfiles returns a handler that searches stored profiles for the q
// query parameter. An npub is decoded to a hex pubkey first. When nothing is
// stored it looks the pubkey up on the relays, stores the profile it finds and
// returns that; when no relay has one, Data stays empty.
//
// @Summary      Search for profiles
// @Description  Search for profiles
// @Tags         profile
// @Accept       json
// @Produce      json
// @Success      200  {object}  Response
// @Failure      400  {string}  string    "error"
// @Failure      404  {string}  string    "error"
// @Failure      500  {string}  string    "error"
// @Router       /api/searchprofiles [get]
func (c *Controller) SearchProfiles() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		response := &Response{}
		response.Status = "ok"
		response.Message = "Profile"

		// var err error
		searchStr := r.URL.Query().Get("q")
		if searchStr == "" {
			response.Status = "error"
			response.Message = "missing search query"
			render.JSON(w, r, response)
			return
		}
		var pubkey string
		pubkey = searchStr
		if strings.HasPrefix(searchStr, "npub") {
			prefix, val, err := nip19.Decode(searchStr)
			if err != nil {
				response.Status = "error"
				response.Message = err.Error()
			}
			if err == nil && prefix == "npub" {
				pubkey = val.(string)
			}
		}

		profiles, err := c.Db.SearchProfiles(ctx, pubkey)
		if len(*profiles) > 0 {
			response.Data = &profiles
		}
		if err != nil {
			response.Status = "error"
			response.Message = err.Error()
		}

		if len(*profiles) < 1 && err == nil {
			event, err := c.Nostr.SearchProfileByNpub(ctx, pubkey)
			if err != nil {
				slog.Error("cannot search profile on the relays", "error", err)
				response.Status = "error"
				response.Message = err.Error()
			}
			if err == nil && event.Event != nil {
				if err := c.Db.SaveProfile(ctx, &event); err != nil {
					slog.Error("cannot save found profile", "error", err)
					response.Status = "error"
					response.Message = err.Error()
				}
				profile, _ := c.Db.FindProfile(ctx, event.Event.PubKey)
				profiles := make([]db.Profile, 0)
				profiles = append(profiles, profile)
				response.Data = profiles
			}
		}

		render.JSON(w, r, response)
	}
}
