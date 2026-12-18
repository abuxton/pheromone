package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/metrics"
	"github.com/abuxton/pheromone/internal/skill"
	uiassets "github.com/abuxton/pheromone/ui"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Server is the Pheromone HTTP management UI and REST API server.
type Server struct {
	// enrollment serves the /api/v1/enrollment endpoints; nil when agent
	// enrolment is disabled. Set once with SetEnrollment before serving.
	enrollment     *enroll.Manager
	enrollTokenTTL time.Duration

	// store persists state (FEAT-2); nil means in-memory mode. Set once with
	// SetStore before Init.
	store Store
	// wmu serialises changes to stored state, so each change is written to
	// the Store and then applied to the maps in the same order. Readers only
	// take mu.
	wmu sync.Mutex
	// lastSeenSaved is when each agent's last_seen was last written to the
	// Store (guarded by wmu).
	lastSeenSaved map[string]time.Time
	// configUsers are the users from the configuration file (lowercase
	// usernames); they take precedence over stored users.
	configUsers map[string]struct{}

	cfg       config.UIConfig
	log       *slog.Logger
	logLevel  *slog.LevelVar
	httpSrv   *http.Server
	startTime time.Time
	// ready is set to true by Seed() once demo/startup data has been loaded.
	// In the current architecture Seed is called before ListenAndServe, so the
	// server is always ready by the time the listener starts. The field is kept
	// atomic to safely handle future architectures where seeding happens
	// concurrently with the listener starting.
	ready atomic.Bool

	mu          sync.RWMutex
	users       map[string]*config.UIUser // keyed by lowercase username
	agents      map[string]*Agent
	twins       map[string]*Twin
	skills      map[string]*Skill
	groups      map[string]*Group
	changesets  map[string]*Changeset
	connections map[string]*Connection
	apiKeys     map[string]*apiKeyRecord // keyed by key ID
	auditLog    []*AuditEntry

	// trustedProxies are the peers whose X-Forwarded-For header is believed
	// (ui.trusted_proxies). Empty means the header is ignored.
	trustedProxies []netip.Prefix

	// traceStore holds the per-agent reasoning trace ring buffer (ADR-019).
	traceStore *skill.TraceStore

	// SSE subscribers: each connected /api/v1/events client has a buffered channel.
	eventMu      sync.RWMutex
	eventClients map[chan []byte]struct{}

	// Per-IP rate limit state for this server instance.
	rateLimiters sync.Map // map[string]*ipRateLimiter
}

// New creates a new API Server with the given UIConfig and logger.
// Call Seed to populate demo data and ListenAndServe to start accepting requests.
//
// If log is nil, the server builds a default JSON logger that writes to stderr
// with its minimum level wired to the server's slog.LevelVar. This means that
// POST /api/v1/admin/log-level will immediately affect what the server emits
// without a restart.
//
// If a pre-built logger is supplied, it is used as-is and the caller is
// responsible for wiring LogLevelVar() into that logger's handler options if
// runtime level control is required.
func New(cfg config.UIConfig, log *slog.Logger) *Server {
	lv := new(slog.LevelVar) // default level is Info
	if log == nil {
		log = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
	}
	s := &Server{
		cfg:          cfg,
		log:          log,
		logLevel:     lv,
		startTime:    time.Now(),
		users:        make(map[string]*config.UIUser),
		agents:       make(map[string]*Agent),
		twins:        make(map[string]*Twin),
		skills:       make(map[string]*Skill),
		groups:       make(map[string]*Group),
		changesets:   make(map[string]*Changeset),
		connections:  make(map[string]*Connection),
		apiKeys:      make(map[string]*apiKeyRecord),
		eventClients: make(map[chan []byte]struct{}),

		lastSeenSaved: make(map[string]time.Time),
		configUsers:   make(map[string]struct{}),
		traceStore:    skill.NewTraceStore(100),
	}

	// Invalid entries are rejected by config.ValidateUIConfig at load time; if
	// one slips through (e.g. a programmatic config), it is skipped and logged.
	proxies, err := config.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		log.Warn("ignoring invalid ui.trusted_proxies entries", "error", err)
	}
	s.trustedProxies = proxies

	// Index configured users by lowercase username.
	for i := range cfg.Users {
		u := cfg.Users[i]
		s.users[strings.ToLower(u.Username)] = &u
		s.configUsers[strings.ToLower(u.Username)] = struct{}{}
	}

	return s
}

