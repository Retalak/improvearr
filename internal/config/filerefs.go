package config

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// fileRef is a *_file setting: the entry it is in and the path it names.
type fileRef struct{ kind, url, field, path string }

func addFileRefs(refs map[fileRef]bool, entry any) {
	e, ok := entry.(interface{ secretFiles() []secretFile })
	if !ok {
		return
	}
	var kind, u string
	switch v := entry.(type) {
	case *Server:
		kind = "server"
	case *ArrInstance:
		kind, u = "instance", v.URL
	case *DownloadClient:
		kind, u = "download client", v.URL
	case *Prowlarr:
		kind, u = "prowlarr", v.URL
	case *Tracearr:
		kind, u = "tracearr", v.URL
	}
	u = strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
	for _, f := range e.secretFiles() {
		if strings.TrimSpace(f.path) != "" {
			refs[fileRef{kind, u, f.field + "_file", f.path}] = true
		}
	}
}

// configFileRefs returns the *_file settings of a config document. Values
// that don't decode are left out: Parse reports those.
func configFileRefs(raw []byte) map[fileRef]bool {
	var cfg Config
	_ = yaml.Unmarshal(raw, &cfg)
	refs := map[fileRef]bool{}
	addFileRefs(refs, &cfg.Server)
	for _, list := range [][]ArrInstance{cfg.Sonarr, cfg.Radarr} {
		for i := range list {
			addFileRefs(refs, &list[i])
		}
	}
	for i := range cfg.DownloadClients {
		addFileRefs(refs, &cfg.DownloadClients[i])
	}
	if cfg.Prowlarr != nil {
		addFileRefs(refs, cfg.Prowlarr)
	}
	if cfg.Tracearr != nil {
		addFileRefs(refs, cfg.Tracearr)
	}
	return refs
}

func checkFileRefs(saved, refs map[fileRef]bool) error {
	for r := range refs {
		if !saved[r] {
			return fmt.Errorf("%s: %s can only be set or moved to another URL in the config file", r.kind, r.field)
		}
	}
	return nil
}

// CheckFileSettings reports an error if the config document updated has a
// *_file setting that saved, the config file's content, doesn't have for the
// same kind of entry and URL. These settings are edited in the file itself.
func CheckFileSettings(saved, updated []byte) error {
	return checkFileRefs(configFileRefs(saved), configFileRefs(updated))
}

// CheckEntryFileSettings is CheckFileSettings for a single entry
// (*ArrInstance, *DownloadClient, *Prowlarr or *Tracearr).
func CheckEntryFileSettings(saved []byte, entry any) error {
	refs := map[fileRef]bool{}
	addFileRefs(refs, entry)
	return checkFileRefs(configFileRefs(saved), refs)
}
