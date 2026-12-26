package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"traced/internal/adapters/httpapi"
	"traced/internal/adapters/memory"
	postgresadapter "traced/internal/adapters/postgres"
	"traced/internal/adapters/system"
	"traced/internal/app"
	"traced/internal/config"
	"traced/internal/domain"
	"traced/internal/ports"
)

// version is overridden at build time with -ldflags "-X main.version=v2.0.0".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "traced: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	args := os.Args[1:]
	if len(args) > 0 && args[0] != "serve" {
		return runCLI(args)
	}

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	clock := system.Clock{}
	defaultRetention := cfg.WindowSeconds()
	defaultProject := domain.Project{
		ID:               domain.DefaultProjectID,
		TenantID:         domain.DefaultTenantID,
		TenantName:       "Default",
		Name:             "Default",
		Slug:             "default",
		RetentionSeconds: &defaultRetention,
		Role:             domain.RoleOwner,
	}

	var (
		cleanup    func()
		readiness  func(context.Context) error
		identity   *app.IdentityService
		postgresDB *postgresadapter.Store
	)

	if cfg.DatabaseURL != "" {
		startupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		pool, err := postgresadapter.ParsePool(startupCtx, cfg.DatabaseURL, cfg.DBMaxConns, cfg.DBMinConns)
		if err != nil {
			cancel()
			return err
		}
		if cfg.AutoMigrate {
			applied, err := postgresadapter.Migrate(startupCtx, pool)
			if err != nil {
				cancel()
				pool.Close()
				return err
			}
			if len(applied) > 0 {
				logger.Info("database migrations applied", "count", len(applied))
			}
		}
		cancel()

		postgresDB = postgresadapter.New(pool)
		cleanup = postgresDB.Close
		readiness = postgresDB.Ping
		identity = app.NewIdentityService(postgresDB, clock, app.IdentityOptions{
			SessionTTL: cfg.SessionTTL,
			BcryptCost: cfg.BcryptCost,
		})

		if cfg.AuthEnabled {
			if cfg.BootstrapEmail != "" {
				bootCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				result, err := identity.BootstrapAdmin(bootCtx, domain.BootstrapAdmin{
					Email:    cfg.BootstrapEmail,
					Password: cfg.BootstrapPassword,
					Name:     cfg.BootstrapName,
				})
				cancel()
				if err != nil {
					pool.Close()
					return fmt.Errorf("bootstrap admin: %w", err)
				}
				if result.Created {
					logger.Info("bootstrap admin created",
						"email", result.User.Email,
						"tenant_id", result.Tenant.ID,
						"project_id", result.Project.ID,
					)
				}
			}
		} else {
			ensureCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			project, err := identity.EnsureDefaultProject(ensureCtx, &defaultRetention)
			cancel()
			if err != nil {
				pool.Close()
				return fmt.Errorf("ensure default project: %w", err)
			}
			defaultProject = project
		}
	} else if cfg.AuthEnabled {
		return errors.New("AUTH_ENABLED=true requires DATABASE_URL")
	}

	var traceRepo ports.TraceRepository
	if postgresDB != nil {
		traceRepo = postgresDB
	} else {
		traceRepo = memory.NewStore(memory.DefaultShards)
	}
	if cleanup != nil {
		defer cleanup()
	}

	service := app.NewService(traceRepo, clock)
	options := []httpapi.Option{
		httpapi.WithLogger(logger),
		httpapi.WithDefaultProject(defaultProject),
		httpapi.WithCORSOrigins(cfg.CORSOrigins),
		httpapi.WithCookieSecure(cfg.CookieSecure),
		httpapi.WithSessionTTL(cfg.SessionTTL),
		httpapi.WithMetrics(httpapi.NewMetrics()),
		httpapi.WithVersion(version),
		httpapi.WithAuth(cfg.AuthEnabled, httpapiIdentity(identity)),
	}
	if readiness != nil {
		options = append(options, httpapi.WithReadiness(readiness))
	}
	handler := httpapi.NewHandler(service, options...)

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()

	if postgresDB != nil {
		worker := app.NewRetentionWorker(postgresDB, clock, cfg.RetentionInterval, logger)
		go worker.Run(ctx)
	} else {
		evictor := app.NewEvictor(service, defaultProject, time.Second, logger)
		go evictor.Run(ctx)
	}

	mode := "memory"
	if postgresDB != nil {
		mode = "postgres"
	}
	logger.Info("traced api starting",
		"port", cfg.Port,
		"version", version,
		"storage", mode,
		"auth_enabled", cfg.AuthEnabled,
		"window_minutes", cfg.WindowMinutes,
	)

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	logger.Info("traced api stopped")
	return nil
}

// httpapiIdentity returns nil when identity is nil so the interface value is not a
// non-nil interface wrapping a nil pointer (which would confuse auth handling).
func httpapiIdentity(identity *app.IdentityService) httpapi.Identity {
	if identity == nil {
		return nil
	}
	return identity
}
