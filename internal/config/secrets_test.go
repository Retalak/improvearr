package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSecret(t *testing.T, dir, name, v string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(v), 0o400); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSecretFiles(t *testing.T) {
	dir := t.TempDir()
	srvKey := writeSecret(t, dir, "server", "0123456789abcdef0123456789abcdef\n")
	sonarr := writeSecret(t, dir, "sonarr", "sonarr-key\r\n")
	qb := writeSecret(t, dir, "qb", "qb-pass\n")
	sab := writeSecret(t, dir, "sab", "sab-key")
	prowlarr := writeSecret(t, dir, "prowlarr", "prowlarr-key\n")
	tracearr := writeSecret(t, dir, "tracearr", "trr_pub_x\n")
	cfg, err := Parse([]byte(`
server: {api_key_file: `+srvKey+`}
download_clients:
  - {name: qb, type: qbittorrent, url: http://qb, username: admin, password_file: `+qb+`}
  - {name: sab, type: sabnzbd, url: http://sab, api_key_file: `+sab+`}
sonarr:
  - {name: tv, url: http://sonarr, api_key_file: `+sonarr+`}
prowlarr: {url: http://prowlarr, api_key_file: `+prowlarr+`}
tracearr: {url: http://tracearr, api_key_file: `+tracearr+`}
`), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{cfg.Server.APIKey, "0123456789abcdef0123456789abcdef"},
		{cfg.Sonarr[0].APIKey, "sonarr-key"},
		{cfg.DownloadClients[0].Password, "qb-pass"},
		{cfg.DownloadClients[1].APIKey, "sab-key"},
		{cfg.Prowlarr.APIKey, "prowlarr-key"},
		{cfg.Tracearr.APIKey, "trr_pub_x"},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
	if cfg.Server.APIKeySource != APIKeyFromFile {
		t.Errorf("APIKeySource = %q, want %q", cfg.Server.APIKeySource, APIKeyFromFile)
	}
	if len(cfg.SecretFiles) != 6 {
		t.Errorf("SecretFiles = %v", cfg.SecretFiles)
	}
}

func TestSecretFileErrors(t *testing.T) {
	dir := t.TempDir()
	key := writeSecret(t, dir, "key", "k\n")
	empty := writeSecret(t, dir, "empty", " \n")
	for name, tc := range map[string]struct{ yml, want string }{
		"both set":    {`sonarr: [{name: tv, url: http://s, api_key: k, api_key_file: ` + key + `}]`, "api_key and api_key_file are both set"},
		"missing":     {`sonarr: [{name: tv, url: http://s, api_key_file: ` + filepath.Join(dir, "nope") + `}]`, `sonarr instance "tv": api_key_file:`},
		"empty":       {`prowlarr: {url: http://p, api_key_file: ` + empty + `}`, "is empty"},
		"client both": {`download_clients: [{name: qb, type: qbittorrent, url: http://q, password: a, password_file: ` + key + `}]`, "password and password_file are both set"},
	} {
		_, err := Parse([]byte(tc.yml), "test")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
}

func TestInvalidServerKeyFileIsIgnored(t *testing.T) {
	short := writeSecret(t, t.TempDir(), "key", "short\n")
	cfg, err := Parse([]byte(`server: {api_key_file: `+short+`}`), "test")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.APIKey != "" || len(cfg.Server.APIKeyIgnored) != 1 || !strings.Contains(cfg.Server.APIKeyIgnored[0], "server.api_key_file") {
		t.Errorf("key %q, ignored %v", cfg.Server.APIKey, cfg.Server.APIKeyIgnored)
	}
}

func TestReadSecretFiles(t *testing.T) {
	key := writeSecret(t, t.TempDir(), "key", "k\n")
	ic := ArrInstance{Name: "tv", APIKeyFile: key}
	if err := ReadSecretFiles(&ic); err != nil || ic.APIKey != "k" {
		t.Errorf("APIKey %q, err %v", ic.APIKey, err)
	}
	if err := ReadSecretFiles(&Rules{}); err != nil {
		t.Errorf("a type without secrets: %v", err)
	}
}
