package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// CrewSayAttempt is a line on its way to a direct crew's host, kept until the
// caller knows whether the host has it.
type CrewSayAttempt struct {
	// ID is the message's own at the host, and SentFrom where sent.log ended
	// before it: with them a retry is given and logged once.
	ID       string    `json:"id"`
	Text     string    `json:"text"`
	Source   string    `json:"source"`
	SentFrom int64     `json:"sent_from"`
	At       time.Time `json:"at"`
}

// WithCrewSay runs fn alone among all processes with the crew's open lines,
// oldest first. Save is atomic and comes before the line is given; saving none
// clears the record. A process that dies releases the lock and leaves the
// record, so a retry can tell what the host was given.
func (w *Workspace) WithCrewSay(project, crew string, fn func(open []CrewSayAttempt, save func([]CrewSayAttempt) error) error) error {
	if err := validatePair(project, crew); err != nil {
		return err
	}
	path := filepath.Join(w.CrewsDir(project), crew+".say.json")
	if _, err := w.resolve(path); err != nil {
		return err
	}
	lockPath, err := w.resolve(path + ".lock")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	ok, err := tryLockFile(f, true)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("a send to crew %s is already in progress", crew)
	}
	defer unlockFile(f)
	var open []CrewSayAttempt
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &open); err != nil {
			return fmt.Errorf("read send attempt: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	save := func(next []CrewSayAttempt) error {
		if len(next) == 0 {
			err := os.Remove(path)
			if os.IsNotExist(err) {
				return nil
			}
			if err == nil {
				NoteWrite(path)
			}
			return err
		}
		data, err := json.Marshal(next)
		if err != nil {
			return err
		}
		return w.writeFile(path, data, 0600)
	}
	return fn(open, save)
}