// LogLevelVar returns the slog.LevelVar that controls this server's log level.
// Pass this to slog.HandlerOptions.Level when constructing the logger so that
// POST /api/v1/admin/log-level can change the level at runtime without a restart.
func (s *Server) LogLevelVar() *slog.LevelVar {
	return s.logLevel
}

// Seed populates the server with example data so the UI is immediately useful.
// In production this data would come from the agent registry and twin store.
func (s *Server) Seed() {
	now := time.Now().UTC()

	// Skills
	skills := []*Skill{
		{Name: "digital-twin", Version: "1.0.0", MinTwinLevel: "os", Description: "Read, update, and apply twin state to the system", AgentCount: 3},
		{Name: "metrics", Version: "1.0.0", MinTwinLevel: "workload", Description: "Collect and emit observability metrics", AgentCount: 4},
		{Name: "config-enforce", Version: "1.0.0", MinTwinLevel: "os", Description: "Apply configuration changes and validate compliance", AgentCount: 2},
		{Name: "nginx-monitor", Version: "1.0.0", MinTwinLevel: "workload", Description: "Monitor Nginx service state", AgentCount: 1},
		{Name: "postgresql-monitor", Version: "1.0.0", MinTwinLevel: "workload", Description: "PostgreSQL health checks", AgentCount: 1},
	}
	for _, sk := range skills {
		s.skills[sk.Name] = sk
	}

	// Agents
	agents := []*Agent{
		{
			ID: "agent-os-01", Name: "web-server-01", Type: "os", Status: "online",
			Hostname: "web-server-01.internal", TwinIDs: []string{"twin-os-01"},
			Skills: []string{"digital-twin", "metrics", "config-enforce"},
			Identities: []AgentIdentity{
				{Type: "tls-cert", Value: "CN=web-server-01", Label: "mTLS"},
			},
			LastSeen: now.Add(-5 * time.Second), RegisteredAt: now.Add(-72 * time.Hour),
			Metadata: map[string]string{"env": "production", "region": "us-east-1"},
		},
		{
			ID: "agent-os-02", Name: "db-server-01", Type: "os", Status: "online",
			Hostname: "db-server-01.internal", TwinIDs: []string{"twin-os-02"},
			Skills: []string{"digital-twin", "metrics", "config-enforce"},
			Identities: []AgentIdentity{
				{Type: "tls-cert", Value: "CN=db-server-01", Label: "mTLS"},
			},
			LastSeen: now.Add(-12 * time.Second), RegisteredAt: now.Add(-72 * time.Hour),
			Metadata: map[string]string{"env": "production", "region": "us-east-1"},
		},
		{
			ID: "agent-wl-01", Name: "nginx-agent-01", Type: "workload", Status: "online",
			Hostname: "web-server-01.internal", TwinIDs: []string{"twin-wl-01"},
			Skills: []string{"nginx-monitor", "metrics"},
			Identities: []AgentIdentity{
				{Type: "api-key", Value: "ak_•••••••1a2b", Label: "Nginx Agent Key"},
			},
			LastSeen: now.Add(-2 * time.Second), RegisteredAt: now.Add(-48 * time.Hour),
			Metadata: map[string]string{"env": "production", "service": "nginx"},
		},
		{
			ID: "agent-wl-02", Name: "pg-agent-01", Type: "workload", Status: "stale",
			Hostname: "db-server-01.internal", TwinIDs: []string{"twin-wl-02"},
			Skills: []string{"postgresql-monitor", "metrics"},
			Identities: []AgentIdentity{
				{Type: "api-key", Value: "ak_•••••••3c4d", Label: "PG Agent Key"},
			},
			LastSeen: now.Add(-5 * time.Minute), RegisteredAt: now.Add(-48 * time.Hour),
			Metadata: map[string]string{"env": "production", "service": "postgresql"},
		},
	}
	for _, a := range agents {
		s.agents[a.ID] = a
	}

	// Twins
	twins := []*Twin{
		{
			ID: "twin-os-01", Name: "web-server-01 OS", Type: "os", State: "active",
			AgentID: "agent-os-01", ConfigVersion: 5,
			LastHeartbeat: now.Add(-5 * time.Second),
			Metadata:      map[string]string{"env": "production", "region": "us-east-1"},
			ActualState:   map[string]interface{}{"os": "Ubuntu 24.04", "kernel": "6.8.0-50-generic", "uptime_hours": 720, "cpu_cores": 8, "memory_gb": 32},
			DesiredState:  map[string]interface{}{"os": "Ubuntu 24.04", "kernel": "6.8.0-50-generic", "cpu_cores": 8, "memory_gb": 32},
			CreatedAt:     now.Add(-72 * time.Hour), UpdatedAt: now.Add(-5 * time.Second),
		},
		{
			ID: "twin-os-02", Name: "db-server-01 OS", Type: "os", State: "active",
			AgentID: "agent-os-02", ConfigVersion: 3,
			LastHeartbeat: now.Add(-12 * time.Second),
			Metadata:      map[string]string{"env": "production", "region": "us-east-1"},
			ActualState:   map[string]interface{}{"os": "Debian 12", "kernel": "6.1.0-27-amd64", "uptime_hours": 500, "cpu_cores": 16, "memory_gb": 64},
			DesiredState:  map[string]interface{}{"os": "Debian 12", "kernel": "6.1.0-28-amd64", "cpu_cores": 16, "memory_gb": 64},
			CreatedAt:     now.Add(-72 * time.Hour), UpdatedAt: now.Add(-12 * time.Second),
		},
		{
			ID: "twin-wl-01", Name: "nginx-service", Type: "workload", State: "active",
			AgentID: "agent-wl-01", ConfigVersion: 12,
			LastHeartbeat: now.Add(-2 * time.Second),
			Metadata:      map[string]string{"env": "production", "service": "nginx"},
			ActualState:   map[string]interface{}{"nginx_version": "1.24.0", "worker_processes": "4", "connections_active": 128, "status": "running"},
			DesiredState:  map[string]interface{}{"nginx_version": "1.24.0", "worker_processes": "4", "status": "running"},
			CreatedAt:     now.Add(-48 * time.Hour), UpdatedAt: now.Add(-2 * time.Second),
		},
		{
			ID: "twin-wl-02", Name: "postgresql-service", Type: "workload", State: "stale",
			AgentID: "agent-wl-02", ConfigVersion: 7,
			LastHeartbeat: now.Add(-5 * time.Minute),
			Metadata:      map[string]string{"env": "production", "service": "postgresql"},
			ActualState:   map[string]interface{}{"pg_version": "16.4", "max_connections": "200", "status": "degraded"},
			DesiredState:  map[string]interface{}{"pg_version": "16.4", "max_connections": "200", "status": "running"},
			CreatedAt:     now.Add(-48 * time.Hour), UpdatedAt: now.Add(-5 * time.Minute),
		},
	}
	for _, t := range twins {
		s.twins[t.ID] = t
	}

	// Changesets
	applied := now.Add(-1 * time.Hour)
	changesets := []*Changeset{
		{
			ID: "cs-001", TwinID: "twin-os-02", AgentID: "agent-os-02",
			Type: "config", Status: "pending",
			Changes: []FieldChange{
				{Field: "kernel", OldValue: "6.1.0-27-amd64", NewValue: "6.1.0-28-amd64"},
			},
			CreatedAt: now.Add(-10 * time.Minute),
		},
		{
			ID: "cs-002", TwinID: "twin-wl-02", AgentID: "agent-wl-02",
			Type: "state", Status: "pending",
			Changes: []FieldChange{
				{Field: "status", OldValue: "degraded", NewValue: "running"},
				{Field: "max_connections", OldValue: "200", NewValue: "300"},
			},
			CreatedAt: now.Add(-4 * time.Minute),
		},
		{
			ID: "cs-003", TwinID: "twin-os-01", AgentID: "agent-os-01",
			Type: "config", Status: "applied",
			Changes: []FieldChange{
				{Field: "nginx_version", OldValue: "1.22.0", NewValue: "1.24.0"},
			},
			ApprovedBy: "admin",
			AppliedAt:  &applied,
			CreatedAt:  now.Add(-2 * time.Hour),
		},
	}
	for _, c := range changesets {
		s.changesets[c.ID] = c
	}

	// Groups
	groups := []*Group{
		{
			ID: "grp-001", Name: "Production Servers", Type: "infrastructure",
			Description:   "All production infrastructure nodes",
			Members:       []string{"web-server-01.internal", "db-server-01.internal"},
			TwinNamespace: "prod",
			CreatedAt:     now.Add(-72 * time.Hour), UpdatedAt: now.Add(-72 * time.Hour),
		},
		{
			ID: "grp-002", Name: "OS Agents", Type: "agents",
			Description:   "All OS-level agents",
			Members:       []string{"agent-os-01", "agent-os-02"},
			TwinNamespace: "prod",
			CreatedAt:     now.Add(-72 * time.Hour), UpdatedAt: now.Add(-72 * time.Hour),
		},
		{
			ID: "grp-003", Name: "Workload Twins", Type: "twins",
			Description:   "All workload-level digital twins",
			Members:       []string{"twin-wl-01", "twin-wl-02"},
			TwinNamespace: "prod",
			CreatedAt:     now.Add(-48 * time.Hour), UpdatedAt: now.Add(-48 * time.Hour),
		},
	}
	for _, g := range groups {
		s.groups[g.ID] = g
	}

	// Connections
	connections := []*Connection{
		{ID: "conn-001", AgentID: "agent-os-01", TwinID: "twin-os-01", Status: "connected", Since: now.Add(-72 * time.Hour), LastSync: now.Add(-5 * time.Second)},
		{ID: "conn-002", AgentID: "agent-os-02", TwinID: "twin-os-02", Status: "connected", Since: now.Add(-72 * time.Hour), LastSync: now.Add(-12 * time.Second)},
		{ID: "conn-003", AgentID: "agent-wl-01", TwinID: "twin-wl-01", Status: "connected", Since: now.Add(-48 * time.Hour), LastSync: now.Add(-2 * time.Second)},
		{ID: "conn-004", AgentID: "agent-wl-02", TwinID: "twin-wl-02", Status: "disconnected", Since: now.Add(-48 * time.Hour), LastSync: now.Add(-5 * time.Minute)},
	}
	for _, c := range connections {
		s.connections[c.ID] = c
	}

	s.seedDemoTraces(now)

	// Update Prometheus gauges to reflect seeded state.
	s.syncMetrics()

	s.ready.Store(true)
}

