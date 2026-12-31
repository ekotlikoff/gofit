package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ekotlikoff/gofit/internal/static"
	"github.com/gofrs/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	acceptableRequestPeriodMS   = 100
	maxBurstOfRequests          = 10
	maxTimeToWaitForRateLimiter = 2 * time.Second
	maxAuthBodyBytes            = 4096
)

var (
	sessionCache *TTLMap

	rateLimiter = make(chan time.Time, maxBurstOfRequests)

	serverRateLimiterMetric = prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Namespace: "gofit",
			Subsystem: "server",
			Name:      "rate_limiter_length",
			Help:      "Length of the rateLimiter channel.",
		},
		func() float64 {
			return float64(len(rateLimiter))
		},
	)

	serverSessionMetric = prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Namespace: "gofit",
			Subsystem: "server",
			Name:      "session_count",
			Help:      "Total number of sessions in the cache.",
		},
		func() float64 {
			if sessionCache == nil {
				return 0
			}
			return float64(sessionCache.Len())
		},
	)

	serverResponseMetric = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gofit",
			Subsystem: "server",
			Name:      "request_total",
			Help:      "Total number of requests serviced.",
		},
		[]string{"uri", "method", "status"},
	)

	serverResponseDurationMetric = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "gofit",
			Subsystem: "server",
			Name:      "request_duration",
			Help:      "Duration of requests serviced.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1,
				2.5, 5, 10},
		},
		[]string{"uri", "method", "status"},
	)
)

func init() {
	monthSecs := 30 * 24 * 60 * 60
	hourSecs := 60 * 60
	sessionCache = NewTTLMap(50, monthSecs, hourSecs)
	initAuth()

	prometheus.MustRegister(serverResponseMetric)
	prometheus.MustRegister(serverResponseDurationMetric)
	prometheus.MustRegister(serverRateLimiterMetric)
}

type (
	// Server serves static files and the api
	Server struct {
		Backend  *url.URL
		BasePath string
		Port     int
	}

	// Credentials for authentication
	Credentials struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
)

// Serve static files and proxy to the different backends
func (gw *Server) Serve() {
	cleanupChan := make(chan struct{})
	setupRateLimiter(cleanupChan)
	mux := http.NewServeMux()
	bp := gw.BasePath
	if len(bp) > 0 && (bp[len(bp)-1:] == "/" || bp[0:1] != "/") {
		panic("Invalid base path")
	}

	webpageFS, err := fs.Sub(static.WebpageStaticFS, "webpage")
	if err != nil {
		log.Fatal(err)
	}
	fileServer := http.FileServer(http.FS(webpageFS))
	if bp != "" {
		fileServer = http.StripPrefix(bp, fileServer)
	}

	middleware := func(routeLabel string, handler http.Handler) http.HandlerFunc {
		return prometheusMiddleware(routeLabel, rateLimiterMiddleware(handler))
	}
	mux.Handle(bp+"/", middleware(bp+"/", fileServer))
	mux.Handle(bp+"/register", middleware(bp+"/register", http.HandlerFunc(Register)))
	mux.Handle(bp+"/session", middleware(bp+"/session", http.HandlerFunc(Session)))
	mux.Handle(bp+"/workout", middleware(bp+"/workout", makeFetchWorkoutHandler()))
	mux.Handle(bp+"/workoutUpdate", middleware(bp+"/workoutUpdate", makeWorkoutUpdateHandler()))
	// Prometheus metrics endpoint
	mux.Handle(bp+"/metrics", middleware(bp+"/metrics", promhttp.Handler()))

	addr := "127.0.0.1:" + strconv.Itoa(gw.Port)
	log.Println("Server listening on", addr, "...")
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Printf("gofit server error: %v", err)
	}
	close(cleanupChan)
}

func setupRateLimiter(cleanupChan chan struct{}) {
	for i := 0; i < maxBurstOfRequests; i++ {
		rateLimiter <- time.Now()
	}
	go func() {
		ticker := time.NewTicker(acceptableRequestPeriodMS * time.Millisecond)
		defer ticker.Stop()
		for t := range ticker.C {
			select {
			case rateLimiter <- t:
			case <-cleanupChan:
				return
			}
		}
	}()
}

// Register a new user, credit to https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html
func Register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	var creds Credentials
	if err := json.NewDecoder(r.Body).Decode(&creds); err != nil {
		log.Println("Bad registration request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if err := hashAndStore(creds); err != nil {
		log.Println("Registration rejected:", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	newSession(w, r, creds)
}

// Session credit to https://www.sohamkamani.com/blog/2018/03/25/golang-session-authentication/
func Session(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		getSession(w, r)
	} else if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		var creds Credentials
		if err := json.NewDecoder(r.Body).Decode(&creds); err != nil {
			log.Println("Bad session request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := validateCredentials(creds); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("Invalid credentials"))
			return
		}
		newSession(w, r, creds)
	} else {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func getSession(w http.ResponseWriter, r *http.Request) {
	user := GetSession(w, r)
	if user == nil {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	response := SessionResponse(*user)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Println(err)
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func newSession(w http.ResponseWriter, r *http.Request, creds Credentials) {
	if err := auth(creds); err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("Invalid credentials"))
		return
	}
	sessionToken, err := uuid.NewV4()
	if err != nil {
		log.Println("Failed to generate session token")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sessionTokenStr := sessionToken.String()
	user := GetUser(creds.Username)
	if err := sessionCache.Put(sessionTokenStr, &user); err != nil {
		log.Println("Failed to store session token in sessionCache")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "session_token",
		Value:    sessionTokenStr,
		Path:     "/",
		Expires:  time.Now().Add(1800 * time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

// GetSession credit to https://www.sohamkamani.com/blog/2018/03/25/golang-session-authentication/
func GetSession(w http.ResponseWriter, r *http.Request) *UserSession {
	c, err := r.Cookie("session_token")
	if err != nil {
		if err == http.ErrNoCookie {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Missing session_token"))
			return nil
		}
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	user, err := sessionCache.Get(c.Value)
	if err != nil || user == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return nil
	}
	return user
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// WriteHeader and record the status for instrumentation
func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// SessionResponse serializable struct to send client's session
type SessionResponse UserSession

// rateLimiterMiddleware handles the request by first blocking until the rate
// limiter says it is acceptable to proceed.
func rateLimiterMiddleware(handler http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-rateLimiter:
			handler.ServeHTTP(w, r)
		case <-time.After(maxTimeToWaitForRateLimiter):
			// TODO once we add per-session rate limiting we should consider a
			// different status code for this global rate limiting.
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}
}

// prometheusMiddleware handles the request by passing it to the real
// handler and creating time series with the request details
func prometheusMiddleware(routeLabel string, handler http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := statusWriter{ResponseWriter: w, status: http.StatusOK}
		handler.ServeHTTP(&sw, r)
		duration := time.Since(start)
		serverResponseMetric.WithLabelValues(
			routeLabel, r.Method, fmt.Sprintf("%d", sw.status)).Inc()
		serverResponseDurationMetric.WithLabelValues(routeLabel, r.Method,
			fmt.Sprintf("%d", sw.status)).Observe(duration.Seconds())
	}
}

