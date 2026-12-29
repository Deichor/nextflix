package downloads

import "time"

const (
	StateQueued    = "queued"
	StateFinding   = "finding"
	StatePreparing = "preparing"
	StateReady     = "ready"
	StateFailed    = "failed"
)

// Download is a movie or episode a profile asked for as a file.
type Download struct {
	ID           string `json:"id" gorm:"primaryKey"`
	ProfileID    uint   `json:"-" gorm:"index"`
	MediaType    string `json:"media_type"`
	TmdbID       int    `json:"tmdb_id"`
	Season       int    `json:"season"`
	Episode      int    `json:"episode"`
	Title        string `json:"title"`
	EpisodeTitle string `json:"episode_title"`
	Year         int    `json:"year"`
	Runtime      int    `json:"-"`
	ImagePath    string `json:"image_path"`

	MaxQuality int    `json:"max_quality"` // 1080 or 720; 0 = no cap
	HEVC       bool   `json:"hevc"`        // the device that asked plays it, so the file may need it
	HDR        bool   `json:"hdr"`
	Lang       string `json:"-"`
	AudioLang  string `json:"-"` // the player's audio preference ("original", a language, "")
	SubLang    string `json:"-"` // the player's subtitle choice ("off", a language, "" = none made)

	State string `json:"state"`
	// Why it failed (queued: what it waits for, offline or full): offline, not_out, not_found, full, error
	Reason  string `json:"reason,omitempty"`
	Quality string `json:"quality,omitempty"`
	Size    int64  `json:"size,omitempty"`
	// Comma lists of the languages in the file
	Audio string `json:"audio,omitempty"`
	Subs  string `json:"subs,omitempty"`

	CreatedAt time.Time  `json:"created_at"`
	UsedAt    time.Time  `json:"-"` // became ready, or was read last
	SavedAt   *time.Time `json:"saved_at,omitempty"`

	Progress float64 `json:"progress" gorm:"-"` // 0..1 while preparing
}

func (Download) TableName() string { return "downloads" }

func Models() []any { return []any{&Download{}} }
