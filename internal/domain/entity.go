// Package domain holds types that are shared across packages and have no
// external dependencies.
package domain

// MaxNoteAge bounds how old an incoming note may be before it is ignored on
// ingest.
type MaxNoteAge struct {
	Days int `json:"days"`
}
