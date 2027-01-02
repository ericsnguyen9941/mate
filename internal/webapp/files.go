package webapp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nguyenngocanh94/mate/internal/gitx"
)

// The files an agent names in its words, for the page to open. Reading only,
// and only in the folders its threads work in.

// place is the folder a thread works in, and where the files it names are.
// A Mate stands in a folder of its own and speaks of files in the project's
// repos, so a path it names is looked for there too.
type place struct {
	cwd     string
	folders []string
}

func (s *Server) places(ctx context.Context) ([]place, error) {
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	var all []place
	if s.Uploads != "" {
		all = append(all, place{cwd: s.Uploads, folders: []string{s.Uploads}})
	}
	for _, p := range snap.Projects {
		mate := place{cwd: s.MateDir(p.ProjectID), folders: []string{s.MateDir(p.ProjectID)}}
		for _, r := range p.Repos.Value {
			mate.folders = append(mate.folders, filepath.Join(s.Root, filepath.FromSlash(r.Path)))
		}
		all = append(all, mate)
		for _, c := range p.Crews {
			if dir := s.worktree(c); dir != "" {
				all = append(all, place{cwd: dir, folders: []string{dir}})
			}
		}
	}
	return all, nil
}

// openIn opens the file or folder at rel under dir, and no link out of it.
func openIn(dir, rel string) (*os.File, fs.FileInfo, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() { // a pipe would wait for a writer
		return nil, nil, errors.New("not a file")
	}
	f, err := root.Open(rel)
	return f, info, err
}

