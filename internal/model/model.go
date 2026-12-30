// Package model defines the scan report types.
package model

import "time"

// SchemaVersion is the current report JSON schema version.
const SchemaVersion = 1

// Scan status values.
const (
	StatusOK          = "ok"
	StatusNotJoomla   = "not_joomla"
	StatusBlocked     = "blocked"
	StatusUnreachable = "unreachable"
	StatusPartial     = "partial"
	StatusInterrupted = "interrupted"
)

// Version status values.
const (
	VersionExact     = "exact"
	VersionAmbiguous = "ambiguous"
	VersionConflict  = "conflict"
	VersionUnparsed  = "unparsed"
	VersionUnknown   = "unknown"
)

// Version unknown reasons.
const (
	ReasonBlocked       = "blocked"
	ReasonNotFound      = "not_found"
	ReasonInvalid       = "invalid"
	ReasonRequestFailed = "request_failed"
	ReasonNoSource      = "no_source"
)

// Report is the top-level scan report.
type Report struct {
	Schema     int       `json:"schema"`
	Tool       Tool      `json:"tool"`
	Database   Database  `json:"database"`
	Target     Target    `json:"target"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Status     string    `json:"status"`
	Joomla     Joomla    `json:"joomla"`
	Coverage   Coverage  `json:"coverage"`
}

// Tool identifies the program that built the report.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Database identifies the vulnerability database used for a report.
type Database struct {
	BuiltAt    string `json:"built_at"`
	KevVersion string `json:"kev_version"`
	Origin     string `json:"origin"`
}

// Target describes the requested scan target. TLSVerified is true only when the
// site answered over https and its certificate was checked.
type Target struct {
	Input       string `json:"input"`
	BaseURL     string `json:"base_url"`
	TLSVerified bool   `json:"tls_verified"`
}

// Joomla describes Joomla detection and core version evidence.
type Joomla struct {
	Detected bool     `json:"detected"`
	Signals  []string `json:"signals"`
	Version  Version  `json:"version"`
}

// Version describes an identified version and how it was obtained.
type Version struct {
	Status     string     `json:"status"`
	Raw        string     `json:"raw"`
	Candidates []string   `json:"candidates"`
	Evidence   []Evidence `json:"evidence"`
	Reason     string     `json:"reason,omitempty"`
}

// Evidence records one file that supports a version.
type Evidence struct {
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	HTTPStatus int    `json:"http_status"`
	Value      string `json:"value"`
}

// Coverage shows what the scan actually checked.
type Coverage struct {
	Enumerate      bool `json:"enumerate"`
	Pages          int  `json:"pages"`
	Requests       int  `json:"requests"`
	CatalogChecked int  `json:"catalog_checked"`
	CatalogTotal   int  `json:"catalog_total"`
	XMLBlocked     bool `json:"xml_blocked"`
	Soft404        bool `json:"soft_404"`
}
