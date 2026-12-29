package downloads

import (
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"nextflix/internal/platform/httpserver"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func Register(api *gin.RouterGroup, s *Service) {
	h := handler{s}
	api.GET("/downloads", h.list)
	api.POST("/downloads", h.add)
	api.POST("/downloads/:id/retry", h.retry)
	api.DELETE("/downloads/:id", h.remove)
	api.GET("/downloads/:id/file", h.file)
}

type handler struct{ s *Service }

type addItem struct {
	MediaType    string `json:"media_type"`
	TmdbID       int    `json:"tmdb_id"`
	Title        string `json:"title"`
	Year         int    `json:"year"`
	Runtime      int    `json:"runtime"`
	Season       int    `json:"season"`
	Episode      int    `json:"episode"`
	EpisodeTitle string `json:"episode_title"`
	ImagePath    string `json:"image_path"`
}

type addInput struct {
	Items      []addItem `json:"items"`
	MaxQuality int       `json:"max_quality"`
	HEVC       bool      `json:"hevc"`
	HDR        bool      `json:"hdr"`
	AudioLang  string    `json:"audio_lang"`
	SubLang    string    `json:"sub_lang"`
}

const maxItems = 60

var (
	imagePath = regexp.MustCompile(`^/[A-Za-z0-9_-]+\.(jpg|png|webp|svg)$`)
	langCode  = regexp.MustCompile(`^([a-z]{2,3}|original)?$`)
	idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func (i addItem) valid() bool {
	title := strings.TrimSpace(i.Title)
	return (i.MediaType == "movie" || (i.MediaType == "tv" && i.Season >= 0 && i.Episode > 0)) && i.TmdbID > 0 &&
		title != "" && utf8.RuneCountInString(title) <= 200 && utf8.RuneCountInString(i.EpisodeTitle) <= 300
}

func (h handler) add(c *gin.Context) {
	profile := httpserver.ProfileID(c)
	var in addInput
	if err := c.ShouldBindJSON(&in); err != nil || profile == 0 || len(in.Items) == 0 || len(in.Items) > maxItems ||
		(in.MaxQuality != 0 && in.MaxQuality != 1080 && in.MaxQuality != 720) || !langCode.MatchString(in.AudioLang) ||
		(in.SubLang != "off" && !langCode.MatchString(in.SubLang)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid download request"})
		return
	}
	lang := httpserver.Lang(c)
	rows := make([]Download, 0, len(in.Items))
	for _, i := range in.Items {
		if !i.valid() {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid title"})
			return
		}
		d := Download{MediaType: i.MediaType, TmdbID: i.TmdbID, Title: strings.TrimSpace(i.Title), Year: i.Year, Runtime: i.Runtime,
			MaxQuality: in.MaxQuality, HEVC: in.HEVC, HDR: in.HDR, Lang: lang, AudioLang: in.AudioLang, SubLang: in.SubLang}
		if i.MediaType == "tv" {
			d.Season, d.Episode, d.EpisodeTitle = i.Season, i.Episode, i.EpisodeTitle
		}
		if imagePath.MatchString(i.ImagePath) {
			d.ImagePath = i.ImagePath
		}
		rows = append(rows, d)
	}
	out, err := h.s.Add(profile, rows)
	switch {
	case errors.Is(err, errTooMany):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": err.Error()})
	case errors.Is(err, errOff):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
	case err != nil:
		fail(c, err)
	default:
		c.JSON(http.StatusAccepted, gin.H{"items": out})
	}
}

func (h handler) list(c *gin.Context) {
	profile := httpserver.ProfileID(c)
	if profile == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "profile_id is required"})
		return
	}
	rows, err := h.s.List(profile)
	if err != nil {
		fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

func (h handler) retry(c *gin.Context) {
	err := h.s.Retry(c.Param("id"))
	if errors.Is(err, errOff) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) remove(c *gin.Context) {
	if !idPattern.MatchString(c.Param("id")) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err := h.s.Delete(c.Param("id")); err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// file sends the finished file; ranges let a browser go on after a break.
func (h handler) file(c *gin.Context) {
	id := c.Param("id")
	d, err := h.s.Get(id)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && d.State != StateReady) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	f, err := os.Open(h.s.path(d.ID))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		fail(c, err)
		return
	}
	if err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{}); err != nil {
		log.Printf("downloads: could not clear the write deadline: %v", err)
	}
	c.Header("Content-Type", "video/mp4")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName(d)}))
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", `"`+d.ID+`"`)
	h.s.open(d.ID)
	r := &startReader{File: f, start: -1}
	http.ServeContent(c.Writer, c.Request, "", fi.ModTime(), r)
	// Several ranges in one answer come with headers between them: their sizes say nothing
	if r.start < 0 || strings.Contains(c.GetHeader("Range"), ",") {
		h.s.closed(d.ID, 0, 0, fi.Size())
		return
	}
	h.s.closed(d.ID, r.start, r.start+int64(max(c.Writer.Size(), 0)), fi.Size())
}

// startReader notes where the first read began.
type startReader struct {
	*os.File
	start int64
}

func (r *startReader) Read(b []byte) (int, error) {
	if r.start < 0 {
		if at, err := r.File.Seek(0, io.SeekCurrent); err == nil {
			r.start = at
		}
	}
	return r.File.Read(b)
}

var unsafeName = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)

func fileName(d Download) string {
	name := d.Title
	if d.MediaType == "tv" {
		name += fmt.Sprintf(" S%02dE%02d", d.Season, d.Episode)
	} else if d.Year > 0 {
		name += fmt.Sprintf(" (%d)", d.Year)
	}
	if d.Quality != "" {
		name += " " + d.Quality
	}
	return strings.TrimSpace(unsafeName.ReplaceAllString(name, " ")) + ".mp4"
}

func fail(c *gin.Context, err error) {
	log.Printf("downloads: %v", err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "The download could not be handled"})
}
