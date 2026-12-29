package downloads

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	keepUnused  = 48 * time.Hour // a file nobody read for this long is deleted
	sweepEvery  = 30 * time.Minute
	maxOpen     = 100 // unfinished downloads per profile
	defaultSize = int64(60) << 30
)

// Source is a file found for a download.
type Source struct {
	Hash     string
	Index    int
	Release  string
	Quality  string
	Size     int64
	Duration float64
}

// Media finds and writes files (streaming and subtitles, wired in main.go).
type Media interface {
	// Find picks the source of d, never one of avoid. Its errors may have a DownloadCode.
	Find(ctx context.Context, d Download, avoid []string) (Source, error)
	// Write writes an MP4 to out, with subtitles in langs where some fit, and returns the languages
	// it has. dir is a scratch folder.
	Write(ctx context.Context, d Download, src Source, langs []string, dir, out string, progress func(float64)) (audio, subs []string, err error)
}

type Config struct {
	Dir      string
	MaxBytes int64 // all files together; 0 = 60 GB
	Media    Media
}

// Service turns titles into files, one at a time, and deletes them again.
type Service struct {
	db   *gorm.DB
	cfg  Config
	wake chan struct{}
	now  func() time.Time

	mu       sync.Mutex
	running  string
	cancel   context.CancelFunc
	progress float64
	readers  map[string]int
}

func NewService(db *gorm.DB, cfg Config) *Service {
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = defaultSize
	}
	return &Service{db: db, cfg: cfg, wake: make(chan struct{}, 1), now: time.Now, readers: map[string]int{}}
}

// Start resumes what a restart interrupted and works until ctx ends.
func (s *Service) Start(ctx context.Context) error {
	if err := os.MkdirAll(s.cfg.Dir, 0o755); err != nil {
		return err
	}
	if err := s.db.Model(&Download{}).Where("state IN ?", []string{StateFinding, StatePreparing}).
		Update("state", StateQueued).Error; err != nil {
		return err
	}
	s.sweep()
	go s.work(ctx)
	go func() {
		t := time.NewTicker(sweepEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sweep()
			}
		}
	}()
	return nil
}

func (s *Service) path(id string) string { return filepath.Join(s.cfg.Dir, id+".mp4") }

