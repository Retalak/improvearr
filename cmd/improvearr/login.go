package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
)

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
