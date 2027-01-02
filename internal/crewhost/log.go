package crewhost

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// Kinds of an Item beside the harness.DirectEventKind ones.
const (
	// ItemAsked is a message given to the agent.
	ItemAsked = "asked"
	// ItemExit is the agent's process ending, the last Item of a host.
	ItemExit = "exit"
)

// Item is one line of LogName.
type Item struct {
	At time.Time `json:"at"`
	// Kind is a harness.DirectEventKind, ItemAsked or ItemExit.
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	// Name is a step's tool, a need, or an opened session's model.
	Name string `json:"name,omitempty"`
	Text string `json:"text,omitempty"`
	// Message is the text of the message a refusal, whose words are Text,
	// is about.
	Message string `json:"message,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
	Count   int    `json:"count,omitempty"`
}

// itemOf is the Item an event leaves in the log.
func itemOf(at time.Time, e harness.DirectEvent) Item {
	it := Item{At: at, Kind: string(e.Kind), ID: e.ID, Text: e.Text, Failed: e.Failed, Count: e.Count}
	switch e.Kind {
	case harness.DirectOpened:
		it.ID, it.Name = e.SessionID, e.Model
	case harness.DirectStep:
		it.ID, it.Name, it.Text = e.Call.ID, e.Call.Name, e.Call.Detail
	case harness.DirectStepEnd:
		it.ID, it.Failed = e.Result.ID, e.Result.IsError
	case harness.DirectNeeds:
		it.Name = string(e.Need)
	}
	return it
}

// openLog opens LogName to append to. A line a killed host did not finish
// is ended, so it does not swallow the next one.
func openLog(crewDir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(crewDir, LogName), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	last := make([]byte, 1)
	if info, err := f.Stat(); err == nil && info.Size() > 0 {
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			_, _ = f.WriteString("\n")
		}
	}
	return f, nil
}

// tailBytes is how much of the log's end Tail and a LogReader's first read
// take: many hundred items.
const tailBytes = 256 << 10

// Tail is the last n items the Crew in crewDir left, oldest first. A Crew
// no host ever ran has none.
func Tail(crewDir string, n int) ([]Item, error) {
	return TailFile(filepath.Join(crewDir, LogName), n)
}

// TailFile is Tail of the log at path, wherever it was moved to.
func TailFile(path string, n int) ([]Item, error) {
	items, err := (&LogReader{path: path}).Next()
	if len(items) > n {
		items = items[len(items)-n:]
	}
	return items, err
}

// LogReader reads a Crew's log as it grows.
type LogReader struct {
	// Dir is the Crew's directory.
	Dir  string
	path string // of the log, when it is not Dir's
	at   int64
}

// Next is the items the log gained since the last call; the first call
// returns the log's end. A line still being written is left for a later
// call.
func (r *LogReader) Next() ([]Item, error) {
	f, err := os.Open(cmp.Or(r.path, filepath.Join(r.Dir, LogName)))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	at, cutShort := r.at, false
	if info.Size() < at {
		at = 0 // another log than the one read before
	}
	if at == 0 && info.Size() > tailBytes {
		at, cutShort = info.Size()-tailBytes, true
	}
	if _, err := f.Seek(at, io.SeekStart); err != nil {
		return nil, err
	}
	var items []Item
	for in := bufio.NewReader(f); ; {
		line, err := in.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		var it Item
		read := json.Unmarshal(line, &it) == nil && it.Kind != ""
		if read && !cutShort {
			items = append(items, it)
		}
		if read || err == nil {
			at += int64(len(line))
		}
		cutShort = false
		if err == io.EOF {
			break
		}
	}
	r.at = at
	return items, nil
}

// maxTextLine bounds a line Text renders.
const maxTextLine = 400

// Text renders items for a person or a Mate that peeks: what the agent was
// told, said and ran, at most lines lines, the newest last.
func Text(items []Item, lines int) string { return new(Printer).Text(items, lines) }

// Printer renders a log that comes in parts.
type Printer struct {
	// steps are the names of the steps rendered before they ended.
	steps map[string]string
}

// Text is Text for the next items: a step rendered earlier that failed is
// named again.
func (p *Printer) Text(items []Item, lines int) string {
	if p.steps == nil {
		p.steps = map[string]string{}
	}
	failed := map[string]bool{}
	for _, it := range items {
		if it.Kind == string(harness.DirectStepEnd) && it.Failed {
			failed[it.ID] = true
		}
	}
	var out []string
	add := func(it Item, mark, text string) {
		for i, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			head := it.At.Local().Format("15:04") + " " + mark
			if i > 0 {
				head = strings.Repeat(" ", utf8.RuneCountInString(head))
			}
			out = append(out, head+cut(plain(line), maxTextLine))
		}
	}
	for _, it := range items {
		switch it.Kind {
		case ItemAsked:
			add(it, "> ", it.Text)
		case string(harness.DirectOpened):
			add(it, "-- ", fmt.Sprintf("session %s opened (%s)", it.ID, it.Name))
		case string(harness.DirectSaid):
			add(it, "", it.Text)
		case string(harness.DirectStep):
			line := it.Name
			if it.Text != "" {
				line += ": " + it.Text
			}
			if failed[it.ID] {
				line += " (failed)"
			} else {
				p.steps[it.ID] = it.Name
			}
			add(it, "$ ", line)
		case string(harness.DirectStepEnd):
			if name, ok := p.steps[it.ID]; ok && it.Failed {
				add(it, "$ ", name+" (failed)")
			}
			delete(p.steps, it.ID)
		case string(harness.DirectBackground):
			add(it, "-- ", fmt.Sprintf("%d background task(s) running", it.Count))
		case string(harness.DirectNeeds):
			add(it, "!! ", fmt.Sprintf("needs %s: %s", it.Name, it.Text))
		case string(harness.DirectRefused):
			text := "refused: " + it.Text
			if it.Message != "" {
				text += "\nthe message: " + it.Message
			}
			add(it, "!! ", text)
		case string(harness.DirectTurnEnd):
			if it.Failed {
				add(it, "-- ", "turn ended: "+it.Text)
			} else {
				add(it, "-- ", "turn ended")
			}
		case ItemExit:
			add(it, "-- ", "agent exited: "+it.Text)
		}
	}
	if lines > 0 && len(out) > lines {
		out = out[len(out)-lines:]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// plain is line without what a terminal would act on: an agent's words are
// not mate's own.
func plain(line string) string {
	return strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\t') || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, line)
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
