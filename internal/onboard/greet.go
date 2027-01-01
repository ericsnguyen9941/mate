package onboard

import (
	"context"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
)

// A Mate works only when it is told something, so the app sends a new
// Project's Mate its first message. It goes the way a person's does, and the
// page shows what had happened by then in its place (Greeted).

// greeting opens that message, and is how it is known again.
const greeting = "Đây là tin đầu tiên, app mate tự gửi ngay sau khi thêm dự án; captain chưa gõ gì."

// source is what the first message and the chat say of where the Project's
// source came from.
type source struct{ told, shown string }

var sources = map[string]source{
	FromGitHub: {"Mã nguồn vừa được tải từ GitHub về workspace.", "Đã tải mã nguồn từ GitHub"},
	FromFolder: {"Mã nguồn vừa được chép từ một thư mục trên máy vào workspace.", "Đã chép mã nguồn vào thư mục làm việc"},
	FromNone:   {"Dự án chưa có mã nguồn, nên chưa cần Crew nào đọc gì.", "Đã tạo dự án, chưa có mã nguồn"},
}

const (
	greetSource = `Làm phần Session start như thường lệ, gồm cả việc cho một Crew đọc mã nguồn khi PROJECT.md còn trống. Rồi chào captain bằng tiếng Việt, hai đến bốn câu: trong repo có gì, một Crew đang đọc mã nguồn, và hỏi việc đầu tiên muốn giao. Chưa sửa gì trong mã nguồn, chưa mở news và chưa ghi việc nào lên bảng.`
	greetNone   = `Chào captain bằng tiếng Việt, một đến ba câu, và hỏi muốn làm gì đầu tiên. Khi việc đầu tiên cần mã nguồn thì tự tạo một repo git trong thư mục của dự án rồi thêm nó vào dự án, không hỏi lại chuyện đó. Chưa mở news và chưa ghi việc nào lên bảng.`
)

// Greeting is the first message to the Mate of a Project added from there.
func Greeting(from string) string {
	ask := greetSource
	if from == FromNone {
		ask = greetNone
	}
	return greeting + "\n" + sources[from].told + "\n" + ask
}

// Greeted reports whether a message is a Greeting, and what had been done
// when it was sent, a line each.
func Greeted(text string) ([]string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), greeting)
	if !ok {
		return nil, false
	}
	var done []string
	for _, s := range sources {
		if strings.HasPrefix(strings.TrimSpace(rest), s.told) {
			done = append(done, s.shown)
		}
	}
	return append(done, "Mate đã chạy"), true
}

// greetWait is how long a Mate just started may take to hear its first
// message.
const greetWait = 10 * time.Second

// greet sends it. One that does not arrive is no failure of the Project: its
// chat is empty then, and waits for the person's first words.
func (s *Service) greet(ctx context.Context, act coreapi.ActionFunc, req AddRequest) {
	say := coreapi.ActionRequest{Action: coreapi.ActionSay, Target: req.Name, TargetKind: "project", Input: Greeting(req.From)}
	for end := time.Now().Add(greetWait); time.Now().Before(end); {
		if _, err := act(ctx, say); err == nil {
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
