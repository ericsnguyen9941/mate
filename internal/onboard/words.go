package onboard

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"slices"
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
	said := strings.TrimSpace(err.Error())
	if git := (*reposource.Error)(nil); errors.As(err, &git) {
		said = git.Said // and not the command, which holds names a word may fit
	}
	words := strings.ToLower(quoted.ReplaceAllString(said, ""))
	for _, w := range failures {
		if w.is != nil && errors.Is(err, w.is) || slices.ContainsFunc(w.says, func(s string) bool { return strings.Contains(words, s) }) {
			return errors.New(w.text)
		}
	}
	lines := strings.Split(said, "\n")
	if i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "fatal: ") }); i >= 0 {
		return errors.New(strings.TrimPrefix(lines[i], "fatal: "))
	}
	return errors.New(lines[0])
}

// quoted is a name git repeats.
var quoted = regexp.MustCompile(`'[^'\n]*'`)

// lower is text as it goes on inside a sentence.
func lower(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToLower(r)) + text[n:]
}

// failures are those a person can do something about, the first that fits an
// error being the one said: by what it is, or by what a program or the core
// said, in lower case.
var failures = []struct {
	is   error
	says []string
	text string
}{
	{is: context.Canceled, text: "đã dừng"},
	{is: context.DeadlineExceeded, text: "chờ lâu quá nên đã dừng, thử lại"},
	{is: github.ErrNotInstalled, text: "GitHub CLI (gh) chưa cài trên máy này"},
	{is: github.ErrTooOld, text: "GitHub CLI (gh) trên máy này cũ quá, cập nhật nó rồi thử lại"},
	{is: github.ErrOffline, text: offline},
	{is: github.ErrNotSignedIn, text: "chưa đăng nhập được GitHub, bấm “Đăng nhập” để thử lại"},
	{is: reposource.ErrHoldsCopy, text: "thư mục này chứa cả thư mục làm việc của mate, chọn đúng thư mục chứa mã nguồn"},
	{is: reposource.ErrWorktree, text: "thư mục này là một worktree hoặc submodule của git, lịch sử nằm ở nơi khác. Chọn thư mục gốc của repo"},
	{is: reposource.ErrTaken, text: taken},
	{says: []string{"already exists in "}, text: taken},
	// What git says of GitHub, from the narrowest: a repo of an organisation
	// with single sign-on is refused with a 403 too.
	{says: []string{"saml", "sso"}, text: "tổ chức giữ repo này bắt đăng nhập một lần (SSO). Trên GitHub, mở Settings, Applications, GitHub CLI, cho phép tổ chức đó rồi thử lại"},
	{says: []string{"could not resolve host", "could not resolve hostname", "failed to connect", "couldn't connect", "connection timed out", "operation timed out",
		"network is unreachable", "network is down", "connection refused", "connection reset", "operation too slow", "ssl_connect", "ssl connection"}, text: offline},
	{says: []string{"early eof", "hung up unexpectedly", "rpc failed", "unexpected disconnect"}, text: "mạng bị ngắt khi đang tải, thử lại"},
	{says: []string{"repository not found", "repository  not found", "error: 403", "access denied"}, text: "không thấy repo này trên GitHub, hoặc tài khoản đang đăng nhập không có quyền đọc nó. Xem lại tên repo, hoặc đăng nhập GitHub bằng tài khoản khác"},
	{says: []string{"authentication failed", "could not read username", "could not read password", "invalid username", "error: 401"}, text: "GitHub không nhận đăng nhập trên máy này. Đăng nhập GitHub lại rồi thử lại"},
	{says: []string{"(publickey", "host key verification failed"}, text: "git trên máy này tải GitHub qua SSH, và GitHub không nhận khóa SSH của máy"},
	// What macOS says of a folder it keeps from an app, not "permission denied".
	{is: syscall.EPERM, text: privacy},
	{says: []string{"operation not permitted"}, text: privacy},
	{is: fs.ErrPermission, text: "không đọc được thư mục này, vì tài khoản máy không có quyền"},
	{says: []string{"permission denied"}, text: "có tệp không đọc được, vì tài khoản máy không có quyền"},
	{says: []string{"no space left"}, text: "ổ đĩa đã đầy"},
	{is: coreapi.ErrBusy, text: "mate đang làm việc khác với dự án này, chờ một chút rồi thử lại"},
}

const (
	offline = "không nối được GitHub, kiểm tra mạng rồi thử lại"
	taken   = "trong thư mục làm việc đã có thư mục mang tên này, chọn tên dự án khác"
)

const privacy = "macOS chưa cho mate đọc thư mục này. Mở Cài đặt hệ thống, Quyền riêng tư & Bảo mật, Tệp và thư mục, bật quyền cho mate rồi thử lại"
