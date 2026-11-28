// Package settings turns config.yml into the JSON document the Settings page
// edits, and merges an edited document back into the file.
//
// The page works on the file as written, not on the effective config: unset
// fields stay unset (so per-instance rules only hold real overrides), values
// from the environment are not written into the file, and keys improvearr
// doesn't know about are kept. Merging into the parsed file keeps its
// comments and key order wherever the keys survive the edit.
//
// Secrets (API keys and passwords) never leave the server. They are replaced
// with a placeholder naming where they are in the file, and a placeholder sent
// back is replaced with the secret it names.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrConflict means config.yml changed since the document being saved was read.
var ErrConflict = errors.New("config.yml was changed by something else since the Settings page loaded it; reload the page to see the new settings, then make your changes again")

// InvalidError is a document that can't be saved: it doesn't parse, fails
// validation or can't be applied. The message is meant for the user.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// Invalid wraps err as an *InvalidError.
func Invalid(err error) error { return &InvalidError{err} }

// Snapshot is what the Settings page loads.
type Snapshot struct {
	// Version identifies the file content. Save it back with the edited
	// document so a change made to the file in between is not overwritten.
	Version string `json:"version"`
	// Path is the config file's path.
	Path string `json:"path"`
	// Config is the file as JSON, secrets masked (see Mask).
	Config json.RawMessage `json:"config"`
	// Restart lists settings that differ in the file from the running values
	// and only take effect after a restart.
	Restart []string `json:"restart"`
	APIKey  APIKey   `json:"apiKey"`
}

// APIKey describes the server API key in use (never the key itself).
type APIKey struct {
	// Source is where it came from: config, env or database.
	Source string `json:"source"`
	// Regenerable is true when it is the key saved in the database, which is
	// the only one improvearr can replace.
	Regenerable bool `json:"regenerable"`
	// Ignored explains configured keys that were not valid.
	Ignored []string `json:"ignored,omitempty"`
}

// Result is the outcome of a save.
type Result struct {
	Version string   `json:"version"`
	Changes []string `json:"changes"`
	Restart []string `json:"restart"`
}

// Parse parses a config file into its document node. An empty file gives an
// empty mapping.
func Parse(raw []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}, nil
	}
	if root := doc.Content[0]; root.Kind != yaml.MappingNode {
		if root.ShortTag() == "!!null" {
			doc.Content[0] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: root.HeadComment}
		} else {
			return nil, errors.New("the config file is not a YAML mapping")
		}
	}
	keepBlankLines(doc.Content[0], strings.Split(string(raw), "\n"))
	return &doc, nil
}

// keepBlankLines notes the blank lines that separate entries in the file, so
// Encode (which yaml.v3 would write without them) puts them back: a head
// comment starting with a newline is written with a blank line before it.
func keepBlankLines(n *yaml.Node, lines []string) {
	mark := func(target *yaml.Node, line int) {
		if line < 2 || line > len(lines) || strings.HasPrefix(target.HeadComment, "\n") {
			return
		}
		i := line - 2 // the line above, 0-based, skipping the entry's own comment
		if target.HeadComment != "" {
			i -= strings.Count(target.HeadComment, "\n") + 1
		}
		if i >= 0 && strings.TrimSpace(lines[i]) == "" {
			target.HeadComment = "\n" + target.HeadComment
		}
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if i > 0 { // not the first key: a list item is marked itself, and a blank line after a document comment is kept anyway
				mark(n.Content[i], n.Content[i].Line)
			}
			keepBlankLines(n.Content[i+1], lines)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if i > 0 && c.Kind == yaml.MappingNode {
				mark(c, c.Line)
			}
			keepBlankLines(c, lines)
		}
	}
}

