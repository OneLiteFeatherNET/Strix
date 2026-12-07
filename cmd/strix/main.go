// Command strix runs the Strix service. With the argument "suppress" it runs the operator command
// that removes one address from the store (see internal/app).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/OneLiteFeatherNET/Strix/internal/app"
	"github.com/OneLiteFeatherNET/Strix/internal/clock"
	"github.com/OneLiteFeatherNET/Strix/internal/config"
	"github.com/OneLiteFeatherNET/Strix/internal/loki"
	"github.com/OneLiteFeatherNET/Strix/internal/opnsense"
	"github.com/OneLiteFeatherNET/Strix/internal/prom"
	"github.com/OneLiteFeatherNET/Strix/internal/ratelimit"
	"github.com/OneLiteFeatherNET/Strix/internal/stats"
	"github.com/OneLiteFeatherNET/Strix/internal/store/migrate"
	"github.com/OneLiteFeatherNET/Strix/internal/store/postgres"
)

// version is the release version. The Dockerfile sets it with -X main.version=...
var version = "dev"

// suppressCommand is the argument that selects the operator command.
const suppressCommand = "suppress"

// banCommand and unbanCommand are the arguments that select the firewall ban operator commands.
const (
	banCommand   = "ban"
	unbanCommand = "unban"
)

// errOpenPool is returned instead of the pool error, which can carry the database URL.
var errOpenPool = errors.New("database pool could not be created")

// errOpenFirewall is returned when the firewall client cannot be built. It never carries the settings.
var errOpenFirewall = errors.New("firewall client could not be created")

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, logger, os.Args[1:], os.LookupEnv, os.Stdout)
	stop()
	os.Exit(code)
}

// run dispatches the command line and returns the exit code: 0 on success, 1 on any error. args are
// the arguments after the program name.
func run(ctx context.Context, logger *slog.Logger, args []string, lookup func(string) (string, bool), stdout io.Writer) int {
	if len(args) > 0 && args[0] == suppressCommand {
		return runSuppress(ctx, logger, args[1:], lookup, stdout)
	}
	if len(args) > 0 && (args[0] == banCommand || args[0] == unbanCommand) {
		return runBan(ctx, logger, args, lookup, stdout)
	}
	return runServe(ctx, logger, lookup)
}

// runServe reads the configuration, then serves until the context ends.
func runServe(ctx context.Context, logger *slog.Logger, lookup func(string) (string, bool)) int {
	cfg, err := config.Load(lookup)
	if err != nil {
		// The configuration error names the variable and never its value.
		logger.Error("invalid configuration", "error", err.Error())
		return 1
	}
	logger.Info("starting", "version", version)
	startupWarnings(logger, cfg)
	if err := serve(ctx, logger, cfg); err != nil {
		logger.Error("service stopped with an error", "error", err.Error())
		return 1
	}
	return 0
}

// serve builds the production collaborators from cfg and runs the service. The pool connects on
// first use, so the migrations retry while the database is unreachable.
func serve(ctx context.Context, logger *slog.Logger, cfg config.Config) error {
	// The location database is opened before anything listens, so a missing file stops the start.
	loc, err := openLocator(cfg.GeoIPCityPath, openCityDB)
	if err != nil {
		return err
	}
	defer closeLocator(loc)

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return errOpenPool
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		pool.Close()
		return fmt.Errorf("listen: %w", err)
	}

	clk := clock.System{}
	st := postgres.New(pool)
	var rl *app.RateLimit
	if cfg.RateLimit.Enabled {
		fw, err := newFirewall(cfg.RateLimit)
		if err != nil {
			ln.Close()
			pool.Close()
			return err
		}
		rl = &app.RateLimit{
			Firewall: fw,
			Ledger:   st,
			Policy:   cfg.RateLimit.Policy,
			Interval: cfg.RateLimit.PollInterval,
			Metrics:  &ratelimit.Metrics{},
		}
	}
	return app.Serve(ctx, app.Deps{
		Listener: ln,
		Store:    st,
		Stats: &stats.Service{
			Prom:             prom.NewClient(cfg.MimirURL, nil),
			Unique:           st,
			Job:              cfg.Job,
			Clock:            clk,
			Traffic:          st,
			RateLimitEnabled: cfg.RateLimit.Enabled,
			LinkCapacityBPS:  cfg.LinkCapacityBitsPerSecond,
		},
		RateLimit:        rl,
		Migrate:          func(ctx context.Context) error { return migrate.Up(ctx, pool) },
		Leader:           postgres.NewLeader(cfg.DatabaseURL),
		Loki:             loki.NewClient(cfg.LokiURL, nil),
		ClosePool:        pool.Close,
		Job:              cfg.Job,
		IngestInterval:   cfg.IngestInterval,
		AllowedOrigins:   cfg.AllowedOrigins,
		Notify:           postgres.NewNotifySource(cfg.DatabaseURL),
		Geo:              loc,
		GeoBackfillBatch: cfg.GeoBackfillBatch,
		StreamMax:        cfg.StreamMax,
		StreamMaxPerIP:   cfg.StreamMaxPerIP,
		TrustedProxies:   cfg.TrustedProxies,
		Clock:            clk,
		Logger:           logger,
	})
}

