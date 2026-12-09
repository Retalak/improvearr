package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	// Time zone data built in, so schedule.timezone and TZ work where the
	// system has none: Windows, and the Docker image (no tzdata package).
	_ "time/tzdata"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/api"
	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/reload"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/update"
	"github.com/Retalak/improvearr/internal/web"
)

// version is set at build time (-ldflags "-X main.version=0.1.0"). Builds
// from an untagged checkout without the Makefile report "dev".
var version = "dev"

// distribution is how this build is shipped: "docker" for the Docker image,
// "binary" for the release archives, empty for a build from source. It decides
// what the update check looks for and how it says to upgrade.
var distribution = ""

// versionString is what -version prints, e.g.
// "improvearr 0.1.0 (go1.26.0 linux/amd64)".
func versionString() string {
	return fmt.Sprintf("improvearr %s (%s %s/%s)", version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "reset-login" {
		if err := resetLogin(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "improvearr reset-login:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(versionString())
		return
	}
	cfgPath := flag.String("config", envOr("IMPROVEARR_CONFIG", "config.yml"), "path to config file")
	watch := flag.Duration("config-watch", durationEnvOr("IMPROVEARR_CONFIG_WATCH", 5*time.Second),
		"how often to check the config file for changes (0 = only reload on SIGHUP)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	updateCheck := flag.Bool("update-check", boolEnvOr("IMPROVEARR_UPDATE_CHECK", true),
		"check GitHub for a newer version every 6 hours and show it in the web UI")
	flag.Parse()
	if *showVersion {
		fmt.Println(versionString())
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(*cfgPath, *watch, *updateCheck, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// permissionHint adds what to do to a permission error from a file
// improvearr needs, typically a config folder owned by another user.
func permissionHint(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w (improvearr runs as user %d: make its config folder and files owned by that user, "+
			"e.g. chown -R %d:%d ./config for Docker)", err, os.Getuid(), os.Getuid(), os.Getgid())
	}
	return err
}

func run(cfgPath string, watch time.Duration, updateCheck bool, log *slog.Logger) error {
	err := runApp(cfgPath, watch, updateCheck, log)
	return permissionHint(err)
}

// readOrCreateConfig reads the config file, first writing one with the
// default settings if there is none, so a fresh install starts without
// copying config.example.yml; the services are then added in Settings.
func readOrCreateConfig(cfgPath string, log *slog.Logger) ([]byte, error) {
	raw, err := os.ReadFile(cfgPath)
	if !errors.Is(err, fs.ErrNotExist) {
		return raw, err
	}
	if err := config.WriteStarter(cfgPath, reload.ConfigFileMode); err != nil {
		return nil, err
	}
	abs, absErr := filepath.Abs(cfgPath)
	if absErr != nil {
		abs = cfgPath
	}
	log.Warn("no config file found; wrote one with the default settings and dry run on. "+
		"Add Sonarr/Radarr and your download clients in the UI's Settings page", "path", abs)
	return os.ReadFile(cfgPath)
}

func runApp(cfgPath string, watch time.Duration, updateCheck bool, log *slog.Logger) error {
	raw, err := readOrCreateConfig(cfgPath, log)
	if err != nil {
		return err
	}
	cfg, err := config.Parse(raw, cfgPath)
	if err != nil {
		return err
	}
	// The config holds the services' API keys and passwords.
	if fi, err := os.Stat(cfgPath); err == nil && fi.Mode().Perm() != reload.ConfigFileMode {
		if err := os.Chmod(cfgPath, reload.ConfigFileMode); err != nil {
			log.Warn("couldn't make the config file readable only by improvearr's user", "path", cfgPath, "err", err)
		}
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
	login, err := auth.Load(context.Background(), st)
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
	apiSrv.SetLogin(login)
	updates := update.NewChecker(version, distribution, updateCheck, log)
	go updates.Run(ctx)
	apiSrv.SetUpdates(updates.Info)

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
	switch login.Mode() {
	case auth.Unset:
		log.Warn("no web UI login is set up yet; open the web UI to set one up")
	case auth.Disabled:
		log.Warn("the web UI login is turned off: anyone who can reach improvearr can use it; set one up in Settings → Security unless improvearr is protected another way")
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

// boolEnvOr reads an on/off setting from the environment.
func boolEnvOr(k string, def bool) bool {
	switch strings.ToLower(os.Getenv(k)) {
	case "0", "off", "false", "no":
		return false
	case "1", "on", "true", "yes":
		return true
	}
	return def
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