// readIn is up to limit bytes of a file under dir, and its whole size.
func readIn(dir, rel string, limit int64) ([]byte, int64, error) {
	f, info, err := openIn(dir, filepath.FromSlash(rel))
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if info.IsDir() {
		return nil, 0, errors.New("a folder")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	return data, info.Size(), err
}

// open finds the file name means to the thread that works in cwd, or to any
// of them when cwd is "".
func (s *Server) open(ctx context.Context, cwd, name string) (*os.File, fs.FileInfo, error) {
	all, err := s.places(ctx)
	if err != nil {
		return nil, nil, err
	}
	look := func(p place) (*os.File, fs.FileInfo) {
		rel := filepath.FromSlash(name)
		if filepath.IsAbs(rel) {
			for _, dir := range p.folders[1:] {
				if in, err := filepath.Rel(dir, rel); err == nil && filepath.IsLocal(in) {
					if f, info, err := openIn(dir, in); err == nil {
						return f, info
					}
				}
			}
			if rel, err = filepath.Rel(p.cwd, rel); err != nil {
				return nil, nil
			}
		}
		if !filepath.IsLocal(rel) {
			return nil, nil
		}
		for _, dir := range p.folders {
			if f, info, err := openIn(dir, rel); err == nil {
				return f, info
			}
		}
		return nil, nil
	}
	for _, p := range all {
		if p.cwd == cwd || cwd == "" || filepath.IsAbs(name) {
			if f, info := look(p); f != nil {
				return f, info, nil
			}
		}
	}
	return nil, nil, fs.ErrNotExist
}

type fileInput struct {
	Cwd, RelativePath, Encoding string
	AllowMissing                bool
}

// fileLimit is how much of a file the page is given.
const fileLimit = 1 << 20

func fileError(in fileInput, why, message string) obj {
	return obj{"_tag": "ProjectReadFileError", "cwd": in.Cwd, "relativePath": in.RelativePath, "failure": why, "message": message}
}

// file is a file's text, or the error the page's contract has for it.
func (s *Server) file(ctx context.Context, in fileInput) (out, failed obj) {
	f, info, err := s.open(ctx, in.Cwd, in.RelativePath)
	if errors.Is(err, fs.ErrNotExist) && in.AllowMissing {
		return obj{"relativePath": in.RelativePath, "contents": "", "byteLength": 0, "truncated": false, "exists": false}, nil
	}
	if err != nil {
		return nil, fileError(in, "operation_failed", "mate finds no "+in.RelativePath+" where this agent works")
	}
	defer f.Close()
	if info.IsDir() || in.Encoding != "" {
		return nil, fileError(in, "path_not_file", in.RelativePath+" is not a file mate can show")
	}
	data, err := io.ReadAll(io.LimitReader(f, fileLimit))
	if err != nil {
		return nil, fileError(in, "operation_failed", err.Error())
	}
	cut := info.Size() > int64(len(data))
	for i := 0; cut && i < utf8.UTFMax && !utf8.Valid(data); i++ {
		data = data[:len(data)-1] // half a letter
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, fileError(in, "binary_file", in.RelativePath+" is not text")
	}
	return obj{"relativePath": in.RelativePath, "contents": string(data), "byteLength": info.Size(),
		"truncated": cut, "exists": true, "readOnly": true}, nil
}

// metadata says of each path whether it is there and what it is.
func (s *Server) metadata(ctx context.Context, paths []string) obj {
	entries := []any{}
	for _, name := range paths {
		var one any
		if f, info, err := s.open(ctx, "", name); err == nil {
			f.Close()
			if info.IsDir() {
				one = obj{"kind": "directory"}
			} else {
				one = obj{"kind": "file", "byteLength": info.Size()}
			}
		}
		entries = append(entries, one)
	}
	return obj{"entries": entries}
}

// search finds files whose path has query in it, by the names git knows.
func (s *Server) search(ctx context.Context, cwd, query string, limit int) (obj, error) {
	all, err := s.places(ctx)
	if err != nil {
		return nil, err
	}
	found, query := []any{}, strings.ToLower(query)
	for _, p := range all {
		if p.cwd != cwd {
			continue
		}
		for _, dir := range p.folders {
			names, err := gitx.New().Files(ctx, dir)
			if err != nil {
				continue // no repository
			}
			for _, name := range names {
				if !strings.Contains(strings.ToLower(name), query) {
					continue
				}
				if len(found) == limit {
					return obj{"entries": found, "truncated": true}, nil
				}
				found = append(found, obj{"path": name, "kind": "file"})
			}
		}
	}
	return obj{"entries": found, "truncated": false}, nil
}

// list is what a folder holds, folders first as the page draws them.
func (s *Server) list(ctx context.Context, cwd, folder string) (obj, error) {
	f, info, err := s.open(ctx, cwd, path.Clean(folder))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !info.IsDir() {
		return nil, errors.New(folder + " is not a folder")
	}
	const most = 5000
	all, err := f.ReadDir(most + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	entries := []any{}
	for _, e := range all[:min(len(all), most)] {
		kind := "file"
		if e.IsDir() {
			kind = "directory"
		}
		if e.Name() != ".git" {
			entries = append(entries, obj{"path": path.Join(folder, e.Name()), "kind": kind})
		}
	}
	return obj{"entries": entries, "truncated": len(all) > most}, nil
}

// imageTypes are the files the page may draw; any other is one to download.
var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".svg": "image/svg+xml"}

// sign says a file's address came from this server: another site could
// otherwise have the browser fetch one by guessing.
func (s *Server) sign(name string) string {
	h := hmac.New(sha256.New, s.key)
	h.Write([]byte(name))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// assetURL is an address the page can fetch a file's bytes from.
func (s *Server) assetURL(ctx context.Context, thread, name string) (obj, error) {
	cwd := ""
	if !filepath.IsAbs(name) {
		_, t, err := s.thread(ctx, thread)
		if err != nil {
			return nil, err
		}
		live, _ := liveThread(thread)
		project, _, _ := parseThread(live)
		cwd = s.MateDir(project)
		if dir, _ := t["worktreePath"].(string); dir != "" {
			cwd = dir
		}
		name = filepath.Join(cwd, filepath.FromSlash(name))
	}
	f, info, err := s.open(ctx, cwd, name)
	if err != nil {
		return nil, err
	}
	f.Close()
	if info.IsDir() {
		return nil, errors.New("a folder")
	}
	id := base64.RawURLEncoding.EncodeToString([]byte(name))
	return obj{"relativeUrl": "/api/assets/" + s.sign(name) + "." + id + "/" + url.PathEscape(filepath.Base(name)),
		"expiresAt": time.Now().AddDate(0, 0, 1).UnixMilli(), "fileRevision": fmt.Sprintf("%d-%d", info.Size(), info.ModTime().UnixNano())}, nil
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	sum, id, _ := strings.Cut(r.PathValue("token"), ".")
	name, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || !hmac.Equal([]byte(sum), []byte(s.sign(string(name)))) {
		http.NotFound(w, r)
		return
	}
	f, info, err := s.open(r.Context(), "", string(name))
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	h, kind := w.Header(), imageTypes[strings.ToLower(filepath.Ext(string(name)))]
	if kind == "" {
		kind = "application/octet-stream"
		h.Set("Content-Disposition", "attachment")
	}
	h.Set("Content-Type", kind)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox") // an SVG can hold a script
	h.Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "", info.ModTime(), f)
}
