// Package activity writes improvearr's activity log: a human-readable,
// timestamped file of the events worth knowing about (releases queued,
// downloads and imports, upgrades, Prowlarr polls and errors), rotated daily.
//
// It deliberately leaves out per-release noise such as every release that was
// evaluated and rejected, so the file stays small enough to read. Errors are
// always written as they occur.
//
// Every method is safe on a nil *Log, which discards everything.
package activity

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Category labels an entry. They are written in the file as [CATEGORY].
type Category string

const (
	Queued   Category = "QUEUED"   // a qualifying upgrade was added to the queue (held)
	Active   Category = "ACTIVE"   // a download or import started or finished downloading
	Upgraded Category = "UPGRADED" // a file was replaced (import mode) or a release pushed
	RSS      Category = "RSS"      // a Prowlarr poll
	Error    Category = "ERROR"    // something failed
	Info     Category = "INFO"     // everything else worth noting (start-up, rejects, expiries)
)

const timeLayout = "2006-01-02 15:04:05"

// Entry is one line of the log.
type Entry struct {
	Time     string   `json:"time"`
	Category Category `json:"category"`
	Message  string   `json:"message"`
}

var lineRE = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}) \[([A-Z]+)\] (.*)$`)

// ParseLine turns a line of the file back into an Entry.
func ParseLine(s string) Entry {
	if m := lineRE.FindStringSubmatch(s); m != nil {
		return Entry{Time: m[1], Category: Category(m[2]), Message: m[3]}
	}
	return Entry{Category: Info, Message: s}
}

func (e Entry) String() string { return fmt.Sprintf("%s [%s] %s", e.Time, e.Category, e.Message) }

// Options configures a Log.
type Options struct {
	// Path of the current log file. Rotated files are written next to it as
	// <name>.YYYY-MM-DD<ext>.
	Path string
	// RetainDays is how many rotated files to keep (0 = keep all).
	RetainDays int
	// Backlog is how many recent entries are kept in memory for the UI.
	Backlog int
}

// Log is the activity log.
type Log struct {
	opts Options
	now  func() time.Time

	mu   sync.Mutex
	f    *os.File
	day  string // YYYY-MM-DD of the open file
	ring []Entry
	subs map[chan Entry]struct{}
}

// Open opens (or creates) the log file and loads its tail into memory.
func Open(opts Options) (*Log, error) {
	if opts.Backlog <= 0 {
		opts.Backlog = 1000
	}
	if dir := filepath.Dir(opts.Path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	l := &Log{opts: opts, now: time.Now, subs: map[chan Entry]struct{}{}}
	l.mu.Lock()
	defer l.mu.Unlock()
	// A file left over from an earlier day is rotated under that day's name.
	if st, err := os.Stat(opts.Path); err == nil {
		if d := st.ModTime().Format("2006-01-02"); d != l.now().Format("2006-01-02") {
			l.rotateLocked(d)
		}
	}
	if err := l.openLocked(); err != nil {
		return nil, err
	}
	l.loadBacklogLocked()
	return l, nil
}

// fileMode is the log files' permissions: only improvearr's user can read
// them, as they name releases, instances and errors from its services.
const fileMode = 0o600

func (l *Log) openLocked() error {
	f, err := os.OpenFile(l.opts.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, fileMode)
	if err != nil {
		return err
	}
	// A file created by an earlier version (0644) is tightened, as are the
	// days rotated from it. Best effort: the file may belong to another user.
	_ = f.Chmod(fileMode)
	for _, rotated := range l.rotatedFiles() {
		_ = os.Chmod(rotated, fileMode)
	}
	l.f, l.day = f, l.now().Format("2006-01-02")
	return nil
}

func (l *Log) rotatedName(day string) string {
	ext := filepath.Ext(l.opts.Path)
	return strings.TrimSuffix(l.opts.Path, ext) + "." + day + ext
}

// rotateLocked moves the current file aside as day's file and prunes old ones.
func (l *Log) rotateLocked(day string) {
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	dst := l.rotatedName(day)
	if _, err := os.Stat(dst); err == nil {
		// Already a file for that day (e.g. clock change): append to it.
		if b, err := os.ReadFile(l.opts.Path); err == nil {
			if f, err := os.OpenFile(dst, os.O_WRONLY|os.O_APPEND, fileMode); err == nil {
				_, _ = f.Write(b)
				_ = f.Close()
				_ = os.Remove(l.opts.Path)
			}
		}
	} else {
		_ = os.Rename(l.opts.Path, dst)
	}
	l.pruneLocked()
}

func (l *Log) rotatedFiles() []string {
	ext := filepath.Ext(l.opts.Path)
	base := strings.TrimSuffix(l.opts.Path, ext)
	matches, _ := filepath.Glob(base + ".????-??-??" + ext)
	sort.Strings(matches) // dates sort lexically
	return matches
}

func (l *Log) pruneLocked() {
	if l.opts.RetainDays <= 0 {
		return
	}
	files := l.rotatedFiles()
	for len(files) > l.opts.RetainDays {
		_ = os.Remove(files[0])
		files = files[1:]
	}
}

// loadBacklogLocked fills the in-memory ring from the end of the log files.
func (l *Log) loadBacklogLocked() {
	lines := tailLines(l.opts.Path, l.opts.Backlog)
	if len(lines) < l.opts.Backlog {
		if files := l.rotatedFiles(); len(files) > 0 {
			prev := tailLines(files[len(files)-1], l.opts.Backlog-len(lines))
			lines = append(prev, lines...)
		}
	}
	for _, s := range lines {
		l.ring = append(l.ring, ParseLine(s))
	}
}

// tailLines returns up to n of the last lines of a file.
func tailLines(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil || n <= 0 {
		return nil
	}
	defer f.Close()
	const maxRead = 1 << 20
	if st, err := f.Stat(); err == nil && st.Size() > maxRead {
		_, _ = f.Seek(-maxRead, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	if i := bytes.IndexByte(b, '\n'); i >= 0 && len(b) == maxRead {
		b = b[i+1:] // drop the partial first line
	}
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		if s := sc.Text(); s != "" {
			lines = append(lines, s)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// Close closes the file.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Printf writes an entry.
func (l *Log) Printf(cat Category, format string, args ...any) {
	if l == nil {
		return
	}
	l.write(cat, fmt.Sprintf(format, args...))
}

// Errorf writes an error. Every error is written as it occurs.
func (l *Log) Errorf(format string, args ...any) {
	if l == nil {
		return
	}
	l.write(Error, fmt.Sprintf(format, args...))
}

func (l *Log) write(cat Category, msg string) {
	msg = strings.ReplaceAll(strings.TrimSpace(msg), "\n", " ")
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if d := now.Format("2006-01-02"); d != l.day {
		l.rotateLocked(l.day)
		_ = l.openLocked()
	}
	e := Entry{Time: now.Format(timeLayout), Category: cat, Message: msg}
	if l.f != nil {
		_, _ = l.f.WriteString(e.String() + "\n")
	}
	l.ring = append(l.ring, e)
	if over := len(l.ring) - l.opts.Backlog; over > 0 {
		l.ring = append(l.ring[:0:0], l.ring[over:]...)
	}
	for ch := range l.subs {
		select {
		case ch <- e:
		default: // slow reader: drop rather than block the engine
		}
	}
}

// Recent returns up to n of the most recent entries, oldest first.
func (l *Log) Recent(n int) []Entry {
	if l == nil {
		return []Entry{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.ring) {
		n = len(l.ring)
	}
	return append([]Entry{}, l.ring[len(l.ring)-n:]...)
}

// Subscribe returns the current backlog (up to n entries) and a channel of new
// entries. Call the returned func to unsubscribe.
func (l *Log) Subscribe(n int) ([]Entry, <-chan Entry, func()) {
	ch := make(chan Entry, 256)
	if l == nil {
		return []Entry{}, ch, func() {}
	}
	l.mu.Lock()
	if n <= 0 || n > len(l.ring) {
		n = len(l.ring)
	}
	backlog := append([]Entry{}, l.ring[len(l.ring)-n:]...)
	l.subs[ch] = struct{}{} // under the same lock, so no entry falls between the two
	l.mu.Unlock()
	return backlog, ch, func() {
		l.mu.Lock()
		delete(l.subs, ch)
		l.mu.Unlock()
	}
}

// Path returns the log file's path.
func (l *Log) Path() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.opts.Path
}

// Reconfigure changes the log file's path and how many rotated files are kept,
// for a config reload. New entries go to the new file; the old file is closed
// and left where it is, and the in-memory backlog shown in the UI is kept. If
// the new file cannot be opened, nothing changes and the error is returned.
func (l *Log) Reconfigure(path string, retainDays int) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if path != l.opts.Path {
		if dir := filepath.Dir(path); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		// Check the new file can be opened before letting go of the old one.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, fileMode)
		if err != nil {
			return err
		}
		_ = f.Close()
		if l.f != nil {
			_ = l.f.Close()
			l.f = nil
		}
		l.opts.Path = path
		// As in Open, a file left over from an earlier day is rotated first.
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			if d := st.ModTime().Format("2006-01-02"); d != l.now().Format("2006-01-02") {
				l.rotateLocked(d)
			}
		}
		if err := l.openLocked(); err != nil {
			return err
		}
	}
	l.opts.RetainDays = retainDays
	l.pruneLocked()
	return nil
}
