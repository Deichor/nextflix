package downloads

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type fakeMedia struct {
	mu      sync.Mutex
	findErr error
	fails   int // writes that fail before one works
	block   bool
	avoided [][]string
	size    int64
}

func (f *fakeMedia) Find(_ context.Context, _ Download, avoid []string) (Source, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.avoided = append(f.avoided, avoid)
	return Source{Hash: strings.Repeat("a", len(avoid)+1), Quality: "1080p", Size: max(f.size, 10)}, f.findErr
}

func (f *fakeMedia) Write(ctx context.Context, _ Download, _ Source, langs []string, _, out string, progress func(float64)) (audio, subs []string, err error) {
	progress(0.5)
	f.mu.Lock()
	block := f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fails > 0 {
		f.fails--
		return nil, nil, errors.New("broken")
	}
	return []string{"en"}, langs[:1], os.WriteFile(out, []byte("0123456789"), 0o600)
}

func setup(t *testing.T, m *fakeMedia, maxBytes int64) (*Service, *gin.Engine) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "d.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(Models()...); err != nil {
		t.Fatal(err)
	}
	s := NewService(db, Config{Dir: filepath.Join(t.TempDir(), "files"), MaxBytes: maxBytes})
	s.freeDisk = func(string) int64 { return 1 << 50 }
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.Start(ctx, m); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); time.Sleep(20 * time.Millisecond); sqlDB.Close() })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), s)
	return s, r
}

func do(r http.Handler, method, path, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-User-ID", "1")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func add(t *testing.T, r http.Handler, tmdb string) Download {
	t.Helper()
	w := do(r, "POST", "/api/downloads", `{"max_quality":1080,"items":[{"media_type":"movie","tmdb_id":`+tmdb+`,"title":"Kış: Uykusu","year":2014}]}`, "X-Lang", "tr")
	var out struct{ Items []Download }
	if json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusAccepted || len(out.Items) != 1 {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	return out.Items[0]
}

func waitState(t *testing.T, s *Service, id, state string) Download {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if d, err := s.Get(id); err == nil && d.State == state {
			return d
		}
	}
	d, err := s.Get(id)
	t.Fatalf("want %s, got %+v %v", state, d, err)
	return d
}

func waitReason(t *testing.T, s *Service, id, reason string) Download {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		d, err := s.Get(id)
		if err == nil && d.Reason == reason {
			return d
		} else if time.Now().After(end) {
			t.Fatalf("want reason %s, got %+v %v", reason, d, err)
		}
	}
}

