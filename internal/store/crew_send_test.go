package store_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/store"
)

func TestCrewSendReceiptSurvivesFailureAndSerializesWriters(t *testing.T) {
	w := newWorkspace(t)
	if err := w.AddProject("shop", store.ProjectConfig{Repos: []store.RepoConfig{{Path: "shop/shop"}}}); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteCrewMeta("shop", "k3", map[string]string{"agent": "crew-k3"}); err != nil {
		t.Fatal(err)
	}
	want := store.CrewSayAttempt{ID: "m1", Text: "hello", Source: store.SourceMate}
	failed := errors.New("no answer from the host")
	err := w.WithCrewSay("shop", "k3", func(open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
		if len(open) != 0 {
			t.Fatal("unexpected prior attempt")
		}
		if err := save([]store.CrewSayAttempt{want}); err != nil {
			t.Fatal(err)
		}
		err := w.WithCrewSay("shop", "k3", func([]store.CrewSayAttempt, func([]store.CrewSayAttempt) error) error {
			t.Fatal("another writer entered the locked send")
			return nil
		})
		if err == nil {
			t.Fatal("concurrent send not refused")
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	path := filepath.Join(w.CrewsDir("shop"), "k3.say.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("receipt mode: %v %v", info, err)
	}
	err = w.WithCrewSay("shop", "k3", func(open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
		if len(open) != 1 || open[0] != want {
			t.Fatalf("lost receipt: %+v", open)
		}
		return save(nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("receipt not cleared: %v", err)
	}
	if err := w.WithCrewSay("shop", "k3", func(open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
		if len(open) != 0 {
			t.Fatal("cleared receipt returned")
		}
		return save(nil)
	}); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"../k3", ""} {
		if err := w.WithCrewSay("shop", invalid, func([]store.CrewSayAttempt, func([]store.CrewSayAttempt) error) error {
			t.Fatal("invalid crew reached sender")
			return nil
		}); err == nil {
			t.Fatal("invalid crew accepted")
		}
	}
	if err := os.WriteFile(path, []byte("broken json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.WithCrewSay("shop", "k3", func([]store.CrewSayAttempt, func([]store.CrewSayAttempt) error) error {
		t.Fatal("corrupt receipt must not authorize sending")
		return nil
	}); err == nil {
		t.Fatal("corrupt receipt ignored")
	}
}
