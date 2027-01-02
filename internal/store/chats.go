package store

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// chatsDir is where the chats that a restart put away are kept, in the
// directory of the Mate or the crew whose they are.
const chatsDir = "chats"

// Chat is one that was put away: the log as the host left it.
type Chat struct {
	Path string
	// At is when it was put away. No two of one agent share it.
	At time.Time
}

// PutChatAway moves the chat whose log is at path out of the way of the next
// one. No host may be writing it. An agent that has said nothing has none.
func PutChatAway(path string, at time.Time) error {
	if info, err := os.Stat(path); os.IsNotExist(err) || err == nil && info.Size() == 0 {
		return nil
	}
	dir := filepath.Join(filepath.Dir(path), chatsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(dir, strconv.FormatInt(at.UnixMilli(), 10)+".jsonl"))
}

// ChatsPutAway are the chats kept beside the log of the agent in dir, oldest
// first.
func ChatsPutAway(dir string) []Chat {
	files, _ := os.ReadDir(filepath.Join(dir, chatsDir))
	var out []Chat
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".jsonl")
		ms, err := strconv.ParseInt(name, 10, 64)
		if ok && err == nil {
			out = append(out, Chat{Path: filepath.Join(dir, chatsDir, f.Name()), At: time.UnixMilli(ms)})
		}
	}
	slices.SortFunc(out, func(a, b Chat) int { return a.At.Compare(b.At) })
	return out
}
