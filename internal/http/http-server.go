package http

import (
	"log/slog"
	"mime"
	"net/http"
	"os"
	"strconv"
	"time"

	"amavis442/nostr-reader/internal/db"
	domain "amavis442/nostr-reader/internal/domain"
	wrapper "amavis442/nostr-reader/internal/nostr"

	"github.com/go-chi/chi"
)

// ServerConfig holds the HTTP server settings from config.json.
type ServerConfig struct {
	Port int64 `json:"port"`
	// AllowedIPs lists client IPs (besides loopback) that may reach the API.
	// Empty means loopback-only.
	AllowedIPs []string `json:"allowed_ips"`
	// AllowedOrigins lists the CORS origins permitted to call the API. Empty
	// falls back to localhost origins.
	AllowedOrigins []string `json:"allowed_origins"`
}

// Server serves the API: it builds the router with the controller's
// routes and listens on Server.Port. DevMode is set by the -dev flag.
type Server struct {
	DevMode    bool
	Server     *ServerConfig
	Database   *db.Storage
	Nostr      *wrapper.Wrapper
	Router     *chi.Mux
	MaxNoteAge *domain.MaxNoteAge
}

// Routes builds the router with all API routes for c and stores it in
// s.Router. port is used for the Swagger UI's doc.json URL.
func (s *Server) Routes(c *Controller, port string) {
	s.Router = routes(c, port, s.Server)
}

// @title Nostr Reader API
// @version 1.0
// @description Nostr Reader Api.
// @termsOfService http://swaggerouter.io/terms/

// @contact.name API Support
// @contact.url http://www.swaggerouter.io/support
// @contact.email support@swaggerouter.io

// @license.name Apache 2.0
// @license.url http://www.apache.org/licenses/LICENSE-2.0.html

// @host localhost:8080
// @BasePath /

// Timeouts of the API server. They limit slow clients (reading the request
// headers, idle keep-alive connections) without cutting off long handlers.
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
)

// Start builds a Controller from the server's database, nostr wrapper and max
// note age, sets up the routes and serves the API on the configured port
// (8080 when none is set), with the timeouts above. It blocks while serving and exits the process when
// the server cannot be started.
func (s *Server) Start() {
	var c Controller
	c.Pubkey = s.Nostr.Cfg.PubKey
	c.Db = s.Database
	c.Nostr = s.Nostr
	c.MaxNoteAge = s.MaxNoteAge

	port := "8080"
	if s.Server.Port > 0 {
		port = strconv.FormatInt(s.Server.Port, 10)
	}

	s.Routes(&c, port)
	// router := routes(&c, port)

	// Windows may be missing this
	if err := mime.AddExtensionType(".js", "application/javascript"); err != nil {
		slog.Warn("cannot register mime type for .js", "error", err.Error())
	}

	slog.Info("Server running: http://localhost:" + port)

	srv := &http.Server{
		Addr:    ":" + port,
		Handler: s.Router,
		// No ReadTimeout or WriteTimeout: handlers may run up to two minutes.
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
	err := srv.ListenAndServe()
	if err != nil {
		slog.Error("could not start http server", "port", port, "error", err)
		os.Exit(1)
	}
}