func (s *Service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

var errTooMany = errors.New("too many downloads")

// Add queues items for a profile. A title that is already there in the same quality is kept.
func (s *Service) Add(profileID uint, items []Download) ([]Download, error) {
	var open int64
	if err := s.db.Model(&Download{}).Where("profile_id = ? AND state NOT IN ?", profileID, []string{StateReady, StateFailed}).
		Count(&open).Error; err != nil {
		return nil, err
	}
	if int(open)+len(items) > maxOpen {
		return nil, errTooMany
	}
	out := make([]Download, 0, len(items))
	err := s.db.Transaction(func(tx *gorm.DB) error {
		for i, d := range items {
			var old Download
			err := tx.Where("profile_id = ? AND media_type = ? AND tmdb_id = ? AND season = ? AND episode = ? AND max_quality = ?",
				profileID, d.MediaType, d.TmdbID, d.Season, d.Episode, d.MaxQuality).First(&old).Error
			if err == nil {
				if old.State == StateFailed {
					old.State, old.Reason = StateQueued, ""
					if err := tx.Save(&old).Error; err != nil {
						return err
					}
				}
				out = append(out, old)
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			d.ID, d.ProfileID, d.State = newID(), profileID, StateQueued
			// Keeps the order of a season within one request
			d.CreatedAt = s.now().Add(time.Duration(i) * time.Millisecond)
			if err := tx.Create(&d).Error; err != nil {
				return err
			}
			out = append(out, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.poke()
	return out, nil
}

func (s *Service) List(profileID uint) ([]Download, error) {
	rows := []Download{}
	if err := s.db.Where("profile_id = ?", profileID).Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range rows {
		if rows[i].ID == s.running {
			rows[i].Progress = s.progress
		}
	}
	return rows, nil
}

func (s *Service) Get(id string) (Download, error) {
	var d Download
	err := s.db.Where("id = ?", id).First(&d).Error
	return d, err
}

func (s *Service) Retry(id string) error {
	err := s.db.Model(&Download{}).Where("id = ? AND state = ?", id, StateFailed).
		Updates(map[string]any{"state": StateQueued, "reason": ""}).Error
	s.poke()
	return err
}

// Delete also stops a download that is being prepared.
func (s *Service) Delete(id string) error {
	if err := s.db.Where("id = ?", id).Delete(&Download{}).Error; err != nil {
		return err
	}
	s.mu.Lock()
	if s.running == id && s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Service) work(ctx context.Context) {
	for ctx.Err() == nil {
		var d Download
		err := s.db.Where("state = ?", StateQueued).Order("created_at").First(&d).Error
		if err == nil {
			s.run(ctx, d)
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("downloads: next: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-time.After(time.Minute):
		}
	}
}

func (s *Service) run(ctx context.Context, d Download) {
	jctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	s.running, s.cancel, s.progress = d.ID, cancel, 0
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running, s.cancel, s.progress = "", nil, 0
		s.mu.Unlock()
	}()

	started := time.Now()
	err := s.prepare(jctx, &d)
	if ctx.Err() != nil {
		return // the server stops; Start queues it again
	}
	if jctx.Err() != nil {
		os.Remove(s.path(d.ID))
		return
	}
	if err != nil {
		log.Printf("downloads: %s: %v", label(d), err)
		s.set(d.ID, map[string]any{"state": StateFailed, "reason": reasonOf(err)})
		return
	}
	log.Printf("downloads: %s ready in %s: %s, %d MB, audio %s, subtitles %s", label(d),
		time.Since(started).Round(time.Second), d.Quality, d.Size>>20, d.Audio, d.Subs)
	n := s.set(d.ID, map[string]any{"state": StateReady, "quality": d.Quality, "size": d.Size, "audio": d.Audio, "subs": d.Subs,
		"used_at": s.now()})
	if n == 0 { // deleted in the last moment
		os.Remove(s.path(d.ID))
	}
}

func (s *Service) set(id string, v map[string]any) int64 {
	res := s.db.Model(&Download{}).Where("id = ?", id).Updates(v)
	if res.Error != nil {
		log.Printf("downloads: save %s: %v", id, res.Error)
		return -1
	}
	return res.RowsAffected
}

type codeError string

func (e codeError) Error() string        { return string(e) }
func (e codeError) DownloadCode() string { return string(e) }

func reasonOf(err error) string {
	var c interface{ DownloadCode() string }
	if errors.As(err, &c) {
		return c.DownloadCode()
	}
	return "error"
}

// prepare finds the source and writes the file; a source that breaks is replaced once.
func (s *Service) prepare(ctx context.Context, d *Download) error {
	var avoid []string
	for try := 0; ; try++ {
		s.set(d.ID, map[string]any{"state": StateFinding})
		src, err := s.cfg.Media.Find(ctx, *d, avoid)
		if err != nil {
			return err
		}
		err = s.write(ctx, d, src)
		if err == nil || try > 0 || ctx.Err() != nil || reasonOf(err) != "error" {
			return err
		}
		log.Printf("downloads: %s: %q failed, trying another: %v", label(*d), src.Release, err)
		avoid = append(avoid, src.Hash)
	}
}

func (s *Service) write(ctx context.Context, d *Download, src Source) error {
	if err := s.makeRoom(src.Size); err != nil {
		return err
	}
	langs := []string{"en"}
	if d.Lang == "tr" {
		langs = []string{"tr", "en"}
	}
	tmp, err := os.MkdirTemp(s.cfg.Dir, "tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	s.set(d.ID, map[string]any{"state": StatePreparing, "quality": src.Quality})
	part := filepath.Join(tmp, "out.mp4")
	audio, subs, err := s.cfg.Media.Write(ctx, *d, src, langs, tmp, part, func(p float64) {
		s.mu.Lock()
		s.progress = p
		s.mu.Unlock()
	})
	if err != nil {
		return err
	}
	fi, err := os.Stat(part)
	if err != nil {
		return err
	}
	if err := os.Rename(part, s.path(d.ID)); err != nil {
		return err
	}
	d.Size, d.Quality, d.Audio, d.Subs = fi.Size(), src.Quality, joinLangs(audio), joinLangs(subs)
	return nil
}

func joinLangs(l []string) string {
	var out []string
	for _, v := range l {
		if v != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, ",")
}

// makeRoom keeps all files under MaxBytes: ones a device already saved go first.
func (s *Service) makeRoom(need int64) error {
	var rows []Download
	if err := s.db.Where("state = ?", StateReady).Order("used_at").Find(&rows).Error; err != nil {
		return err
	}
	used := need
	for _, r := range rows {
		used += r.Size
	}
	for _, r := range rows {
		if used <= s.cfg.MaxBytes {
			break
		}
		if r.SavedAt == nil || s.reading(r.ID) {
			continue
		}
		if err := s.Delete(r.ID); err != nil {
			return err
		}
		used -= r.Size
	}
	if used > s.cfg.MaxBytes {
		return fmt.Errorf("%w: needs %d MB", codeError("full"), need>>20)
	}
	return nil
}

func (s *Service) reading(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readers[id] > 0
}

// open and closed bracket a device's read of the file; saved: it got the last byte.
func (s *Service) open(id string) {
	s.mu.Lock()
	s.readers[id]++
	s.mu.Unlock()
}

func (s *Service) closed(id string, saved bool) {
	s.mu.Lock()
	if s.readers[id]--; s.readers[id] <= 0 {
		delete(s.readers, id)
	}
	s.mu.Unlock()
	v := map[string]any{"used_at": s.now()}
	if saved {
		v["saved_at"] = s.now()
	}
	s.set(id, v)
}

// sweep deletes unused files and what is left on disk without a row.
func (s *Service) sweep() {
	var rows []Download
	if err := s.db.Where("state = ?", StateReady).Find(&rows).Error; err != nil {
		log.Printf("downloads: sweep: %v", err)
		return
	}
	keep := map[string]bool{}
	for _, r := range rows {
		_, err := os.Stat(s.path(r.ID))
		gone := errors.Is(err, os.ErrNotExist)
		if gone || (s.now().Sub(r.UsedAt) > keepUnused && !s.reading(r.ID)) {
			if err := s.Delete(r.ID); err != nil {
				log.Printf("downloads: sweep: %v", err)
			}
			continue
		}
		keep[r.ID+".mp4"] = true
	}
	s.mu.Lock()
	busy := s.running != ""
	s.mu.Unlock()
	if busy {
		return // its scratch folder and new file have no ready row yet
	}
	entries, _ := os.ReadDir(s.cfg.Dir)
	for _, e := range entries {
		ours := strings.HasPrefix(e.Name(), "tmp-") || strings.HasSuffix(e.Name(), ".mp4")
		if ours && !keep[e.Name()] {
			os.RemoveAll(filepath.Join(s.cfg.Dir, e.Name()))
		}
	}
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func label(d Download) string {
	if d.MediaType == "tv" {
		return fmt.Sprintf("%q S%02dE%02d", d.Title, d.Season, d.Episode)
	}
	return fmt.Sprintf("%q", d.Title)
}