// Encode writes a document node as YAML.
func Encode(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	// Blank lines put back by keepBlankLines come out indented.
	lines := strings.Split(buf.String(), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			lines[i] = ""
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// root returns the top-level mapping of a document node.
func root(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

func resolve(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// ToJSON renders a node as JSON, keeping mapping keys in file order.
func ToJSON(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeJSON(&buf, root(n)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeJSON(buf *bytes.Buffer, n *yaml.Node) error {
	n = resolve(n)
	if n == nil {
		buf.WriteString("null")
		return nil
	}
	switch n.Kind {
	case yaml.MappingNode:
		buf.WriteByte('{')
		for i := 0; i+1 < len(n.Content); i += 2 {
			if i > 0 {
				buf.WriteByte(',')
			}
			k, _ := marshal(resolve(n.Content[i]).Value)
			buf.Write(k)
			buf.WriteByte(':')
			if err := writeJSON(buf, n.Content[i+1]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case yaml.SequenceNode:
		buf.WriteByte('[')
		for i, c := range n.Content {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJSON(buf, c); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case yaml.ScalarNode:
		var v any = n.Value
		switch n.ShortTag() {
		case "!!null":
			v = nil
		case "!!int", "!!float", "!!bool":
			if err := n.Decode(&v); err != nil {
				return err
			}
		}
		b, err := marshal(v)
		if err != nil { // e.g. .inf: keep it as text
			b, _ = marshal(n.Value)
		}
		buf.Write(b)
	default:
		return fmt.Errorf("unsupported YAML node at line %d", n.Line)
	}
	return nil
}

// marshal is json.Marshal without HTML escaping, so "<secret:…>" reads as written.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// FromJSON parses a JSON document into YAML nodes, keeping key order.
func FromJSON(data []byte) (*yaml.Node, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	n, err := readJSON(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON document")
	}
	return n, nil
}

func readJSON(dec *json.Decoder) (*yaml.Node, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := readJSON(dec)
				if err != nil {
					return nil, err
				}
				m.Content = append(m.Content, strNode(kt.(string)), v)
			}
			_, err := dec.Token() // }
			return m, err
		case '[':
			s := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			scalars := true
			for dec.More() {
				v, err := readJSON(dec)
				if err != nil {
					return nil, err
				}
				scalars = scalars && v.Kind == yaml.ScalarNode
				s.Content = append(s.Content, v)
			}
			if scalars { // [sat, sun] rather than one item per line
				s.Style = yaml.FlowStyle
			}
			_, err := dec.Token() // ]
			return s, err
		}
	case string:
		return strNode(t), nil
	case json.Number:
		tag := "!!int"
		if strings.ContainsAny(t.String(), ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: t.String()}, nil
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(t)}, nil
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	}
	return nil, fmt.Errorf("unexpected JSON token %v", tok)
}

func strNode(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	if clockTime.MatchString(s) {
		n.Style = yaml.DoubleQuotedStyle // "22:00": YAML 1.1 readers would take 22:00 as a number
	}
	return n
}

var clockTime = regexp.MustCompile(`^[0-9]+:[0-9]+$`)

// secretPaths are the fields that hold secrets. "*" matches any list index.
var secretPaths = [][]string{
	{"server", "api_key"},
	{"sonarr", "*", "api_key"},
	{"radarr", "*", "api_key"},
	{"download_clients", "*", "password"},
	{"download_clients", "*", "api_key"},
	{"prowlarr", "api_key"},
	{"tracearr", "api_key"},
}

const placeholderPrefix, placeholderSuffix = "<secret:", ">"

func isSecretPath(path []string) bool {
	for _, p := range secretPaths {
		if matchPath(p, path) {
			return true
		}
	}
	return false
}

// walkScalars calls fn for every scalar in n with its path from the root.
func walkScalars(n *yaml.Node, path []string, fn func(path []string, n *yaml.Node) error) error {
	n = resolve(n)
	if n == nil {
		return nil
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if err := walkScalars(c, path, fn); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := append(append([]string{}, path...), resolve(n.Content[i]).Value)
			if err := walkScalars(n.Content[i+1], p, fn); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			p := append(append([]string{}, path...), strconv.Itoa(i))
			if err := walkScalars(c, p, fn); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		return fn(path, n)
	}
	return nil
}

// Mask returns a copy of doc with every secret that is set replaced by a
// placeholder naming its path, e.g. "<secret:sonarr.0.api_key>".
func Mask(doc *yaml.Node) *yaml.Node {
	cp := clone(doc)
	_ = walkScalars(cp, nil, func(path []string, n *yaml.Node) error {
		if isSecretPath(path) && n.ShortTag() == "!!str" && n.Value != "" {
			*n = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str",
				Value: placeholderPrefix + strings.Join(path, ".") + placeholderSuffix}
		}
		return nil
	})
	return cp
}

// Unmask replaces the placeholders in doc with the secrets they name in old
// (the file as it was when the placeholders were handed out).
//
// A placeholder only resolves into the same kind of field it was handed out
// for (a Sonarr API key into a Sonarr API key, at any list position, so
// entries can be renamed, moved and deleted), and only while its entry still
// has the URL the secret was saved with. Otherwise anyone who can edit the
// settings could have a saved secret sent to a server of their choosing, by
// placing its placeholder next to a URL of their own.
func Unmask(doc, old *yaml.Node) error { return unmask(doc, old, nil) }

// Entry kinds, as UnmaskEntry and the Settings page's connection tests name them.
const (
	EntrySonarr         = "sonarr"
	EntryRadarr         = "radarr"
	EntryDownloadClient = "download_client"
	EntryProwlarr       = "prowlarr"
	EntryTracearr       = "tracearr"
)

// entryPaths is where each kind of entry is in the document. "0" stands for
// any list position.
var entryPaths = map[string][]string{
	EntrySonarr:         {"sonarr", "0"},
	EntryRadarr:         {"radarr", "0"},
	EntryDownloadClient: {"download_clients", "0"},
	EntryProwlarr:       {"prowlarr"},
	EntryTracearr:       {"tracearr"},
}

// UnmaskEntry is Unmask for a single entry of the document (an instance,
// download client, Prowlarr or Tracearr) of the given kind, as the Settings
// page sends one to test it.
func UnmaskEntry(entry, old *yaml.Node, kind string) error {
	prefix, ok := entryPaths[kind]
	if !ok {
		return Invalid(fmt.Errorf("unknown entry type %q", kind))
	}
	return unmask(entry, old, prefix)
}

// unmask unmasks doc, which sits at prefix in the whole document.
func unmask(doc, old *yaml.Node, prefix []string) error {
	return walkScalars(doc, nil, func(rel []string, n *yaml.Node) error {
		v := n.Value
		if n.Kind != yaml.ScalarNode || !strings.HasPrefix(v, placeholderPrefix) || !strings.HasSuffix(v, placeholderSuffix) {
			return nil
		}
		path := append(append([]string{}, prefix...), rel...)
		where := strings.Join(rel, ".")
		if where == "" {
			where = strings.Join(path, ".")
		}
		ref := strings.Split(strings.TrimSuffix(strings.TrimPrefix(v, placeholderPrefix), placeholderSuffix), ".")
		if !isSecretPath(ref) {
			return Invalid(fmt.Errorf("%s: %q is not a saved secret", where, v))
		}
		if !sameSecretField(path, ref) {
			return Invalid(fmt.Errorf("%s: %q is a different setting's secret; enter it again", where, v))
		}
		src := lookup(old, ref)
		if src == nil || src.Kind != yaml.ScalarNode {
			return Invalid(fmt.Errorf("%s: the saved secret it refers to is gone; enter it again", where))
		}
		// The entry's URL, here and where the secret was saved.
		if newURL, oldURL := entryURL(lookup(doc, rel[:len(rel)-1])), entryURL(lookup(old, ref[:len(ref)-1])); !strings.EqualFold(newURL, oldURL) {
			return Invalid(fmt.Errorf("%s: the URL changed, so the saved secret isn't sent to it; enter it again", where))
		}
		n.Value, n.Tag, n.Style = src.Value, "!!str", src.Style
		return nil
	})
}

// sameSecretField reports whether path and ref are the same secret field,
// list positions aside.
func sameSecretField(path, ref []string) bool {
	for _, p := range secretPaths {
		if matchPath(p, path) {
			return matchPath(p, ref)
		}
	}
	return false
}

func matchPath(pattern, path []string) bool {
	if len(pattern) != len(path) {
		return false
	}
	for i := range pattern {
		if pattern[i] == "*" {
			if _, err := strconv.Atoi(path[i]); err != nil {
				return false
			}
		} else if pattern[i] != path[i] {
			return false
		}
	}
	return true
}

// entryURL is the url setting of an entry, normalized; "" if it has none.
func entryURL(entry *yaml.Node) string {
	if entry == nil || entry.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(entry.Content); i += 2 {
		if resolve(entry.Content[i]).Value == "url" {
			if u := resolve(entry.Content[i+1]); u != nil && u.Kind == yaml.ScalarNode {
				return strings.TrimRight(strings.TrimSpace(u.Value), "/")
			}
		}
	}
	return ""
}

func lookup(n *yaml.Node, path []string) *yaml.Node {
	n = resolve(root(n))
	for _, p := range path {
		if n == nil {
			return nil
		}
		switch n.Kind {
		case yaml.MappingNode:
			var next *yaml.Node
			for i := 0; i+1 < len(n.Content); i += 2 {
				if resolve(n.Content[i]).Value == p {
					next = n.Content[i+1]
					break
				}
			}
			n = resolve(next)
		case yaml.SequenceNode:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(n.Content) {
				return nil
			}
			n = resolve(n.Content[i])
		default:
			return nil
		}
	}
	return n
}

func clone(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if n.Kind == yaml.AliasNode {
		// Expand aliases: an edited copy must not share nodes with its anchor.
		cp = *clone(resolve(n))
		cp.Anchor = ""
		return &cp
	}
	cp.Content = make([]*yaml.Node, len(n.Content))
	for i, c := range n.Content {
		cp.Content[i] = clone(c)
	}
	cp.Anchor = ""
	return &cp
}

// Merge returns updated merged into the document old: the values come from
// updated, while comments, key order and quoting come from old wherever a key
// or list item is in both. Keys only in old are dropped; keys only in
// updated are added after the others. List items that are mappings with a
// "name" are matched by name, others by position.
func Merge(old, updated *yaml.Node) *yaml.Node {
	out := clone(old)
	if out.Kind == yaml.DocumentNode && len(out.Content) > 0 {
		out.Content[0] = mergeNode(out.Content[0], root(updated))
		return out
	}
	return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root(updated)}}
}

func mergeNode(old, n *yaml.Node) *yaml.Node {
	if old == nil {
		return n
	}
	if old.Kind != n.Kind {
		n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
		return n
	}
	switch n.Kind {
	case yaml.MappingNode:
		oldVals := map[string]int{}
		for i := 0; i+1 < len(old.Content); i += 2 {
			oldVals[old.Content[i].Value] = i
		}
		newVals := map[string]*yaml.Node{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			newVals[n.Content[i].Value] = n.Content[i+1]
		}
		out := *old
		out.Content = nil
		for i := 0; i+1 < len(old.Content); i += 2 {
			k := old.Content[i]
			if v, ok := newVals[k.Value]; ok {
				out.Content = append(out.Content, k, mergeNode(old.Content[i+1], v))
			}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if _, ok := oldVals[n.Content[i].Value]; !ok {
				out.Content = append(out.Content, n.Content[i], n.Content[i+1])
			}
		}
		if len(out.Content) == 0 {
			out.Style = yaml.FlowStyle // {} rather than nothing
		} else if len(old.Content) == 0 {
			out.Style = n.Style
		}
		return &out
	case yaml.SequenceNode:
		byName := map[string]*yaml.Node{}
		for _, c := range old.Content {
			if name := itemName(c); name != "" {
				byName[name] = c
			}
		}
		out := *old
		out.Content = nil
		for i, c := range n.Content {
			var prev *yaml.Node
			if name := itemName(c); name != "" {
				prev = byName[name]
			} else if i < len(old.Content) && itemName(old.Content[i]) == "" {
				prev = old.Content[i]
			}
			out.Content = append(out.Content, mergeNode(prev, c))
		}
		if len(out.Content) == 0 || len(old.Content) == 0 {
			out.Style = n.Style
			if len(out.Content) == 0 {
				out.Style = yaml.FlowStyle // []
			}
		}
		return &out
	case yaml.ScalarNode:
		if old.ShortTag() == n.ShortTag() && old.Value == n.Value {
			return old
		}
		out := *old
		out.Value, out.Tag = n.Value, n.Tag
		quoted := old.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0
		if !(quoted && n.ShortTag() == "!!str") || strings.Contains(n.Value, "\n") {
			out.Style = n.Style
		}
		return &out
	}
	return n
}

func itemName(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "name" && n.Content[i+1].Kind == yaml.ScalarNode {
			return n.Content[i+1].Value
		}
	}
	return ""
}
