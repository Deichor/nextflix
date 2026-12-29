package httpserver

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

const requestTimeout = 30 * time.Second

// errorLogger logs only failed requests to keep the log quiet.
func errorLogger() gin.HandlerFunc {
	return gin.LoggerWithFormatter(func(p gin.LogFormatterParams) string {
		if p.StatusCode < 400 {
			return ""
		}
		return fmt.Sprintf("%s - %s %s %d %s\n",
			p.TimeStamp.Format("15:04:05"), p.Method, p.Path, p.StatusCode, p.Latency)
	})
}

// recovery turns panics into 500s; client disconnects (broken pipe) are ignored silently.
func recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			err := recover()
			if err == nil {
				return
			}
			if err == http.ErrAbortHandler {
				panic(err)
			}
			msg := fmt.Sprint(err)
			if strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset by peer") {
				c.Abort()
				return
			}
			log.Printf("Panic recovered: %v", err)
			c.AbortWithStatus(http.StatusInternalServerError)
		}()
		c.Next()
	}
}

// longRequest: torrent streams and downloaded files run for a whole movie and manage their own deadlines.
func longRequest(path string) bool {
	return strings.HasPrefix(path, "/api/torrent-stream/") ||
		(strings.HasPrefix(path, "/api/downloads/") && strings.HasSuffix(path, "/file"))
}

// requestDeadline bounds request contexts, except those of long requests.
func requestDeadline() gin.HandlerFunc {
	return func(c *gin.Context) {
		if longRequest(c.Request.URL.Path) {
			c.Next()
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

var (
	corsMethods = []string{"GET", "POST", "PUT", "DELETE", "OPTIONS", "HEAD"}
	corsHeaders = []string{"Origin", "Content-Type", "Accept", "Authorization", "X-User-ID", "x-user-id",
		"X-Session-ID", "x-session-id", "X-Lang", "Range", "Cache-Control", "Pragma", "Expires"}
	corsExpose = []string{"Content-Length", "Content-Range", "Accept-Ranges", "Content-Type", "X-Cache", "Connection",
		"X-Subtitle-Sync", "X-Subtitle-Proven", "X-Subtitle-Partial", "X-Subtitle-Holes"}
)

func corsMiddleware(allowed []string, tvAppKey string) gin.HandlerFunc {
	lan := cors.New(cors.Config{
		AllowOriginFunc:  func(origin string) bool { return isAllowedOrigin(origin, allowed) },
		AllowMethods:     corsMethods,
		AllowHeaders:     corsHeaders,
		ExposeHeaders:    corsExpose,
		AllowCredentials: false,
		MaxAge:           12 * time.Hour,
	})
	return func(c *gin.Context) {
		if c.GetHeader("Origin") == "null" && hasTVAppKey(c.Request, tvAppKey) {
			allowWebOSApp(c)
			return
		}
		lan(c)
	}
}

// isWebOSApp matches the LG TV's browser engine. The TV's own browser sends it too, so it only
// admits the packaged app's media requests; its "Origin: null" fetches need TV_APP_KEY.
func isWebOSApp(r *http.Request) bool {
	ua := r.UserAgent()
	return strings.Contains(ua, "Web0S") || strings.Contains(ua, "webOS")
}

func allowWebOSApp(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("Access-Control-Allow-Origin", "null")
	h.Add("Vary", "Origin")
	if c.Request.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", strings.Join(corsMethods, ","))
		h.Set("Access-Control-Allow-Headers", strings.Join(corsHeaders, ","))
		h.Set("Access-Control-Max-Age", "43200")
		c.AbortWithStatus(http.StatusNoContent)
		return
	}
	h.Set("Access-Control-Expose-Headers", strings.Join(corsExpose, ","))
	c.Next()
}
