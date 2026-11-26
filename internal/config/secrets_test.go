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
	pass := writeSecret(t, dir, "pass", "  ui password \n")
	sonarr := writeSecret(t, dir, "sonarr", "sonarr-key\r\n")
	qb := writeSecret(t, dir, "qb", "qb-pass\n")
	sab := writeSecret(t, dir, "sab", "sab-key")
	prowlarr := writeSecret(t, dir, "prowlarr", "prowlarr-key\n")
	tracearr := writeSecret(t, dir, "tracearr", "trr_pub_x\n")
	cfg, err := Parse([]byte(`
server: {api_key_file: `+srvKey+`, username: admin, password_file: `+pass+`}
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
		{cfg.Server.Password, "ui password"},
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
	if len(cfg.SecretFiles) != 7 {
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
		"server both": {`server: {password: a, password_file: ` + key + `}`, "password and password_file are both set"},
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

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$2a$12$") {
		t.Errorf("hash %q", h)
	}
	file := writeSecret(t, t.TempDir(), "hash", h+"\n")
	for _, yml := range []string{
		"server: {username: admin, password_hash: '" + h + "'}",
		"server: {username: admin, password_hash_file: " + file + "}",
	} {
		cfg, err := Parse([]byte(yml), "test")
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.Server.PasswordOK("hunter2") || cfg.Server.PasswordOK("hunter3") || cfg.Server.PasswordOK("") {
			t.Errorf("%s: PasswordOK is wrong", yml)
		}
	}
	if _, err := Parse([]byte("server: {password_hash: not-a-hash}"), "test"); err == nil || !strings.Contains(err.Error(), "not a bcrypt hash") {
		t.Errorf("invalid hash: err = %v", err)
	}
	if _, err := Parse([]byte("server: {password: a, password_hash: '"+h+"'}"), "test"); err == nil || !strings.Contains(err.Error(), "both set") {
		t.Errorf("password and hash: err = %v", err)
	}
	if _, err := HashPassword(strings.Repeat("x", 73)); err == nil {
		t.Error("a password longer than bcrypt allows was hashed")
	}
}

func TestPlainPasswordOK(t *testing.T) {
	s := Server{Password: "pw"}
	if !s.PasswordOK("pw") || s.PasswordOK("px") {
		t.Error("plain text password comparison is wrong")
	}
}
