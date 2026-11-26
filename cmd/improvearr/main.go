package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/api"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/reload"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/web"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hash-password" {
		if err := hashPassword(os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "improvearr hash-password:", err)
			os.Exit(1)
		}
		return
	}
	cfgPath := flag.String("config", envOr("IMPROVEARR_CONFIG", "config.yml"), "path to config file")
	watch := flag.Duration("config-watch", durationEnvOr("IMPROVEARR_CONFIG_WATCH", 5*time.Second),
		"how often to check the config file for changes (0 = only reload on SIGHUP)")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(*cfgPath, *watch, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfgPath string, watch time.Duration, log *slog.Logger) error {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	cfg, err := config.Parse(raw, cfgPath)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer st.Close()
	act, err := activity.Open(activity.Options{Path: cfg.ActivityLog.File, RetainDays: cfg.ActivityLog.RetainDays})
	if err != nil {
		return err
	}
	defer act.Close()
	reload.LogIgnoredAPIKeys(log, act, cfg)
	generated, err := config.ResolveAPIKey(context.Background(), cfg, st)
	if err != nil {
		return err
	}

	builder := reload.NewBuilder()
	set, err := builder.Build(cfg)
	if err != nil {
		return err
	}
	eng := engine.New(st, set.Instances, set.Clients, set.Tracearr, log)
	eng.SetActivity(act)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go eng.Run(ctx, cfg.TickInterval.D())
	prowlarr := reload.NewProwlarrRunner(ctx, eng, st, log, act)
	prowlarr.Apply(cfg.Prowlarr)

	apiSrv := api.New(cfg, eng, st, act, web.FS(), log, version)
	apiSrv.SetProwlarr(prowlarr.Poller)

	// Config changes are picked up from the file (every `watch`) and on SIGHUP.
	reloader := &reload.Reloader{Path: cfgPath, Log: log, Activity: act, Store: st, Engine: eng,
		API: apiSrv, Builder: builder, Prowlarr: prowlarr}
	reloader.Start(cfg, raw)
	apiSrv.SetSettings(reloader)
	if watch > 0 {
		go reloader.Watch(ctx, watch)
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				log.Info("SIGHUP received; reloading config", "path", cfgPath)
				_ = reloader.Reload(ctx)
			}
		}
	}()
	srv := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv.RegisterOnShutdown(apiSrv.Close)
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	if cfg.Server.Username == "" {
		log.Warn("web UI has no authentication; set server.username/password if it is reachable by others")
	} else if cfg.Server.Password != "" && cfg.Server.PasswordFile == "" {
		log.Warn("server.password is stored in plain text in the config file; replace it with server.password_hash " +
			"(run `improvearr hash-password`), or enter the password again in Settings → Security, which saves it hashed")
	}
	log.Info("improvearr started", "listen", cfg.Server.Listen, "url_base", cfg.Server.URLBase, "version", version,
		"sonarr", len(cfg.Sonarr), "radarr", len(cfg.Radarr), "download_clients", len(set.Clients),
		"prowlarr", cfg.Prowlarr != nil, "tracearr", set.Tracearr != nil, "config_watch", watch)
	dry := ""
	if cfg.DryRun {
		dry = ", dry run on"
	}
	act.Printf(activity.Info, "improvearr %s started (%d sonarr, %d radarr, %d download clients, prowlarr %t, tracearr %t%s)",
		version, len(cfg.Sonarr), len(cfg.Radarr), len(set.Clients), cfg.Prowlarr != nil, set.Tracearr != nil, dry)
	defer act.Printf(activity.Info, "improvearr stopped")
	switch {
	case generated:
		reload.LogGeneratedAPIKey(log)
	case cfg.Server.APIKeyStored:
		log.Info("using the API key saved in the database (see Settings → Security in the UI); set server.api_key to choose your own")
	}
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// durationEnvOr reads a duration such as "5s" from the environment; "0" or
// "off" turns it off.
func durationEnvOr(k string, def time.Duration) time.Duration {
	switch v := os.Getenv(k); v {
	case "":
		return def
	case "0", "off", "false":
		return 0
	default:
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		return def
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