func TestDownloadIsServedWithRanges(t *testing.T) {
	s, r := setup(t, &fakeMedia{fails: 1}, 0)
	d := add(t, r, "5")
	d = waitState(t, s, d.ID, StateReady)
	if d.Size != 10 || d.Subs != "tr" || d.Audio != "en" || d.Quality != "1080p" {
		t.Fatalf("ready row: %+v", d)
	}
	if again := add(t, r, "5"); again.ID != d.ID {
		t.Fatal("the same title was queued twice")
	}
	path := "/api/downloads/" + d.ID + "/file"
	w := do(r, "GET", path, "", "Range", "bytes=0-3")
	if w.Code != http.StatusPartialContent || w.Body.String() != "0123" {
		t.Fatalf("range: %d %q", w.Code, w.Body)
	}
	if d, _ = s.Get(d.ID); d.SavedAt != nil {
		t.Fatal("a part of the file counts as saved")
	}
	w = do(r, "GET", path, "", "Range", "bytes=4-", "If-Range", w.Header().Get("ETag"))
	if w.Code != http.StatusPartialContent || w.Body.String() != "456789" {
		t.Fatalf("resume: %d %q", w.Code, w.Body)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "K%C4%B1%C5%9F") {
		t.Fatalf("disposition %q", cd)
	}
	if d, _ = s.Get(d.ID); d.SavedAt == nil {
		t.Fatal("not marked as saved")
	}
	if w = do(r, "DELETE", "/api/downloads/"+d.ID, ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if w = do(r, "GET", path, ""); w.Code != http.StatusNotFound {
		t.Fatalf("deleted file: %d", w.Code)
	}
}

func TestSecondSourceAvoidsTheBrokenOne(t *testing.T) {
	m := &fakeMedia{fails: 2}
	s, r := setup(t, m, 0)
	d := waitState(t, s, add(t, r, "5").ID, StateFailed)
	if d.Reason != "error" || len(m.avoided) != 2 || len(m.avoided[1]) != 1 {
		t.Fatalf("%+v, avoided %v", d, m.avoided)
	}
	if w := do(r, "POST", "/api/downloads/"+d.ID+"/retry", ""); w.Code != http.StatusNoContent {
		t.Fatalf("retry: %d", w.Code)
	}
	waitState(t, s, d.ID, StateReady)
}

func TestFailureReason(t *testing.T) {
	s, r := setup(t, &fakeMedia{findErr: codeError("not_out")}, 0)
	if d := waitState(t, s, add(t, r, "5").ID, StateFailed); d.Reason != "not_out" {
		t.Fatalf("%+v", d)
	}
}

func TestDeleteStopsTheRunningDownload(t *testing.T) {
	s, r := setup(t, &fakeMedia{block: true}, 0)
	d := waitState(t, s, add(t, r, "5").ID, StatePreparing)
	if w := do(r, "GET", "/api/downloads", ""); !strings.Contains(w.Body.String(), `"progress":0.5`) {
		t.Fatalf("list: %s", w.Body)
	}
	do(r, "DELETE", "/api/downloads/"+d.ID, "")
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		idle := s.running == ""
		s.mu.Unlock()
		if entries, _ := os.ReadDir(s.cfg.Dir); idle && len(entries) == 0 {
			return
		} else if time.Now().After(end) {
			t.Fatalf("still running or files left: %v", entries)
		}
	}
}

func TestRoomIsMadeOnlyFromSavedFiles(t *testing.T) {
	m := &fakeMedia{}
	s, r := setup(t, m, 25)
	first := waitState(t, s, add(t, r, "1").ID, StateReady)
	second := waitState(t, s, add(t, r, "2").ID, StateReady)
	third := waitReason(t, s, add(t, r, "3").ID, "full")
	if third.State != StateQueued {
		t.Fatalf("%+v", third)
	}
	do(r, "GET", "/api/downloads/"+second.ID+"/file", "")
	waitState(t, s, third.ID, StateReady)
	if _, err := s.Get(second.ID); err == nil {
		t.Fatal("the saved file was kept")
	}
	if _, err := s.Get(first.ID); err != nil {
		t.Fatal("a file nobody saved was deleted")
	}
}

func TestSweepDeletesUnusedFiles(t *testing.T) {
	s, r := setup(t, &fakeMedia{}, 0)
	d := waitState(t, s, add(t, r, "1").ID, StateReady)
	for { // the worker is idle again
		s.mu.Lock()
		idle := s.running == ""
		s.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(time.Millisecond)
	}
	os.MkdirAll(filepath.Join(s.cfg.Dir, "tmp-old"), 0o755)
	s.sweep()
	if entries, _ := os.ReadDir(s.cfg.Dir); len(entries) != 1 {
		t.Fatalf("left: %v", entries)
	}
	s.db.Model(&Download{}).Where("id = ?", d.ID).Update("used_at", time.Now().Add(-keepUnused-time.Hour))
	s.sweep()
	if _, err := s.Get(d.ID); err == nil {
		t.Fatal("an unused file was kept")
	}
}

func TestFullKeepsTheOtherFiles(t *testing.T) {
	m := &fakeMedia{}
	s, r := setup(t, m, 25)
	saved := waitState(t, s, add(t, r, "1").ID, StateReady)
	do(r, "GET", "/api/downloads/"+saved.ID+"/file", "")
	m.mu.Lock()
	m.size = 30
	m.mu.Unlock()
	if d := waitState(t, s, add(t, r, "2").ID, StateFailed); d.Reason != "full" {
		t.Fatalf("%+v", d)
	}
	if _, err := s.Get(saved.ID); err != nil {
		t.Fatal("a file was deleted for one that never fits")
	}
}

