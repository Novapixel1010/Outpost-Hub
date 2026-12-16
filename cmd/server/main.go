// Command server runs the Outpost Hub dashboard.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/auth"
	"github.com/novapixel1010/outpost-hub/internal/caddy"
	"github.com/novapixel1010/outpost-hub/internal/config"
	"github.com/novapixel1010/outpost-hub/internal/icons"
	"github.com/novapixel1010/outpost-hub/internal/server"
	"github.com/novapixel1010/outpost-hub/internal/service"
	dashstore "github.com/novapixel1010/outpost-hub/internal/store"
	"golang.org/x/crypto/bcrypt"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

type options struct {
	addr     string
	port     int
	config   string
	caddyAPI string
	debug    bool
	showVer  bool
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "outpost-hub:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "hash-password" {
		return hashPassword(os.Stdin, os.Stdout, os.Stderr)
	}
	opts, err := parseFlags(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if opts.showVer {
		fmt.Println(version)
		return nil
	}

	level := slog.LevelInfo
	if opts.debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	store, err := config.Open(opts.config)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	cfg := store.Get()
	// The Caddy admin address is kept in the database and set in the
	// Admin panel. The flag/env (or else config.toml) seeds it: applied on
	// first start and whenever it changes, not on every start.
	caddySeed := func(c config.Config) string {
		if opts.caddyAPI != "" {
			return opts.caddyAPI
		}
		return c.CaddyAdminURL
	}
	if opts.caddyAPI != "" {
		if _, err := caddy.ParseTarget(opts.caddyAPI); err != nil {
			return fmt.Errorf("--caddy-api / OUTPOST_CADDY_API: %w", err)
		}
	}
	ttl := func(c config.Config) time.Duration { return time.Duration(c.Defaults.RefreshSeconds) * time.Second }

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The dashboard database and uploaded icons live next to config.toml,
	// e.g. /data/dashboard.db and /data/icons.
	dataDir := filepath.Dir(store.Path())
	dbPath := filepath.Join(dataDir, dashstore.FileName)
	_, statErr := os.Stat(dbPath)
	db, err := dashstore.Open(ctx, dbPath, store)
	if err != nil {
		return fmt.Errorf("open dashboard database: %w", err)
	}
	defer db.Close()
	if errors.Is(statErr, os.ErrNotExist) {
		log.Info("created the dashboard database, importing title, groups and services from config.toml", "path", db.Path())
	}
	seedCaddy := func(c config.Config) bool {
		applied, err := db.SeedCaddyAdminURL(ctx, caddySeed(c))
		if err != nil {
			log.Error("caddy admin address", "err", err)
		} else if applied {
			log.Info("caddy admin address set from flag, environment or config.toml", "caddy", db.Get().CaddyAdminURL)
		}
		return applied
	}
	seedCaddy(cfg)
	disc := caddy.NewClient(db.Get().CaddyAdminURL, ttl(cfg))

	iconStore := icons.NewStore(filepath.Join(dataDir, "icons"))
	agg := &service.Aggregator{Store: db, Discoverer: disc, Icons: iconStore}
	passwordHash, passwordSource, err := adminPassword(store, db, log)
	if err != nil {
		return err
	}
	authn := auth.New(passwordHash, auth.DefaultSessionTTL)
	srv, err := server.New(agg, db, store, iconStore, authn, version, log)
	if err != nil {
		return err
	}
	srv.SetPasswordSource(passwordSource)
	srv.SetCaddy(disc)

	// Pick up config edits without a restart: poll the file, and reload on
	// SIGHUP. Services newly listed in config.toml are added to the database.
	go watchConfig(ctx, store, log, func(c config.Config) {
		disc.SetTTL(ttl(c))
		if seedCaddy(c) {
			_ = disc.SetTarget(db.Get().CaddyAdminURL)
		}
		if n, err := db.Sync(ctx); err != nil {
			log.Error("add services from config.toml", "err", err)
		} else if n > 0 {
			log.Info("added services from config.toml", "count", n)
		}
	})

	// The Big Screen's background work (the daily Tandoor pull).
	go srv.Run(ctx)

	httpSrv := &http.Server{
		Addr:              net.JoinHostPort(opts.addr, strconv.Itoa(opts.port)),
		Handler:           srv,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	// Shutdown waits for open requests: end the wall displays' streams.
	httpSrv.RegisterOnShutdown(srv.Shutdown)
	ln, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		return err
	}
	log.Info("outpost hub listening", "addr", ln.Addr().String(), "config", store.Path(), "db", db.Path(), "caddy", disc.Target(), "version", version)

	errc := make(chan error, 1)
	go func() { errc <- httpSrv.Serve(ln) }()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
	}
	return nil
}

