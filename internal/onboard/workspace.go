package onboard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// MakeWorkspace makes the workspace at path, "" for the usual place, and
// has it served. A workspace that is there already is opened as it is.
func (s *Service) MakeWorkspace(path string) error {
	s.making.Lock()
	defer s.making.Unlock()
	s.mu.Lock()
	has, place := s.root != "", s.o.Place
	s.mu.Unlock()
	if s.o.Open == nil || has {
		return errors.New("đã có thư mục làm việc rồi")
	}
	if path != "" {
		if place = long(path); place == "" {
			return errors.New("ghi đường dẫn đầy đủ của thư mục, ví dụ ~/workspace")
		}
	}
	if err := room(place); err != nil {
		return err
	}
	if s.lastCheck() == nil {
		s.Check()
	}
	crewReady := true
	crew := s.harness(harness.RoleCrew)
	for _, t := range s.lastCheck() {
		bad := t.State == Missing || t.State == SignedOut
		if bad && t.Required {
			return fmt.Errorf("cần có %s trước: %s", t.Name, lower(t.Says))
		}
		if bad && crew != nil && t.ID == string(crew.Kind()) {
			crewReady = false
		}
	}
	d := store.Defaults{}
	if mate := s.harness(harness.RoleMate); mate != nil {
		d.MateHarness, d.CrewHarness = string(mate.Kind()), string(mate.Kind())
	}
	if crewReady && crew != nil {
		d.CrewHarness = string(crew.Kind())
	}
	w, err := store.Init(place, d)
	if err != nil {
		return plain(err)
	}
	if err := s.o.Open(s.ctx, w.Root()); err != nil {
		return plain(err)
	}
	return nil
}

func (s *Service) lastCheck() []Tool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.found
}

// room reports whether a workspace may be made at dir.
func room(dir string) error {
	if home, err := os.UserHomeDir(); err == nil && (dir == home || sameDir(home, dir)) || dir == "/" {
		return errors.New("đây là cả thư mục nhà. Chọn một thư mục riêng cho mate, ví dụ ~/workspace")
	}
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		return fmt.Errorf("%s không phải là thư mục", short(dir))
	}
	for up := filepath.Dir(dir); up != filepath.Dir(up); up = filepath.Dir(up) {
		if _, err := store.Open(up); err == nil {
			return fmt.Errorf("chỗ này nằm trong thư mục làm việc %s của mate, chọn chỗ khác", short(up))
		}
	}
	return nil
}