// seedDemoTraces emits demo reasoning traces for ADR-019 observability.
func (s *Server) seedDemoTraces(now time.Time) {
	seedTraces := []skill.ReasonerTrace{
		{
			Timestamp:  now.Add(-4 * time.Minute),
			AgentID:    "agent-os-01",
			Reasoner:   "rule-based",
			Input:      skill.TraceInput{TwinID: "twin-os-01", HasDrift: false},
			Actions:    []string{},
			Outcome:    "no-drift",
			DurationMs: 0,
		},
		{
			Timestamp:  now.Add(-3 * time.Minute),
			AgentID:    "agent-os-01",
			Reasoner:   "rule-based",
			Input:      skill.TraceInput{TwinID: "twin-os-01", HasDrift: false},
			Actions:    []string{},
			Outcome:    "no-drift",
			DurationMs: 0,
		},
		{
			Timestamp:  now.Add(-2 * time.Minute),
			AgentID:    "agent-os-01",
			Reasoner:   "rule-based",
			Input:      skill.TraceInput{TwinID: "twin-os-01", HasDrift: false},
			Actions:    []string{},
			Outcome:    "no-drift",
			DurationMs: 0,
		},
		{
			Timestamp: now.Add(-10 * time.Minute),
			AgentID:   "agent-os-02",
			Reasoner:  "rule-based",
			Input: skill.TraceInput{
				TwinID:        "twin-os-02",
				HasDrift:      true,
				DriftedFields: []string{"kernel"},
			},
			Actions:    []string{"apply-config"},
			Outcome:    "actions-planned",
			DurationMs: 0,
		},
		{
			Timestamp: now.Add(-5 * time.Minute),
			AgentID:   "agent-os-02",
			Reasoner:  "rule-based",
			Input: skill.TraceInput{
				TwinID:        "twin-os-02",
				HasDrift:      true,
				DriftedFields: []string{"kernel"},
			},
			Actions:    []string{"apply-config"},
			Outcome:    "actions-planned",
			DurationMs: 0,
		},
		{
			Timestamp: now.Add(-4 * time.Minute),
			AgentID:   "agent-wl-02",
			Reasoner:  "rule-based",
			Input: skill.TraceInput{
				TwinID:        "twin-wl-02",
				HasDrift:      true,
				DriftedFields: []string{"status", "max_connections"},
			},
			Actions:    []string{"apply-config"},
			Outcome:    "actions-planned",
			DurationMs: 0,
		},
	}
	for _, tr := range seedTraces {
		s.traceStore.Emit(tr)
	}
}