func watchConfig(ctx context.Context, store *config.Store, log *slog.Logger, onChange func(config.Config)) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var lastErr string
	for {
		var changed bool
		var err error
		select {
		case <-ctx.Done():
			return
		case <-hup:
			changed, err = true, store.Reload()
		case <-tick.C:
			changed, err = store.ReloadIfChanged()
		}
		switch {
		case err != nil:
			// Keep serving the previous config; log each distinct error once.
			if err.Error() != lastErr {
				log.Error("config reload failed; keeping previous config", "err", err)
				lastErr = err.Error()
			}
		case changed:
			lastErr = ""
			log.Info("config reloaded", "path", store.Path())
			onChange(store.Get())
		}
	}
}

// parseFlags reads flags, falling back to OUTPOST_* environment variables.
func parseFlags(args []string) (options, error) {
	fs := flag.NewFlagSet("outpost-hub", flag.ContinueOnError)
	var o options
	fs.StringVar(&o.addr, "addr", env("OUTPOST_ADDR", ""), "listen address (env OUTPOST_ADDR; empty = all interfaces)")
	port, err := strconv.Atoi(env("OUTPOST_PORT", "8080"))
	if err != nil {
		return o, fmt.Errorf("OUTPOST_PORT: %w", err)
	}
	fs.IntVar(&o.port, "port", port, "HTTP port (env OUTPOST_PORT)")
	fs.StringVar(&o.config, "config", env("OUTPOST_CONFIG", "config.toml"), "path to config.toml, created if missing (env OUTPOST_CONFIG)")
	fs.StringVar(&o.caddyAPI, "caddy-api", env("OUTPOST_CADDY_API", ""), "Caddy admin API, http://host:port or unix:///path.sock; applied on first start and when changed, otherwise the Admin panel's value is kept (env OUTPOST_CADDY_API)")
	fs.BoolVar(&o.debug, "debug", env("OUTPOST_DEBUG", "") != "", "verbose logging (env OUTPOST_DEBUG)")
	fs.BoolVar(&o.showVer, "version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.port < 1 || o.port > 65535 {
		return o, fmt.Errorf("invalid port %d", o.port)
	}
	return o, nil
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

// adminPassword decides where the admin password comes from, in order:
//  1. OUTPOST_ADMIN_PASSWORD_HASH
//  2. OUTPOST_ADMIN_PASSWORD (hashed now, kept only in memory)
//  3. auth.password_hash in config.toml, read live
//  4. the dashboard database, where it is created on first start in the
//     browser and changed in the Admin panel.
//
// It returns the current hash and where the password is set when that is
// outside the app ("" for the database).
func adminPassword(store *config.Store, db *dashstore.DB, log *slog.Logger) (hash, source func() string, err error) {
	if h := os.Getenv("OUTPOST_ADMIN_PASSWORD_HASH"); h != "" {
		if _, err := bcrypt.Cost([]byte(h)); err != nil {
			return nil, nil, fmt.Errorf("OUTPOST_ADMIN_PASSWORD_HASH is not a bcrypt hash: %w (make one with `outpost-hub hash-password`)", err)
		}
		log.Info("the admin password is set by OUTPOST_ADMIN_PASSWORD_HASH")
		return func() string { return h }, func() string { return "the OUTPOST_ADMIN_PASSWORD_HASH environment variable" }, nil
	}
	if pw := os.Getenv("OUTPOST_ADMIN_PASSWORD"); pw != "" {
		h, err := auth.HashPassword(pw)
		if err != nil {
			return nil, nil, fmt.Errorf("OUTPOST_ADMIN_PASSWORD: %w", err)
		}
		log.Info("the admin password is set by OUTPOST_ADMIN_PASSWORD")
		return func() string { return h }, func() string { return "the OUTPOST_ADMIN_PASSWORD environment variable" }, nil
	}
	fromConfig := func() string { return store.Get().Auth.PasswordHash }
	hash = func() string {
		if h := fromConfig(); h != "" {
			return h
		}
		return db.AdminHash()
	}
	source = func() string {
		if fromConfig() != "" {
			return "auth.password_hash in config.toml"
		}
		return ""
	}
	switch {
	case fromConfig() != "":
		log.Info("the admin password is set by auth.password_hash in config.toml")
	case db.AdminHash() == "":
		log.Warn("no admin password yet: open the dashboard in a browser to create one. " +
			"Until then, whoever opens it first can set it, so don't expose it to the internet before that")
	}
	return hash, source, nil
}

// hashPassword prints a bcrypt hash of the password read from stdin.
func hashPassword(in io.Reader, out, errOut io.Writer) error {
	if f, ok := in.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprint(errOut, "Password (shown as you type): ")
		}
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	h, err := auth.HashPassword(strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	fmt.Fprintln(out, h)
	return nil
}
