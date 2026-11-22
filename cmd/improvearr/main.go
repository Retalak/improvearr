package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Retalak/improvearr/internal/api"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/sources"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/tracearr"
	"github.com/Retalak/improvearr/internal/web"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", envOr("IMPROVEARR_CONFIG", "config.yml"), "path to config file")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(*cfgPath, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfgPath string, log *slog.Logger) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer st.Close()

	var insts []*engine.Instance
	for _, ic := range cfg.Sonarr {
		insts = append(insts, &engine.Instance{Config: ic, Client: arr.New(ic.Name, arr.Sonarr, ic.URL, ic.APIKey)})
	}
	for _, ic := range cfg.Radarr {
		insts = append(insts, &engine.Instance{Config: ic, Client: arr.New(ic.Name, arr.Radarr, ic.URL, ic.APIKey)})
	}
	var tr *tracearr.Client
	if cfg.Tracearr != nil {
		tr = tracearr.New(cfg.Tracearr.URL, cfg.Tracearr.APIKey, cfg.Tracearr.ServerID, cfg.Tracearr.CacheTTL.D())
	}
	var clients []download.Client
	for _, dc := range cfg.DownloadClients {
		c, err := download.New(dc)
		if err != nil {
			return err
		}
		clients = append(clients, c)
	}
	eng := engine.New(st, insts, clients, tr, log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go eng.Run(ctx, cfg.TickInterval.D())
	if cfg.Prowlarr != nil {
		go sources.NewProwlarr(*cfg.Prowlarr, eng, log).Run(ctx)
	}

	srv := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           api.New(cfg, eng, st, web.FS(), log, version).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	if cfg.Server.Username == "" {
		log.Warn("web UI has no authentication; set server.username/password if it is reachable by others")
	}
	log.Info("improvearr started", "listen", cfg.Server.Listen, "version", version,
		"sonarr", len(cfg.Sonarr), "radarr", len(cfg.Radarr), "download_clients", len(clients), "prowlarr", cfg.Prowlarr != nil, "tracearr", tr != nil)
	if cfg.Server.APIKeyGenerated {
		log.Warn("no server.api_key configured; generated a temporary one (it changes on restart)", "key", cfg.Server.APIKey)
	}
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
