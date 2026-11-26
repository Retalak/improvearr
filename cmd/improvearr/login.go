package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/reload"
	"github.com/Retalak/improvearr/internal/store"
)

// moveLegacyLogin moves a UI login from an older config file
// (server.username and server.password) into the database, unless one is
// set up there already, and removes the old settings from the file. It
// returns the file's new content, or nil if it was not changed.
func moveLegacyLogin(ctx context.Context, log *slog.Logger, act *activity.Log, login *auth.Manager, cfg *config.Config, path string) []byte {
	u, p := cfg.Server.LegacyUsername, cfg.Server.LegacyPassword
	switch {
	case u == "":
	case login.Mode() != auth.Unset:
		log.Warn("server.username and server.password in the config are no longer used: the login is kept in the database (Settings → Security)")
	case auth.Validate(u, p) != nil:
		log.Warn("server.username and server.password in the config were not moved to the database: they are not a valid login; set one up in the web UI")
	default:
		if err := login.Set(ctx, u, p); err != nil {
			log.Error("moving the web UI login into the database failed", "err", err)
			return nil // keep it in the file, to try again next time
		}
		log.Info("moved the web UI login from the config file into the database, stored as a hash")
		act.Printf(activity.Info, "web UI login moved from the config file into the database")
	}
	out, err := reload.RemoveLegacyLogin(path)
	switch {
	case err != nil:
		log.Warn("could not remove the old login settings from the config file; remove server.username and server.password yourself", "path", path, "err", err)
	case out != nil:
		log.Info("removed the old login settings from the config file", "path", path)
	}
	return out
}

// resetLogin implements `improvearr reset-login`: it removes the saved UI
// login, for when it is forgotten. The web UI asks for a new one once
// improvearr is restarted.
func resetLogin(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("reset-login", flag.ContinueOnError)
	cfgPath := fs.String("config", envOr("IMPROVEARR_CONFIG", "config.yml"), "path to config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := auth.Reset(context.Background(), st); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Removed the web UI login from %s.\nRestart improvearr, then open the web UI to set up a new login.\n", cfg.Database)
	return nil
}
