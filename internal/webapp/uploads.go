package webapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The files the captain sends with a message. An agent of mate's is given
// words, so a file is copied into the workspace, and its path is written
// under the words that go with it. The thread reads the paths back.

const (
	// uploadLimit is the largest file taken, which is also the most the
	// page's contract lets a message name.
	uploadLimit = 50 << 20
	// pictureLimit is the largest the contract calls a picture.
	pictureLimit = 10 << 20
	// uploadFor is how long an address to send a file to is good.
	uploadFor = time.Hour
	// unsentFor is how long a file waits for the message it was picked for:
	// the page keeps a draft over a restart.
	unsentFor = 14 * 24 * time.Hour

	attachedHead = "Files and folders attached to this message:"
)

// unsent is the folder of the files no message took yet.
const unsent = "unsent"

var uploadID = regexp.MustCompile(`^[0-9a-f]{24}$`)

// slot is a file the page said it will send.
type slot struct {
	id, name string
	size     int64
	until    time.Time
}

// attachment is a file as the page names it in a message.
type attachment struct {
	Type, ID, Name, MimeType string
	SizeBytes                int64
}

// takesUploads says the page may offer to attach files.
func (s *Server) takesUploads() bool { return s.Act != nil && s.Uploads != "" }

// dropUnsent removes the files whose message never came.
func (s *Server) dropUnsent() {
	dir := filepath.Join(s.Uploads, unsent)
	old, _ := os.ReadDir(dir)
	for _, e := range old {
		if info, err := e.Info(); err == nil && uploadID.MatchString(e.Name()) && time.Since(info.ModTime()) > unsentFor {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// fileName is name as one an agent's shell and every disk take.
func fileName(name, kind string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return '_'
		}
		return r
	}, name))
	ext := filepath.Ext(name)
	if len(ext) > 20 {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	if imageTypes[strings.ToLower(ext)] == "" { // a pasted picture may have no name of its own
		for e, t := range map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"} {
			if t == kind {
				stem, ext = name, e
			}
		}
	}
	for len(stem)+len(ext) > 200 {
		_, n := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-n]
	}
	if strings.Trim(stem, ". ") == "" {
		stem = "file"
	}
	return stem + ext
}

// slotFor gives the page an address to send one file to.
func (s *Server) slotFor(name, kind string, size int64) (obj, error) {
	if !s.takesUploads() {
		return nil, errors.New("this page only looks")
	}
	if size < 1 || size > uploadLimit {
		return nil, fmt.Errorf("mate takes files up to %d MB", uploadLimit>>20)
	}
	raw := make([]byte, 28)
	_, _ = rand.Read(raw)
	id, token := hex.EncodeToString(raw[:12]), hex.EncodeToString(raw[12:])
	until := time.Now().Add(uploadFor)
	s.sentMu.Lock()
	defer s.sentMu.Unlock()
	for t, old := range s.slots {
		if time.Now().After(old.until) {
			delete(s.slots, t)
		}
	}
	s.slots[token] = slot{id: id, name: fileName(name, kind), size: size, until: until}
	return obj{"attachmentId": id, "relativeUrl": "/api/attachments/upload/" + token, "expiresAt": until.UnixMilli()}, nil
}

func (s *Server) uploadHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/attachments/upload/{token}", s.takeUpload)
	return http.NewCrossOriginProtection().Handler(mux)
}

