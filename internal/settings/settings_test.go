package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

const sample = `# improvearr configuration
server:
  listen: ":7979"
  api_key: "0123456789abcdef0123456789abcdef" # keep secret
  # username: admin

dry_run: true # start safe

download_clients:
  - name: qb
    type: qbittorrent
    url: http://qb:8080
    password: "hunter2"
    # path_mappings:
    #   - from: /downloads

sonarr:
  - name: tv
    url: http://sonarr:8989
    api_key: sonarrkey
    rules:
      max_upgrades: 1
      delay_bypass_format_score: null
      quality_profiles: []

rules:
  # Hold upgrades this long.
  delay: 3h
  schedule:
    windows:
      - days: [sat, sun]
        start: "22:00"
        end: "06:00"
`

func roundTrip(t *testing.T, edit func(m map[string]any)) (string, map[string]any) {
	t.Helper()
	old, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	js, err := ToJSON(Mask(old))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(js, &m); err != nil {
		t.Fatalf("%v: %s", err, js)
	}
	if edit != nil {
		edit(m)
	}
	body, _ := json.Marshal(m)
	n, err := FromJSON(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := Unmask(n, old); err != nil {
		t.Fatal(err)
	}
	out, err := Encode(Merge(old, n))
	if err != nil {
		t.Fatal(err)
	}
	return string(out), m
}

func TestMaskHidesSecrets(t *testing.T) {
	old, _ := Parse([]byte(sample))
	js, _ := ToJSON(Mask(old))
	for _, s := range []string{"0123456789abcdef", "hunter2", "sonarrkey"} {
		if strings.Contains(string(js), s) {
			t.Errorf("masked JSON contains %q: %s", s, js)
		}
	}
	if !strings.Contains(string(js), `"<secret:sonarr.0.api_key>"`) {
		t.Errorf("no placeholder for the sonarr key: %s", js)
	}
	// Key order follows the file.
	if i, j := strings.Index(string(js), `"server"`), strings.Index(string(js), `"rules"`); i > j {
		t.Errorf("keys out of order: %s", js)
	}
}

func TestUnchangedRoundTripKeepsContent(t *testing.T) {
	out, _ := roundTrip(t, nil)
	for _, want := range []string{
		"# improvearr configuration", `api_key: "0123456789abcdef0123456789abcdef" # keep secret`,
		"# username: admin", "dry_run: true # start safe", `password: "hunter2"`, "api_key: sonarrkey",
		"# Hold upgrades this long.", "delay: 3h", "delay_bypass_format_score: null", "quality_profiles: []",
		"days: [sat, sun]", `start: "22:00"`, `listen: ":7979"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestEdits(t *testing.T) {
	out, _ := roundTrip(t, func(m map[string]any) {
		m["dry_run"] = false
		rules := m["rules"].(map[string]any)
		rules["delay"] = "6h"
		rules["max_upgrades"] = 2
		rules["delay_bypass_quality"] = "123" // a string that looks like a number
		delete(m["sonarr"].([]any)[0].(map[string]any)["rules"].(map[string]any), "max_upgrades")
		m["radarr"] = []any{map[string]any{"name": "movies", "url": "http://radarr", "api_key": "newkey"}}
		m["download_clients"] = []any{} // removed
		rules["schedule"].(map[string]any)["windows"] = append(rules["schedule"].(map[string]any)["windows"].([]any),
			map[string]any{"start": "01:00", "end": "07:00"})
	})
	for _, want := range []string{
		"dry_run: false # start safe", "delay: 6h", "max_upgrades: 2", `delay_bypass_quality: "123"`,
		"name: movies", "api_key: newkey", "download_clients: []", "# Hold upgrades this long.",
		`start: "01:00"`, `end: "07:00"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "max_upgrades: 1") || strings.Contains(out, "hunter2") {
		t.Errorf("removed values still there:\n%s", out)
	}
	if i, j := strings.Index(out, "name: movies"), strings.Index(out, "url: http://radarr"); i > j {
		t.Errorf("new keys not in the order sent:\n%s", out)
	}
}

func TestRenamedListItemKeepsSecretByPlaceholder(t *testing.T) {
	out, _ := roundTrip(t, func(m map[string]any) {
		m["sonarr"].([]any)[0].(map[string]any)["name"] = "shows"
	})
	if !strings.Contains(out, "name: shows") || !strings.Contains(out, "api_key: sonarrkey") {
		t.Errorf("rename lost the key:\n%s", out)
	}
}

func TestUnmaskRejectsForeignPlaceholders(t *testing.T) {
	old, _ := Parse([]byte(sample))
	for _, body := range []string{
		`{"rules":{"delay":"<secret:rules.delay>"}}`,
		`{"prowlarr":{"api_key":"<secret:prowlarr.api_key>"}}`, // not in the file
	} {
		n, err := FromJSON([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if err := Unmask(n, old); err == nil {
			t.Errorf("Unmask(%s) = nil", body)
		}
	}
}

// A placeholder resolves only into the field it was handed out for (at any
// list position), and only while its entry keeps its URL.
func TestUnmaskKeepsSecretsWithTheirField(t *testing.T) {
	old, _ := Parse([]byte(sample))
	for body, ok := range map[string]bool{
		// The sonarr entry moved down the list: still its own key.
		`{"sonarr":[{"name":"new","url":"http://new","api_key":"x"},{"name":"tv","url":"http://sonarr:8989/","api_key":"<secret:sonarr.0.api_key>"}]}`: true,
		// Its URL changed: the key must be entered again.
		`{"sonarr":[{"name":"tv","url":"http://attacker","api_key":"<secret:sonarr.0.api_key>"}]}`: false,
		// Another setting's secret.
		`{"sonarr":[{"name":"tv","url":"http://qb:8080","api_key":"<secret:download_clients.0.password>"}]}`:           false,
		`{"sonarr":[{"name":"tv","url":"http://sonarr:8989","api_key":"<secret:server.api_key>"}]}`:                    false,
		`{"download_clients":[{"name":"qb","url":"http://qb:8080","api_key":"<secret:download_clients.0.password>"}]}`: false,
		// A secret in a field that isn't one.
		`{"sonarr":[{"name":"tv","url":"<secret:sonarr.0.api_key>"}]}`: false,
	} {
		n, err := FromJSON([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if err := Unmask(n, old); (err == nil) != ok {
			t.Errorf("Unmask(%s) = %v, want ok %t", body, err, ok)
		}
	}
}

func TestEmptyFile(t *testing.T) {
	old, err := Parse([]byte("# nothing yet\n"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := FromJSON([]byte(`{"dry_run":true}`))
	out, err := Encode(Merge(old, n))
	if err != nil || !strings.Contains(string(out), "dry_run: true") {
		t.Errorf("Encode = %q, %v", out, err)
	}
}
