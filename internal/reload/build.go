// Package reload builds improvearr's services from its config and applies a
// changed config file to the running app without a restart.
package reload

import (
	"reflect"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/tracearr"
)

// Set is what the engine works with: the Sonarr/Radarr instances, download
// clients and Tracearr client built from one config.
type Set struct {
	Instances []*engine.Instance
	Clients   []download.Client
	Tracearr  *tracearr.Client
}

// Builder builds a Set from a config. It reuses the clients from the previous
// build whose settings did not change, so a reload keeps their caches and
// logins (quality profiles, the qBittorrent session, Tracearr's stream cache).
type Builder struct {
	arr      map[arrKey]*arr.Client
	dl       map[string]dlEntry
	tr       *tracearr.Client
	trConfig *config.Tracearr
}

type arrKey struct {
	name string
	kind arr.Kind
	url  string
	key  string
}

type dlEntry struct {
	cfg    config.DownloadClient
	client download.Client
}

func NewBuilder() *Builder { return &Builder{} }

// Build creates the Set for cfg. The builder only remembers the new clients
// once the whole build has succeeded.
func (b *Builder) Build(cfg *config.Config) (*Set, error) {
	set := &Set{}
	arrs := map[arrKey]*arr.Client{}
	for _, kl := range []struct {
		kind arr.Kind
		list []config.ArrInstance
	}{{arr.Sonarr, cfg.Sonarr}, {arr.Radarr, cfg.Radarr}} {
		for _, ic := range kl.list {
			k := arrKey{ic.Name, kl.kind, ic.URL, ic.APIKey}
			c := b.arr[k]
			if c == nil {
				c = arr.New(ic.Name, kl.kind, ic.URL, ic.APIKey)
			}
			arrs[k] = c
			set.Instances = append(set.Instances, &engine.Instance{Config: ic, Client: c})
		}
	}

	dls := map[string]dlEntry{}
	for _, dc := range cfg.DownloadClients {
		if prev, ok := b.dl[dc.Name]; ok && reflect.DeepEqual(prev.cfg, dc) {
			dls[dc.Name] = prev
			set.Clients = append(set.Clients, prev.client)
			continue
		}
		c, err := download.New(dc)
		if err != nil {
			return nil, err
		}
		dls[dc.Name] = dlEntry{cfg: dc, client: c}
		set.Clients = append(set.Clients, c)
	}

	tr := b.tr
	if !reflect.DeepEqual(b.trConfig, cfg.Tracearr) || (cfg.Tracearr != nil && tr == nil) {
		tr = nil
		if t := cfg.Tracearr; t != nil {
			tr = tracearr.New(t.URL, t.APIKey, t.ServerID, t.CacheTTL.D())
		}
	}
	set.Tracearr = tr

	b.arr, b.dl, b.tr = arrs, dls, tr
	b.trConfig = nil
	if cfg.Tracearr != nil {
		t := *cfg.Tracearr
		b.trConfig = &t
	}
	return set, nil
}
