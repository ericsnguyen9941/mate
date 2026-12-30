package crewhost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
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

// tailBytes is how much of the log's end Tail reads: many hundred items.
const tailBytes = 256 << 10

// Tail is the last n items the Crew in crewDir left, oldest first. A Crew
// no host ever ran has none.
func Tail(crewDir string, n int) ([]Item, error) {
	f, err := os.Open(filepath.Join(crewDir, LogName))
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
	r := bufio.NewReader(f)
	if info.Size() > tailBytes {
		if _, err := f.Seek(-tailBytes, io.SeekEnd); err != nil {
			return nil, err
		}
		// The first line is cut short by the seek.
		if _, err := r.ReadString('\n'); err != nil {
			return nil, nil
		}
	}
	var items []Item
	for {
		line, err := r.ReadBytes('\n')
		var it Item
		// A last line still being written does not parse, and is left out.
		if json.Unmarshal(line, &it) == nil && it.Kind != "" {
			items = append(items, it)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if len(items) > n {
		items = items[len(items)-n:]
	}
	return items, nil
}

// maxTextLine bounds a line Text renders.
const maxTextLine = 400

// Text renders items for a person or a Mate that peeks: what the agent was
// told, said and ran, at most lines lines, the newest last.
func Text(items []Item, lines int) string {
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
			out = append(out, head+cut(line, maxTextLine))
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
			}
			add(it, "$ ", line)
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

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