// syncMetrics updates the Prometheus gauges from the current in-memory state.
// It must be called with at least a read lock held, or when no concurrent
// mutations are occurring (e.g. during Seed before the server is live).
func (s *Server) syncMetrics() {
	// Reset all known status label values to zero before recomputing, so that
	// statuses that are no longer present do not retain stale non-zero values.
	for _, status := range []string{"online", "offline", "stale", "unknown"} {
		metrics.AgentsTotal.WithLabelValues(status).Set(0)
	}
	// Count agents by current status and set the gauge.
	for _, a := range s.agents {
		metrics.AgentsTotal.WithLabelValues(a.Status).Add(1)
	}
	metrics.TwinsTotal.Set(float64(len(s.twins)))
}

// apiKeyRecord is the internal representation of an API key.
// The KeyHash stores a bcrypt hash of the raw key; the raw key is only
// available when the key is first created.
type apiKeyRecord struct {
	APIKey
	KeyHash string
}

// addAuditEntry records an audit entry: in the Store when there is one, and in
// memory (the newest maxAuditInMemory). A failed write is logged; the action
// being audited has already happened. It is safe to call concurrently.
func (s *Server) addAuditEntry(userID, role, operation, resourceID, remoteAddr, result, message string) {
	id, _ := randomHex(8)
	entry := &AuditEntry{
		ID:         id,
		Timestamp:  time.Now().UTC(),
		UserID:     userID,
		Role:       role,
		Operation:  operation,
		ResourceID: resourceID,
		RemoteAddr: remoteAddr,
		Result:     result,
		Message:    message,
	}
	_ = s.persist(func(ctx context.Context, st Store) error { return st.AppendAudit(ctx, *entry) })
	s.mu.Lock()
	s.auditLog = append(s.auditLog, entry)
	s.trimAuditLocked()
	s.mu.Unlock()
	s.log.Info("audit",
		"user", userID, "role", role,
		"op", operation, "resource", resourceID,
		"result", result,
	)
}

