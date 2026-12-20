package db

// Pagination is the paging state returned to the client: the cursor (an
// event_created_at timestamp), the direction, the page size and whether there
// are newer (HasNext) and older (HasPrev) pages.
type Pagination struct {
	Cursor    uint64 `json:"cursor"`
	Direction string `json:"direction"`
	PerPage   uint   `json:"per_page,omitempty" query:"per_page"`
	Since     uint   `json:"since"`
	HasNext   bool   `json:"has_next"`
	HasPrev   bool   `json:"has_prev"`
}

// timestampCursor returns the Unix timestamp ts as a page cursor; a negative
// timestamp, which a valid event never has, becomes 0.
func timestampCursor(ts int64) uint64 {
	if ts < 0 {
		return 0
	}
	return uint64(ts)
}

// SetCursor sets the cursor: the event_created_at Unix timestamp that the page
// starts from, or 0 for the latest page.
func (p *Pagination) SetCursor(cursor uint64) {
	p.Cursor = cursor
}

// GetCursor returns the cursor.
func (p *Pagination) GetCursor() uint64 {
	return p.Cursor
}

// SetDirection sets the paging direction: "next" (newer notes), "prev" (older
// notes) or "" for the page at the cursor.
func (p *Pagination) SetDirection(direction string) {
	p.Direction = direction
}

// GetDirection returns the paging direction.
func (p *Pagination) GetDirection() string {
	return p.Direction
}

// SetPerPage sets how many notes a page holds; 0 means the default of 10.
func (p *Pagination) SetPerPage(perPage uint) {
	p.PerPage = perPage
}

// GetPerPage returns the number of notes per page. When none was set it sets
// and returns the default of 10.
func (p *Pagination) GetPerPage() uint {
	if p.PerPage == 0 {
		p.PerPage = 10
	}
	return p.PerPage
}

// SetSince sets the since timestamp.
func (p *Pagination) SetSince(since uint) {
	p.Since = since
}

// GetSince returns the since timestamp. When none was set it sets and returns
// 1.
func (p *Pagination) GetSince() uint {
	if p.Since == 0 {
		p.Since = 1
	}
	return p.Since
}
