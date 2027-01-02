package webapp

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A restart puts an agent's chat away (store.PutChatAway) and the page begins
// at the next one. Those put away are opened from the menu of the agent's row
// (scripts/webui/MateMenu.tsx), each as a thread of its own that no list has:
// the agent's thread id, "@" and when it was put away. parseThread refuses
// such an id, so nothing can be said or done in one.

func chatID(thread string, chat store.Chat) string {
	return thread + "@" + strconv.FormatInt(chat.At.UnixMilli(), 10)
}

// liveThread is the thread an id is of, and whether it names a chat of it
// that was put away.
func liveThread(id string) (live string, putAway bool) {
	live, _, putAway = strings.Cut(id, "@")
	return live, putAway
}

// chats are the chats of a thread that were put away, the newest first. A
// Crew's is one that is open.
func (s *Server) chats(thread string) []obj {
	var out []obj
	project, crew, ok := parseThread(thread)
	if !ok || store.ValidateProjectName(project) != nil {
		return out
	}
	dir := s.MateDir(project)
	if crew != "" {
		dir = s.CrewDir(project, crew)
	}
	for _, c := range slices.Backward(store.ChatsPutAway(dir)) {
		out = append(out, obj{"thread": chatID(thread, c), "at": stamp(c.At)})
	}
	return out
}

// putAway is the chat id names, of the Project's Mate or of its Crew c.
func (s *Server) putAway(id string, p query.ProjectNode, c *query.CrewNode) (*builder, obj, error) {
	live, _ := liveThread(id)
	dir := s.MateDir(p.ProjectID)
	if c != nil {
		dir = s.CrewDir(p.ProjectID, c.CrewID)
	}
	chats := store.ChatsPutAway(dir)
	i := slices.IndexFunc(chats, func(c store.Chat) bool { return chatID(live, c) == id })
	if i < 0 {
		return nil, nil, fmt.Errorf("no thread %q", id)
	}
	chat, title := chats[i], "Mate"
	b := s.built(id, "", func(b *builder) {
		if c != nil {
			b.provider, b.model = s.provider(c.HarnessKind), "default"
			b.crewThread(chat.Path)
			if len(b.runs) > 0 && b.run()["status"] == "running" {
				b.end(chat.At, "interrupted")
			}
			return
		}
		b.provider, b.model = s.provider(p.Mate.Designated.Value.HarnessKind), "default"
		// What is still asked is asked in the chat in use.
		news := slices.DeleteFunc(slices.Clone(s.news(p.ProjectID)), func(n matehost.News) bool { return n.Owed() || n.OpenedAt.After(chat.At) })
		b.mateThread(matehost.History(chat.Path, historyLimit), mateNow{}, news, nil)
	})
	if c != nil {
		title = crewTitle(*c)
	}
	title += " · chat cũ tới " + chat.At.Local().Format("15:04 02/01/2006")
	return b, b.base(p.ProjectID, title, chat.At, false, "", ""), nil
}

// chatsKey tells one chat of an agent from the next.
func chatsKey(dir string) int { return len(store.ChatsPutAway(dir)) }
