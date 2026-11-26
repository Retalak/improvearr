package config

import (
	"fmt"
	"os"
	"strings"
)

// Secrets can be kept out of config.yml: every secret field has a *_file
// twin (api_key_file, password_file) naming a file that
// holds the value, such as a Docker or Kubernetes secret
// (/run/secrets/<name>) or a systemd credential. The file is read when the
// config is loaded or reloaded, and surrounding whitespace (the trailing
// newline most editors add) is trimmed. A relative path is relative to the
// working directory, like database and activity_log.file.

// secretFile is one secret field and the file it may be read from.
type secretFile struct {
	field string  // the field's YAML name, e.g. "api_key"
	value *string // the field
	path  string  // its *_file setting; "" = not set
}

func (s *Server) secretFiles() []secretFile {
	return []secretFile{{"api_key", &s.APIKey, s.APIKeyFile}}
}

func (a *ArrInstance) secretFiles() []secretFile {
	return []secretFile{{"api_key", &a.APIKey, a.APIKeyFile}}
}

func (d *DownloadClient) secretFiles() []secretFile {
	return []secretFile{
		{"password", &d.Password, d.PasswordFile},
		{"api_key", &d.APIKey, d.APIKeyFile},
	}
}

func (p *Prowlarr) secretFiles() []secretFile {
	return []secretFile{{"api_key", &p.APIKey, p.APIKeyFile}}
}

func (t *Tracearr) secretFiles() []secretFile {
	return []secretFile{{"api_key", &t.APIKey, t.APIKeyFile}}
}

// readSecretFiles fills each field that has a *_file setting from that file.
// Setting both a field and its *_file is an error, as is an empty or
// unreadable file. Each file read is passed to seen, if it is set.
func readSecretFiles(fs []secretFile, seen func(path string)) error {
	for _, f := range fs {
		if strings.TrimSpace(f.path) == "" {
			continue
		}
		if *f.value != "" {
			return fmt.Errorf("%s and %s_file are both set; use one of them", f.field, f.field)
		}
		raw, err := os.ReadFile(f.path)
		if seen != nil {
			seen(f.path)
		}
		if err != nil {
			return fmt.Errorf("%s_file: %w", f.field, err)
		}
		v := strings.TrimSpace(string(raw))
		if v == "" {
			return fmt.Errorf("%s_file: %s is empty", f.field, f.path)
		}
		*f.value = v
	}
	return nil
}

// ReadSecretFiles fills the secrets of a single entry (*ArrInstance,
// *DownloadClient, *Prowlarr, *Tracearr or *Server) from its *_file settings,
// as Parse does for the whole config. Other types are left alone.
func ReadSecretFiles(entry any) error {
	e, ok := entry.(interface{ secretFiles() []secretFile })
	if !ok {
		return nil
	}
	return readSecretFiles(e.secretFiles(), nil)
}

// loadSecretFiles reads every *_file setting in cfg and records the files
// in cfg.SecretFiles, so a change to one of them can be noticed.
func loadSecretFiles(cfg *Config) error {
	seen := func(p string) { cfg.SecretFiles = append(cfg.SecretFiles, p) }
	wrap := func(what string, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}
	if err := wrap("server", readSecretFiles(cfg.Server.secretFiles(), seen)); err != nil {
		return err
	}
	for kind, list := range map[string][]ArrInstance{"sonarr": cfg.Sonarr, "radarr": cfg.Radarr} {
		for i := range list {
			if err := wrap(fmt.Sprintf("%s instance %q", kind, list[i].Name), readSecretFiles(list[i].secretFiles(), seen)); err != nil {
				return err
			}
		}
	}
	for i := range cfg.DownloadClients {
		dc := &cfg.DownloadClients[i]
		if err := wrap(fmt.Sprintf("download client %q", dc.Name), readSecretFiles(dc.secretFiles(), seen)); err != nil {
			return err
		}
	}
	if cfg.Prowlarr != nil {
		if err := wrap("prowlarr", readSecretFiles(cfg.Prowlarr.secretFiles(), seen)); err != nil {
			return err
		}
	}
	if cfg.Tracearr != nil {
		if err := wrap("tracearr", readSecretFiles(cfg.Tracearr.secretFiles(), seen)); err != nil {
			return err
		}
	}
	return nil
}
