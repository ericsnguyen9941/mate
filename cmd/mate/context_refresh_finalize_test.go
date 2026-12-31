package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A refresh marks the old session's archive finalized - which makes the
// timeline flush its last message group with ParseTranscriptFinal - only
// after the old session positively ended: its host changed session, or
// StopMate confirmed the host gone. A host that outlives its stop is not that
// confirmation: nothing proved the harness stopped writing.
func TestContextRefreshFinalizesOnlyOnceTheOldSessionEnded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// lose is what happens to the host after the checkpoint is written
		// and before the refresh changes the session.
		lose          func(*matehosttest.Host)
		wantFinalized bool
	}{
		{name: "the host changes session", lose: func(*matehosttest.Host) {}, wantFinalized: true},
		{name: "a host too old to change session is stopped", lose: (*matehosttest.Host).NoReload, wantFinalized: true},
		{name: "the host outlives its stop", lose: func(h *matehosttest.Host) { h.NoReload(); h.Stay() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, deps := consoleFixture(t, "shop")
			ctx := context.Background()
			if err := os.WriteFile(w.ProjectDoc("shop"), []byte("# Shop\nFixture project\n"), 0644); err != nil {
				t.Fatal(err)
			}
			before, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop"})
			if err != nil {
				t.Fatal(err)
			}
			transcript := filepath.Join(t.TempDir(), before.SessionID+".jsonl")
			if err := os.WriteFile(transcript, []byte("{}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			meta, err := w.ReadMateMeta("shop")
			if err != nil {
				t.Fatal(err)
			}
			meta[spawn.MetaTranscript] = transcript
			if err := w.WriteMateMeta("shop", meta); err != nil {
				t.Fatal(err)
			}
			deps.NewSessionID = func() string { return "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" }
			host := playedMate(deps)
			finished := false
			deps.Sleep = func(context.Context, time.Duration) error {
				if finished {
					return nil
				}
				items, err := w.ReadOutbox("shop")
				if err != nil {
					return err
				}
				for _, item := range items {
					if item.Source == store.OutboxSourceStow && item.State == store.OutboxSent {
						finished = true
						path, _ := refreshMeta(w, "shop", "refresh-request")
						req, _ := store.ReadMeta(path)
						if err := writeCheckpoint(w, "shop", req["nonce"]); err != nil {
							return err
						}
						_ = w.AppendSent("shop", store.SentEntry{Source: store.SourceMate, Target: store.SourceUser, Text: "stowed"})
						tc.lose(host)
					}
				}
				return nil
			}

			changed, err := contextRefresh(ctx, w, deps, "shop", false)
			if tc.wantFinalized && (err != nil || !changed) {
				t.Fatalf("refresh: changed=%v err=%v", changed, err)
			}
			if !tc.wantFinalized && (err == nil || changed) {
				t.Fatalf("refresh accepted although the stop failed: changed=%v err=%v", changed, err)
			}
			if _, err := matehost.Dial(w.MateDir("shop")).State(ctx); !tc.wantFinalized && err != nil {
				t.Fatalf("the scenario needs the old host still running: %v", err)
			}

			archives, err := w.MateSessionArchives("shop")
			if err != nil {
				t.Fatal(err)
			}
			var old map[string]string
			for _, a := range archives {
				if a[spawn.MetaSessionID] == before.SessionID {
					old = a
				}
			}
			if old == nil {
				t.Fatalf("no archive for the old session %s in %v", before.SessionID, archives)
			}
			if got := old["finalized"] == "true"; got != tc.wantFinalized {
				t.Fatalf("archive finalized=%q, want finalized=%v: %v", old["finalized"], tc.wantFinalized, old)
			}
			if !tc.wantFinalized && old[spawn.MetaTranscript] != transcript {
				t.Fatalf("an unconfirmed stop must leave the archive on the live transcript, got %v", old)
			}
		})
	}
}
