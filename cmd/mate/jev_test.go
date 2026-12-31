package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The MATE_JEV value table (jevSettings): with a readable key every value but
// off turns Jev on, the ones older files name (observer, fixture) too. Without
// a key, or on a mistake, Jev is off, with one line saying why when the setting
// asked for it. MATE_JEV_THRESHOLD, which older files carry, is read by
// nothing.
func TestJevSettings(t *testing.T) {
	t.Parallel()
	ws := noticeWorkspace(t)
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyLine := "MATE_JEV_API_KEY_FILE=" + key + "\n"
	missing := "MATE_JEV_API_KEY_FILE=" + filepath.Join(t.TempDir(), "missing") + "\n"
	const (
		noKey     = "Jev disabled: MATE_JEV_API_KEY_FILE is not set in .mate/.env"
		noFile    = "Jev disabled: cannot read MATE_JEV_API_KEY_FILE"
		badSwitch = "Jev disabled: MATE_JEV must be on or off"
	)
	for _, tc := range []struct {
		env string
		on  bool
		err string
	}{
		{env: ""},
		{env: keyLine, on: true},
		{env: missing, err: noFile},
		{env: "MATE_JEV=on\n" + missing, err: noFile},
		{env: "MATE_JEV=off\n" + keyLine},
		{env: "MATE_JEV=OFF\n" + keyLine},
		{env: "MATE_JEV=on\n" + keyLine, on: true},
		{env: "MATE_JEV=on\n", err: noKey},
		{env: "MATE_JEV=fixture\n" + keyLine, on: true},
		{env: "MATE_JEV=fixture\n", err: noKey},
		{env: "MATE_JEV=Observer\n" + keyLine, on: true},
		{env: "MATE_JEV=observer\n", err: noKey},
		{env: "MATE_JEV=observer\n" + keyLine + "MATE_JEV_THRESHOLD=0.9\n", on: true},
		{env: "MATE_JEV=on\n" + keyLine + "MATE_JEV_THRESHOLD=high\n", on: true},
		{env: "MATE_JEV=maybe\n" + keyLine, err: badSwitch},
	} {
		writeEnv(t, ws, tc.env)
		client, err := consoleNoticeClient(ws)
		if (client != nil) != tc.on {
			t.Errorf("%q: client %v, want one %v", tc.env, client, tc.on)
		}
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tc.err {
			t.Errorf("%q: error %q, want %q", tc.env, got, tc.err)
		}
	}
}