// takeUpload keeps a file the page sends.
func (s *Server) takeUpload(w http.ResponseWriter, r *http.Request) {
	s.sentMu.Lock()
	in, ok := s.slots[r.PathValue("token")]
	delete(s.slots, r.PathValue("token"))
	s.sentMu.Unlock()
	if !ok || time.Now().After(in.until) {
		http.NotFound(w, r)
		return
	}
	dir := filepath.Join(s.Uploads, unsent, in.id)
	if err := keep(dir, in, http.MaxBytesReader(w, r.Body, in.size)); err != nil {
		_ = os.RemoveAll(dir)
		s.Log("upload: " + err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func keep(dir string, in slot, from io.Reader) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, in.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, from)
	if err = errors.Join(err, f.Close()); err == nil && n != in.size {
		err = fmt.Errorf("%d bytes came of %d", n, in.size)
	}
	return err
}

// uploaded is the path of a file the page sent, by its id.
func (s *Server) uploaded(id string) (string, error) {
	if s.Uploads == "" || !uploadID.MatchString(id) {
		return "", fs.ErrNotExist
	}
	for _, dir := range []string{filepath.Join(s.Uploads, id), filepath.Join(s.Uploads, unsent, id)} {
		if in, err := os.ReadDir(dir); err == nil && len(in) == 1 && in[0].Type().IsRegular() {
			return filepath.Join(dir, in[0].Name()), nil
		}
	}
	return "", fs.ErrNotExist
}

// dropUpload removes a file taken off its message. One that was sent stays:
// an agent may read it yet, and the thread shows it.
func (s *Server) dropUpload(id string) {
	if s.takesUploads() && uploadID.MatchString(id) {
		_ = os.RemoveAll(filepath.Join(s.Uploads, unsent, id))
	}
}

// withFiles is a message's words with the paths of what goes with it: the
// files the page sent, and the folders the words link to, whose link holds
// the path in a page's spelling.
func (s *Server) withFiles(text string, files []json.RawMessage) (string, error) {
	var paths []string
	for _, raw := range files {
		var in attachment
		_ = json.Unmarshal(raw, &in)
		path, err := s.uploaded(in.ID)
		if err != nil {
			return "", fmt.Errorf("mate không còn file %q. Gỡ nó ra rồi đính kèm lại; lời nhắn chưa được gửi", in.Name)
		}
		if filepath.Base(filepath.Dir(filepath.Dir(path))) == unsent {
			to := filepath.Join(s.Uploads, in.ID)
			if err := os.Rename(filepath.Dir(path), to); err != nil {
				return "", err
			}
			path = filepath.Join(to, filepath.Base(path))
		}
		paths = append(paths, path)
	}
	for _, m := range pathLink.FindAllStringSubmatch(text, -1) {
		path, err := url.PathUnescape(m[1])
		if err != nil || strings.ContainsFunc(path, unicode.IsControl) {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			paths = append(paths, filepath.Clean(path))
		}
	}
	if len(paths) == 0 {
		return text, nil
	}
	block := attachedHead + "\n- " + strings.Join(paths, "\n- ")
	if text = strings.TrimSpace(text); text == "" {
		return block, nil
	}
	return text + "\n\n" + block, nil
}

// pathLink is how the page writes a folder picked for a message.
var pathLink = regexp.MustCompile(`\[(?:[^\]\\]|\\.)*\]\((/[^)\s]*)\)`)

// filesOf is a message as the captain wrote it, and the files that went
// with it as the page draws them. A message with a file that is gone stays
// as the agent has it, path and all.
func (s *Server) filesOf(text string) (string, []any) {
	words, block, ok := cutLast(text, attachedHead+"\n")
	if !ok || s.Uploads == "" || words != "" && !strings.HasSuffix(words, "\n\n") {
		return text, nil
	}
	files := []any{}
	for line := range strings.Lines(block) {
		path, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), "- ")
		if !ok || !filepath.IsAbs(path) {
			return text, nil
		}
		in, err := filepath.Rel(s.Uploads, path)
		id, name := filepath.Split(in)
		if id = filepath.Clean(id); err != nil || !uploadID.MatchString(id) {
			continue // a folder, which the words link to
		}
		info, err := os.Stat(path)
		if err != nil {
			return text, nil
		}
		kind, is := imageTypes[strings.ToLower(filepath.Ext(name))], "image"
		if kind == "" || kind == "image/svg+xml" || kind == "image/avif" || info.Size() > pictureLimit {
			is = "file"
			if kind == "" {
				kind, _, _ = strings.Cut(mime.TypeByExtension(filepath.Ext(name)), ";")
			}
			if kind == "" {
				kind = "application/octet-stream"
			}
		}
		files = append(files, obj{"type": is, "id": id, "name": name, "mimeType": kind, "sizeBytes": info.Size()})
	}
	return strings.TrimSpace(words), files
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// uploadURL is an address the page can fetch a file it sent from.
func (s *Server) uploadURL(ctx context.Context, id string) (obj, error) {
	path, err := s.uploaded(id)
	if err != nil {
		return nil, err
	}
	return s.assetURL(ctx, "", path)
}
