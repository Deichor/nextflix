package downloads

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"gorm.io/gorm"
)

const (
	keepUnused  = 48 * time.Hour // a file nobody read for this long is deleted
	sweepEvery  = 30 * time.Minute
	maxOpen     = 1000 // unfinished downloads per profile
	offlineWait = time.Minute
	diskMargin  = int64(2) << 30 // left free for the database beside it
	defaultSize = int64(60) << 30
)

const tmpPrefix = "tmp-" // scratch folder of a download, with its id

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
	MaxBytes int64 // all finished files together; 0 = 60 GB
}

// Service turns titles into files, one at a time, and deletes them again.
type Service struct {
	db       *gorm.DB
	cfg      Config
	media    Media
	wake     chan struct{}
	now      func() time.Time
	freeDisk func(dir string) int64

	mu       sync.Mutex
	running  string
	cancel   context.CancelFunc
	progress float64
	readers  map[string]int
	got      map[string][]span // parts of a file that devices have, sorted and apart
	noRoom   map[string]bool   // queued ones that wait until a file goes
	on       bool
}

func NewService(db *gorm.DB, cfg Config) *Service {
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = defaultSize
	}
	return &Service{db: db, cfg: cfg, wake: make(chan struct{}, 1), now: time.Now, freeDisk: freeDisk,
		readers: map[string]int{}, got: map[string][]span{}, noRoom: map[string]bool{}}
}

