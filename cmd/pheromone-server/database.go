package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/storage/postgres"
)

// databaseURLEnv overrides server.database.url, so the password can stay out
// of configuration files.
const databaseURLEnv = "PHEROMONE_DATABASE_URL"

// openDatabase connects to PostgreSQL when a database URL is configured and
// applies migrations. It returns nil (in-memory mode) when none is.
func openDatabase(ctx context.Context, cfg *config.ServerConfig, log *slog.Logger) (*postgres.Store, error) {
	url := cfg.Server.Database.URL
	if env := os.Getenv(databaseURLEnv); env != "" {
		url = env
	}
	if url == "" {
		log.Warn("no database configured (server.database.url or " + databaseURLEnv + "): " +
			"state is kept in memory and lost on restart")
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	st, err := postgres.Open(ctx, url, cfg.Server.Database.MaxConns)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	log.Info("connected to PostgreSQL; server state is persisted")
	return st, nil
}

// initState connects the server to its database, if one is configured, and
// loads its state (seeding demo data when asked). It returns the enrolment
// store (nil in memory mode) and a function that closes the database.
func initState(ctx context.Context, cfg *config.ServerConfig, srv *api.Server, seedDemo bool, log *slog.Logger) (enroll.Store, func(), error) {
	db, err := openDatabase(ctx, cfg, log)
	if err != nil {
		return nil, nil, err
	}
	closeDB := func() {}
	var enrollStore enroll.Store
	if db != nil {
		closeDB = db.Close
		srv.SetStore(db)
		enrollStore = db
	}
	if err := srv.Init(ctx, seedDemo); err != nil {
		closeDB()
		return nil, nil, fmt.Errorf("load server state: %w", err)
	}
	return enrollStore, closeDB, nil
}
