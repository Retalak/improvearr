package reload

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
)

// namedInstance is an instance with its kind, which the config only implies
// by the list it is in.
type namedInstance struct {
	kind arr.Kind
	cfg  config.ArrInstance
}

func instances(cfg *config.Config) map[string]namedInstance {
	out := map[string]namedInstance{}
	for _, ic := range cfg.Sonarr {
		out[ic.Name] = namedInstance{arr.Sonarr, ic}
	}
	for _, ic := range cfg.Radarr {
		out[ic.Name] = namedInstance{arr.Radarr, ic}
	}
	return out
}

func downloadClients(cfg *config.Config) map[string]config.DownloadClient {
	out := map[string]config.DownloadClient{}
	for _, dc := range cfg.DownloadClients {
		out[dc.Name] = dc
	}
	return out
}

// Changes lists, in words, the settings that differ between two configs.
// Restart-required settings (database, server.listen, server.url_base) are not included: see
// restartRequired.
func Changes(old, cfg *config.Config) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	if old.Server.APIKey != cfg.Server.APIKey {
		add("server.api_key")
	}
	if old.Server.Username != cfg.Server.Username || old.Server.Password != cfg.Server.Password {
		add("server username/password")
	}

	oi, ni := instances(old), instances(cfg)
	for _, name := range sortedKeys(ni) {
		n := ni[name]
		o, ok := oi[name]
		switch {
		case !ok:
			add("added %s instance %s", n.kind, name)
			continue
		case o.kind != n.kind:
			add("%s is now a %s instance (was %s)", name, n.kind, o.kind)
			continue
		}
		var what []string
		if o.cfg.URL != n.cfg.URL || o.cfg.APIKey != n.cfg.APIKey {
			what = append(what, "connection")
		}
		if !reflect.DeepEqual(o.cfg.Rules, n.cfg.Rules) {
			what = append(what, "rules")
		}
		if o.cfg.DryRun != n.cfg.DryRun {
			what = append(what, fmt.Sprintf("dry_run %t", n.cfg.DryRun))
		}
		if o.cfg.Mode != n.cfg.Mode {
			what = append(what, "mode "+n.cfg.Mode)
		}
		if o.cfg.ImportMode != n.cfg.ImportMode || o.cfg.TorrentClient != n.cfg.TorrentClient ||
			o.cfg.UsenetClient != n.cfg.UsenetClient || o.cfg.DownloadClientID != n.cfg.DownloadClientID {
			what = append(what, "download settings")
		}
		if len(what) > 0 {
			add("%s: %s", name, strings.Join(what, ", "))
		}
	}
	for _, name := range sortedKeys(oi) {
		if _, ok := ni[name]; !ok {
			add("removed %s instance %s", oi[name].kind, name)
		}
	}

	od, nd := downloadClients(old), downloadClients(cfg)
	for _, name := range sortedKeys(nd) {
		o, ok := od[name]
		switch {
		case !ok:
			add("added download client %s", name)
		case !reflect.DeepEqual(o, nd[name]):
			add("download client %s", name)
		}
	}
	for _, name := range sortedKeys(od) {
		if _, ok := nd[name]; !ok {
			add("removed download client %s", name)
		}
	}

	switch {
	case old.Prowlarr == nil && cfg.Prowlarr != nil:
		add("added prowlarr")
	case old.Prowlarr != nil && cfg.Prowlarr == nil:
		add("removed prowlarr")
	case !reflect.DeepEqual(old.Prowlarr, cfg.Prowlarr):
		add("prowlarr")
	}
	switch {
	case old.Tracearr == nil && cfg.Tracearr != nil:
		add("added tracearr")
	case old.Tracearr != nil && cfg.Tracearr == nil:
		add("removed tracearr")
	case !reflect.DeepEqual(old.Tracearr, cfg.Tracearr):
		add("tracearr")
	}
	if old.TickInterval != cfg.TickInterval {
		add("tick_interval %s", cfg.TickInterval.D())
	}
	if old.ActivityLog != cfg.ActivityLog {
		add("activity_log")
	}
	return out
}

// restartRequired lists the settings that changed in cfg but only take
// effect on a restart, and puts the running values back into cfg so the app
// (and the Config page) keeps showing what is actually in use.
func restartRequired(old, cfg *config.Config) []string {
	var out []string
	if cfg.Database != old.Database {
		out = append(out, fmt.Sprintf("database changed from %q to %q", old.Database, cfg.Database))
		cfg.Database = old.Database
	}
	if cfg.Server.Listen != old.Server.Listen {
		out = append(out, fmt.Sprintf("server.listen changed from %q to %q", old.Server.Listen, cfg.Server.Listen))
		cfg.Server.Listen = old.Server.Listen
	}
	if cfg.Server.URLBase != old.Server.URLBase {
		out = append(out, fmt.Sprintf("server.url_base changed from %q to %q", old.Server.URLBase, cfg.Server.URLBase))
		cfg.Server.URLBase = old.Server.URLBase
	}
	return out
}

// keepGeneratedAPIKey stops a reload from replacing the temporary API key
// made at start-up (when none is configured) with a new random one.
func keepGeneratedAPIKey(old, cfg *config.Config) {
	if old.Server.APIKeyGenerated && cfg.Server.APIKeyGenerated {
		cfg.Server.APIKey = old.Server.APIKey
	}
}

// unsafeRemovals checks that cfg does not drop an instance or download client
// that releases in the queue still depend on. Removing one would fail those
// releases and could leave downloads behind in the download client that
// improvearr no longer tracks.
func unsafeRemovals(old, cfg *config.Config, unfinished []store.Candidate) error {
	oi, ni := instances(old), instances(cfg)
	od, nd := downloadClients(old), downloadClients(cfg)
	instGone := map[string]bool{}
	for name, o := range oi {
		if n, ok := ni[name]; !ok || n.kind != o.kind {
			instGone[name] = true
		}
	}
	clientGone := map[string]bool{}
	for name, o := range od {
		if n, ok := nd[name]; !ok || n.Type != o.Type {
			clientGone[name] = true
		}
	}

	byInst, byClient := map[string]int{}, map[string]int{}
	for _, c := range unfinished {
		if instGone[c.Instance] {
			byInst[c.Instance]++
		}
		if c.Status != store.StatusHeld && clientGone[c.DownloadClient] {
			byClient[c.DownloadClient]++
		}
	}
	var problems []string
	for _, name := range sortedKeys(byInst) {
		problems = append(problems, fmt.Sprintf("instance %s has %d queued or in-flight release(s)", name, byInst[name]))
	}
	for _, name := range sortedKeys(byClient) {
		problems = append(problems, fmt.Sprintf("download client %s has %d release(s) downloading or importing", name, byClient[name]))
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("the new config removes or renames something still in use: %s. "+
		"Let those releases finish or reject them, then save the config again", strings.Join(problems, "; "))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
