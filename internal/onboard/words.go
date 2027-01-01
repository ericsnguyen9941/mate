package onboard

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/github"
	"github.com/nguyenngocanh94/mate/internal/reposource"
)

// plain is err as the page says it. What it does not know it passes on: an
// odd word helps more than none.
func plain(err error) error {
	for _, w := range words {
		if w.is != nil && errors.Is(err, w.is) || w.says != "" && strings.Contains(strings.ToLower(err.Error()), w.says) {
			return errors.New(w.text)
		}
	}
	said, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	return errors.New(said)
}

// lower is text as it goes on inside a sentence.
func lower(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToLower(r)) + text[n:]
}

// words are the failures a person can do something about, the first that
// fits an error being the one said: by what it is, or by what a program or
// the core said, in lower case.
var words = []struct {
	is         error
	says, text string
}{
	{is: context.Canceled, text: "đã dừng"},
	{is: context.DeadlineExceeded, text: "chờ lâu quá nên đã dừng, thử lại"},
	{is: github.ErrNotInstalled, text: "GitHub CLI (gh) chưa cài trên máy này"},
	{is: github.ErrTooOld, text: "GitHub CLI (gh) trên máy này cũ quá, cập nhật nó rồi thử lại"},
	{is: github.ErrOffline, text: "không nối được GitHub, kiểm tra mạng rồi thử lại"},
	{is: github.ErrNotSignedIn, text: "chưa đăng nhập được GitHub, bấm “Đăng nhập” để thử lại"},
	{is: reposource.ErrHoldsCopy, text: "thư mục này chứa cả thư mục làm việc của mate, chọn đúng thư mục chứa mã nguồn"},
	{is: reposource.ErrWorktree, text: "thư mục này là một worktree hoặc submodule của git, lịch sử nằm ở nơi khác. Chọn thư mục gốc của repo"},
	{is: reposource.ErrTaken, text: "trong thư mục làm việc đã có thư mục mang tên này, chọn tên dự án khác"},
	// What macOS says of a folder it keeps from an app, not "permission denied".
	{is: syscall.EPERM, text: privacy},
	{says: "operation not permitted", text: privacy},
	{is: fs.ErrPermission, text: "không đọc được thư mục này, vì tài khoản máy không có quyền"},
	{says: "permission denied", text: "có tệp không đọc được, vì tài khoản máy không có quyền"},
	{says: "no space left", text: "ổ đĩa đã đầy"},
	{is: coreapi.ErrBusy, text: "mate đang làm việc khác với dự án này, chờ một chút rồi thử lại"},
}

const privacy = "macOS chưa cho mate đọc thư mục này. Mở Cài đặt hệ thống, Quyền riêng tư & Bảo mật, Tệp và thư mục, bật quyền cho mate rồi thử lại"