// runSuppress reads the database URL and runs the operator command with args.
func runSuppress(ctx context.Context, logger *slog.Logger, args []string, lookup func(string) (string, bool), stdout io.Writer) int {
	databaseURL, err := config.LoadDatabaseURL(lookup)
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 1
	}
	if err := app.RunSuppress(ctx, databaseURL, args, stdout, openStore); err != nil {
		logger.Error("suppress failed", "error", err.Error())
		return 1
	}
	return 0
}

// openStore opens the pool of the operator command. The pool connects on first use.
func openStore(ctx context.Context, databaseURL string) (app.Suppressor, func(), error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, nil, errOpenPool
	}
	return postgres.New(pool), pool.Close, nil
}

// startupWarnings logs the settings that deserve the operator's attention at startup. It never logs
// a value.
func startupWarnings(logger *slog.Logger, cfg config.Config) {
	if cfg.RateLimit.Enabled && cfg.RateLimit.InsecureSkipVerify {
		logger.Warn("firewall certificate verification is disabled by configuration")
	}
	if cfg.GeoIPCityPath == "" {
		logGeoDisabled(logger)
	}
}

// newFirewall returns the client of the firewall alias utility for the rate-limit configuration.
func newFirewall(rl config.RateLimit) (*opnsense.Client, error) {
	client, err := opnsense.New(opnsense.Config{
		BaseURL:            rl.URL,
		Alias:              rl.Alias,
		APIKey:             rl.APIKey,
		APISecret:          rl.APISecret,
		CAFile:             rl.CAFile,
		InsecureSkipVerify: rl.InsecureSkipVerify,
	})
	if err != nil {
		return nil, errOpenFirewall
	}
	return client, nil
}

// runBan runs `strix ban` or `strix unban` with args. It needs the database and the firewall; without
// the firewall configuration it changes nothing.
func runBan(ctx context.Context, logger *slog.Logger, args []string, lookup func(string) (string, bool), stdout io.Writer) int {
	op, err := config.LoadOperator(lookup)
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 1
	}
	if !op.RateLimit.Enabled {
		logger.Error("ban commands need the firewall configuration", "variable", "STRIX_OPNSENSE_URL")
		return 1
	}
	fw, err := newFirewall(op.RateLimit)
	if err != nil {
		logger.Error("ban command failed", "error", err.Error())
		return 1
	}
	pool, err := pgxpool.New(ctx, op.DatabaseURL)
	if err != nil {
		logger.Error("ban command failed", "error", errOpenPool.Error())
		return 1
	}
	defer pool.Close()

	deps := app.BanDeps{
		Ledger:   postgres.New(pool),
		Firewall: fw,
		Policy:   op.RateLimit.Policy,
		Clock:    clock.System{},
	}
	if err := app.RunBan(ctx, deps, args, stdout); err != nil {
		logger.Error("ban command failed", "error", err.Error())
		return 1
	}
	return 0
}