func TestOnlyTheWholeFileCountsAsSaved(t *testing.T) {
	s, r := setup(t, &fakeMedia{}, 0)
	d := waitState(t, s, add(t, r, "1").ID, StateReady)
	do(r, "GET", "/api/downloads/"+d.ID+"/file", "", "Range", "bytes=5-")
	if d, _ = s.Get(d.ID); d.SavedAt != nil {
		t.Fatal("the last half counts as the file")
	}
	// Download managers fetch parts side by side, in any order
	do(r, "GET", "/api/downloads/"+d.ID+"/file", "", "Range", "bytes=0-2")
	do(r, "GET", "/api/downloads/"+d.ID+"/file", "", "Range", "bytes=3-4")
	if d, _ = s.Get(d.ID); d.SavedAt == nil {
		t.Fatal("all parts do not count as the file")
	}
}

func TestAnotherDeviceGetsAFileItPlays(t *testing.T) {
	s, r := setup(t, &fakeMedia{}, 0)
	ask := func(hevc string) string {
		w := do(r, "POST", "/api/downloads", `{"hevc":`+hevc+`,"items":[{"media_type":"movie","tmdb_id":1,"title":"x"}]}`)
		var out struct{ Items []Download }
		if json.Unmarshal(w.Body.Bytes(), &out); len(out.Items) != 1 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return out.Items[0].ID
	}
	first := ask("true")
	waitState(t, s, first, StateReady)
	plain := ask("false")
	if plain == first {
		t.Fatal("a device without HEVC got the HEVC file")
	}
	waitState(t, s, plain, StateReady)
	if ask("false") != plain {
		t.Fatal("the same request was queued twice")
	}
}

func TestOfflineWaitsInTheQueue(t *testing.T) {
	m := &fakeMedia{findErr: codeError("offline")}
	s, r := setup(t, m, 0)
	d := waitReason(t, s, add(t, r, "1").ID, "offline")
	if d.State != StateQueued {
		t.Fatalf("%+v", d)
	}
	m.mu.Lock()
	m.findErr = nil
	m.mu.Unlock()
	s.poke()
	waitState(t, s, d.ID, StateReady)
}

func TestDeletedProfileTakesItsDownloadsAlong(t *testing.T) {
	m := &fakeMedia{}
	s, r := setup(t, m, 0)
	waitState(t, s, add(t, r, "1").ID, StateReady)
	m.mu.Lock()
	m.block = true
	m.mu.Unlock()
	waitState(t, s, add(t, r, "2").ID, StatePreparing)
	if err := s.DeleteByProfile(s.db, 1); err != nil {
		t.Fatal(err)
	}
	s.ProfileDeleted(1)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if entries, _ := os.ReadDir(s.cfg.Dir); len(entries) == 0 {
			return
		} else if time.Now().After(end) {
			t.Fatalf("left: %v", entries)
		}
	}
}

func TestOffWithoutAFolder(t *testing.T) {
	s, r := setup(t, &fakeMedia{}, 0)
	s.on = false
	if w := do(r, "POST", "/api/downloads", `{"items":[{"media_type":"movie","tmdb_id":1,"title":"x"}]}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d", w.Code)
	}
}

func TestLostStateIsPreparedAgain(t *testing.T) {
	s, r := setup(t, &fakeMedia{}, 0)
	d := waitState(t, s, add(t, r, "1").ID, StateReady)
	s.db.Model(&Download{}).Where("id = ?", d.ID).Update("state", StatePreparing)
	s.poke()
	waitState(t, s, d.ID, StateReady)
}

func TestBadRequests(t *testing.T) {
	_, r := setup(t, &fakeMedia{}, 0)
	for _, body := range []string{`{}`, `{"items":[{"media_type":"tv","tmdb_id":1,"title":"x"}]}`,
		`{"max_quality":5,"items":[{"media_type":"movie","tmdb_id":1,"title":"x"}]}`} {
		if w := do(r, "POST", "/api/downloads", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if w := do(r, "DELETE", "/api/downloads/..%2f..%2fx", ""); w.Code == http.StatusNoContent {
		t.Error("a bad id was accepted")
	}
}