// broadcast sends an Event to all active SSE subscribers.
// It is safe to call concurrently.
func (s *Server) broadcast(evt Event) {
	data, err := json.Marshal(evt)
	if err != nil {
		s.log.Warn("broadcast: marshal event failed", "error", err)
		return
	}
	// SSE frame: "data: <json>\n\n"
	frame := append([]byte("data: "), data...)
	frame = append(frame, '\n', '\n')

	s.eventMu.RLock()
	defer s.eventMu.RUnlock()
	for ch := range s.eventClients {
		// Non-blocking send; drop the frame if the client is slow.
		select {
		case ch <- frame:
		default:
		}
	}
}

// buildTLSConfig constructs a *tls.Config from the UI TLS configuration.
// Returns nil, nil when TLS is disabled.
func (s *Server) buildTLSConfig() (*tls.Config, error) {
	t := s.cfg.TLS
	if !t.Enabled {
		return nil, nil
	}

	cert, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS cert/key: %w", err)
	}

	tc := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}

	if t.UseOSCertStore {
		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("load system cert pool: %w", err)
		}
		tc.ClientCAs = pool
		tc.ClientAuth = tls.VerifyClientCertIfGiven
	} else if t.CABundleFile != "" {
		pem, err := os.ReadFile(t.CABundleFile)
		if err != nil {
			return nil, fmt.Errorf("read CA bundle %s: %w", t.CABundleFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no valid certificates found in CA bundle %s", t.CABundleFile)
		}
		tc.ClientCAs = pool
		tc.ClientAuth = tls.VerifyClientCertIfGiven
	}

	return tc, nil
}