// Start resumes what a restart interrupted and works until ctx ends.
func (s *Service) Start(ctx context.Context, m Media) error {
	s.media = m
	if err := os.MkdirAll(s.cfg.Dir, 0o755); err != nil {
		return err
	}
	if err := s.db.Model(&Download{}).Where("state IN ?", []string{StateFinding, StatePreparing}).
		Update("state", StateQueued).Error; err != nil {
		return err
	}
	s.sweep()
	s.on = true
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

var (
	errTooMany = errors.New("too many downloads")
	errOff     = errors.New("downloads are off")
)

// Add queues items for a profile. A file that is already there, made the same way and playable on the
// asking device, is kept; a failed one is tried again the way it is asked for now.
func (s *Service) Add(profileID uint, items []Download) ([]Download, error) {
	if !s.on {
		return nil, errOff
	}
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
			var there []Download
			if err := tx.Where("profile_id = ? AND media_type = ? AND tmdb_id = ? AND season = ? AND episode = ? AND max_quality = ?",
				profileID, d.MediaType, d.TmdbID, d.Season, d.Episode, d.MaxQuality).Order("created_at").Find(&there).Error; err != nil {
				return err
			}
			if at := slices.IndexFunc(there, func(o Download) bool { return o.State != StateFailed && o.suits(d) }); at >= 0 {
				out = append(out, there[at])
				continue
			}
			if at := slices.IndexFunc(there, func(o Download) bool { return o.State == StateFailed }); at >= 0 {
				d.ID, d.ProfileID, d.State, d.CreatedAt = there[at].ID, profileID, StateQueued, there[at].CreatedAt
				if err := tx.Save(&d).Error; err != nil {
					return err
				}
				out = append(out, d)
				continue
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

// suits reports whether the file of o is what d asks for.
func (o Download) suits(d Download) bool {
	return (d.HEVC || !o.HEVC) && (d.HDR || !o.HDR) && o.Lang == d.Lang && o.AudioLang == d.AudioLang && o.SubLang == d.SubLang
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
	if !s.on {
		return errOff
	}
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
	s.stop(id)
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.roomFreed()
	return nil
}

// roomFreed lets the ones without room try again.
func (s *Service) roomFreed() {
	s.mu.Lock()
	waiting := len(s.noRoom) > 0
	clear(s.noRoom)
	s.mu.Unlock()
	if waiting {
		s.poke()
	}
}

func (s *Service) stop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.got, id)
	if s.running == id && s.cancel != nil {
		s.cancel()
	}
}

// DeleteByProfile removes all rows of a profile inside tx (used by profile deletion).
func (s *Service) DeleteByProfile(tx *gorm.DB, id uint) error {
	return tx.Where("profile_id = ?", id).Delete(&Download{}).Error
}

// ProfileDeleted stops the profile's running download and deletes its files.
func (s *Service) ProfileDeleted(uint) {
	s.mu.Lock()
	id := s.running
	s.mu.Unlock()
	if id != "" {
		if _, err := s.Get(id); errors.Is(err, gorm.ErrRecordNotFound) {
			s.stop(id)
		}
	}
	s.sweep()
}

func (s *Service) work(ctx context.Context) {
	for ctx.Err() == nil {
		var d Download
		// Nothing runs here: these are left from an update the database refused
		if err := s.db.Model(&Download{}).Where("state IN ?", []string{StateFinding, StatePreparing}).
			Update("state", StateQueued).Error; err != nil {
			log.Printf("downloads: requeue: %v", err)
		}
		s.mu.Lock()
		skip := append(slices.Collect(maps.Keys(s.noRoom)), "")
		s.mu.Unlock()
		err := s.db.Where("state = ? AND id NOT IN ?", StateQueued, skip).Order("created_at").First(&d).Error
		wait := time.Minute
		if err == nil {
			if s.run(ctx, d) {
				continue
			}
			wait = offlineWait
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("downloads: next: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-time.After(wait):
		}
	}
}

// run prepares d; false when the internet is away and d waits in the queue for it.
func (s *Service) run(ctx context.Context, d Download) bool {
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

	// Deleted before it was known as running
	if _, err := s.Get(d.ID); errors.Is(err, gorm.ErrRecordNotFound) {
		return true
	}
	started := time.Now()
	err := s.prepare(jctx, &d)
	if ctx.Err() != nil {
		return true // the server stops; Start queues it again
	}
	if jctx.Err() != nil {
		os.Remove(s.path(d.ID))
		return true
	}
	if err != nil && reasonOf(err) == "offline" {
		s.set(d.ID, map[string]any{"state": StateQueued, "reason": "offline"})
		return false
	}
	if errors.Is(err, errNoRoom) {
		log.Printf("downloads: %s: %v", label(d), err)
		s.set(d.ID, map[string]any{"state": StateQueued, "reason": "full"})
		return true
	}
	if err != nil {
		log.Printf("downloads: %s: %v", label(d), err)
		s.set(d.ID, map[string]any{"state": StateFailed, "reason": reasonOf(err)})
		return true
	}
	log.Printf("downloads: %s ready in %s: %s, %d MB, audio %s, subtitles %s", label(d),
		time.Since(started).Round(time.Second), d.Quality, d.Size>>20, d.Audio, d.Subs)
	n := s.set(d.ID, map[string]any{"state": StateReady, "quality": d.Quality, "size": d.Size, "audio": d.Audio, "subs": d.Subs,
		"used_at": s.now()})
	if n == 0 { // deleted in the last moment
		os.Remove(s.path(d.ID))
	}
	return true
}

func (s *Service) set(id string, v map[string]any) int64 {
	for try := 1; ; try++ {
		res := s.db.Model(&Download{}).Where("id = ?", id).Updates(v)
		if res.Error == nil {
			return res.RowsAffected
		}
		log.Printf("downloads: save %s: %v", id, res.Error)
		if try == 3 {
			return -1
		}
		time.Sleep(time.Second)
	}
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
	var broke error
	for try := 0; ; try++ {
		s.set(d.ID, map[string]any{"state": StateFinding, "reason": ""})
		src, err := s.media.Find(ctx, *d, avoid)
		if broke != nil && reasonOf(err) == "not_found" {
			return broke // there is one, but it does not work
		}
		if err != nil {
			return err
		}
		err = s.write(ctx, d, src)
		if err == nil || try > 0 || ctx.Err() != nil || reasonOf(err) != "error" {
			return err
		}
		log.Printf("downloads: %s: %q failed, trying another: %v", label(*d), src.Release, err)
		avoid, broke = append(avoid, src.Hash), err
	}
}

func (s *Service) write(ctx context.Context, d *Download, src Source) error {
	// Noted first, so room that is freed meanwhile counts
	s.mu.Lock()
	s.noRoom[d.ID] = true
	s.mu.Unlock()
	err := s.makeRoom(src.Size)
	if !errors.Is(err, errNoRoom) {
		s.mu.Lock()
		delete(s.noRoom, d.ID)
		s.mu.Unlock()
	}
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.cfg.Dir, tmpPrefix+d.ID)
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.Mkdir(tmp, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	s.set(d.ID, map[string]any{"state": StatePreparing, "quality": src.Quality})
	part := filepath.Join(tmp, "out.mp4")
	audio, subs, err := s.media.Write(ctx, *d, src, d.subLangs(), tmp, part, func(p float64) {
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

// subLangs are the subtitle languages worth having, the one shown first in front.
func (d Download) subLangs() []string {
	var out []string
	add := func(l string) {
		if l != "" && l != "off" && l != "original" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	add(d.SubLang)
	if d.Lang == "tr" {
		add("tr")
	}
	add("en")
	return out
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

var errNoRoom = fmt.Errorf("no room yet: %w", codeError("full"))

// makeRoom keeps all finished files under MaxBytes: ones a device already saved go first, but only
// when that is enough. errNoRoom: it fits once other files are saved or deleted.
func (s *Service) makeRoom(need int64) error {
	var rows []Download
	if err := s.db.Where("state = ?", StateReady).Order("used_at").Find(&rows).Error; err != nil {
		return err
	}
	over := need - s.cfg.MaxBytes
	for _, r := range rows {
		over += r.Size
	}
	// While the subtitles are added there are two copies
	over = max(over, 2*need+diskMargin-s.freeDisk(s.cfg.Dir))
	var drop []string
	var kept int64
	for _, r := range rows {
		if over > 0 && r.SavedAt != nil && !s.reading(r.ID) {
			drop = append(drop, r.ID)
			over -= r.Size
		} else {
			kept += r.Size
		}
	}
	if over > 0 && over <= kept {
		return errNoRoom
	}
	if over > 0 {
		return fmt.Errorf("%w: needs %d MB, %d MB too many", codeError("full"), need>>20, over>>20)
	}
	for _, id := range drop {
		if err := s.Delete(id); err != nil {
			return err
		}
	}
	return nil
}

func freeDisk(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		log.Printf("downloads: free space of %s: %v", dir, err)
		return 1 << 62
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func (s *Service) reading(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readers[id] > 0
}

// open and closed bracket a device's read of the file: it got the bytes from up to to. The file is
// saved once devices have all of it, in one go or in parts.
func (s *Service) open(id string) {
	s.mu.Lock()
	s.readers[id]++
	s.mu.Unlock()
}

func (s *Service) closed(id string, from, to, size int64) {
	s.mu.Lock()
	if to > from {
		s.got[id] = addSpan(s.got[id], span{from, to})
	}
	saved := len(s.got[id]) == 1 && s.got[id][0].from == 0 && s.got[id][0].to >= size
	if s.readers[id]--; s.readers[id] <= 0 {
		delete(s.readers, id)
	}
	s.mu.Unlock()
	v := map[string]any{"used_at": s.now()}
	if saved {
		v["saved_at"] = s.now()
	}
	s.set(id, v)
	s.roomFreed()
}

type span struct{ from, to int64 }

// addSpan keeps the spans sorted, joining those that touch.
func addSpan(have []span, add span) []span {
	out := make([]span, 0, len(have)+1)
	for _, h := range have {
		if h.to < add.from || h.from > add.to {
			out = append(out, h)
		} else {
			add = span{min(add.from, h.from), max(add.to, h.to)}
		}
	}
	out = append(out, add)
	slices.SortFunc(out, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	return out
}

// sweep deletes unused files and what is left on disk without a row.
func (s *Service) sweep() {
	defer s.roomFreed() // other files on the disk come and go too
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
	entries, _ := os.ReadDir(s.cfg.Dir)
	for _, e := range entries {
		id, scratch := strings.CutPrefix(e.Name(), tmpPrefix)
		if !scratch {
			var file bool
			if id, file = strings.CutSuffix(e.Name(), ".mp4"); !file || keep[e.Name()] {
				continue
			}
		}
		s.mu.Lock()
		busy := s.running == id
		s.mu.Unlock()
		if busy {
			continue
		}
		// Asked after running: a job that just ended has set its row to ready before
		if d, err := s.Get(id); !scratch && (err == nil && d.State == StateReady || err != nil && !errors.Is(err, gorm.ErrRecordNotFound)) {
			continue
		}
		os.RemoveAll(filepath.Join(s.cfg.Dir, e.Name()))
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