// ListenAndServe starts the HTTP (or HTTPS) server on the configured address and port.
// It blocks until the context is cancelled or a fatal error occurs.
func (s *Server) ListenAndServe(ctx context.Context) error {
	addr := fmt.Sprintf("%s:%d", s.cfg.Address, s.cfg.Port)
	if s.cfg.Address == "" {
		addr = fmt.Sprintf(":%d", s.cfg.Port)
	}

	// Start the rate-limit eviction goroutine once per server lifetime.
	s.startRateLimitEviction(ctx)

	handler := s.Handler()

	tlsConfig, err := s.buildTLSConfig()
	if err != nil {
		return fmt.Errorf("TLS config: %w", err)
	}

	s.httpSrv = &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
		TLSConfig:    tlsConfig,
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	scheme := "http"
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
		scheme = "https"
	}

	s.log.Info("pheromone UI server listening", "addr", addr, "scheme", scheme)

	errCh := make(chan error, 1)
	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return fmt.Errorf("server shutdown: %w", s.httpSrv.Shutdown(shutCtx))
	case err := <-errCh:
		return err
	}
}

// registerRoutes wires all API and UI routes to the mux.
func (s *Server) registerRoutes(mux *http.ServeMux) {
	// k8s-compatible health probes (no authentication required).
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)

	// Prometheus metrics scrape endpoint (no authentication required so that
	// Prometheus can scrape without credentials; restrict via network policy).
	mux.Handle("/metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))

	// API routes
	mux.HandleFunc("/api/v1/health", s.handleHealth)
	mux.HandleFunc("/api/v1/stats", s.handleStats)
	mux.HandleFunc("/api/v1/events", s.handleEvents)
	mux.HandleFunc("/api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("/api/v1/auth/logout", s.handleLogout)
	mux.HandleFunc("/api/v1/auth/whoami", s.handleWhoami)
	mux.HandleFunc("/api/v1/agents", s.handleAgents)
	mux.HandleFunc("/api/v1/agents/", s.handleAgent)
	mux.HandleFunc("/api/v1/twins", s.handleTwins)
	mux.HandleFunc("/api/v1/twins/", s.routeTwin)
	mux.HandleFunc("/api/v1/skills", s.handleSkills)
	// Groups hold membership and twin-namespace data for access control
	// (ADR-015): any authenticated role may read them, only admins may change them.
	mux.HandleFunc("/api/v1/groups", requireRoleForWrite("admin", http.HandlerFunc(s.handleGroups)).ServeHTTP)
	mux.HandleFunc("/api/v1/groups/", requireRoleForWrite("admin", http.HandlerFunc(s.handleGroup)).ServeHTTP)
	mux.HandleFunc("/api/v1/changesets", s.handleChangesets)
	mux.HandleFunc("/api/v1/changesets/", s.handleChangeset)
	mux.HandleFunc("/api/v1/connections", s.handleConnections)
	mux.HandleFunc("/api/v1/users", adminMiddleware(http.HandlerFunc(s.handleUsers)).ServeHTTP)
	mux.HandleFunc("/api/v1/users/", adminMiddleware(http.HandlerFunc(s.routeUser)).ServeHTTP)
	mux.HandleFunc("/api/v1/audit", adminMiddleware(http.HandlerFunc(s.handleAudit)).ServeHTTP)
	mux.HandleFunc("/api/v1/enrollment/", adminMiddleware(http.HandlerFunc(s.routeEnrollment)).ServeHTTP)
	mux.HandleFunc("/api/v1/admin/log-level", adminMiddleware(http.HandlerFunc(s.handleLogLevel)).ServeHTTP)

	// Embedded UI: serve index.html for all non-API paths.
	mux.Handle("/", http.FileServer(http.FS(uiassets.FS)))
}

// routeTwin dispatches /api/v1/twins/{id} and /api/v1/twins/{id}/changesets
// and /api/v1/twins/{id}/diff (ADR-019).
func (s *Server) routeTwin(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/twins/")
	if strings.HasSuffix(path, "/changesets") {
		s.handleTwinChangesets(w, r)
		return
	}
	if strings.HasSuffix(path, "/diff") {
		s.handleTwinDiff(w, r)
		return
	}
	s.handleTwin(w, r)
}

// Handler returns the server's HTTP handler: the routes behind CORS, request
// IDs, rate limiting, size limits, logging and authentication.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	return s.corsMiddleware(
		requestIDMiddleware(
			s.rateLimitMiddleware(
				requestSizeLimitMiddleware(
					loggingMiddleware(s.log,
						s.authMiddleware(mux),
					),
				),
			),
		),
	)
}
