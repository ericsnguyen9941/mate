package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/notice"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// Jev's configuration: what `.mate/.env` turns on, read by `mate core`
// (explain_notice, through core.Options.Notice, and the hand-back router). The
// action itself is the core's (internal/core's explainNotice, CON-232).

// The workspace's `.mate/.env` opts this core into remote classification:
// `MATE_JEV_API_KEY_FILE` names a key file, `~/` or relative to the
// workspace root, and with it the action is on unless `MATE_JEV=off` (the
// values are jevSettings'). The key is read here and stays in this client;
// no key is added to spawned agents' environments. The process environment
// is not consulted, so one workspace's switch never reaches another's
// core.
func consoleNoticeClient(ws *store.Workspace) (*notice.Client, error) {
	env, on, err := jevSettings(ws)
	if err != nil || !on {
		return nil, err
	}
	return jevClient(ws, env)
}

// jevSettings reads `.mate/.env` and its MATE_JEV switch:
//
//	off (false, 0, no)                 nothing goes to Jev
//	on (true, 1, yes)                  Jev is on
//	observer, fixture                  the same as on: older files name them
//	unset, with MATE_JEV_API_KEY_FILE  the same as on
//	unset, no key file named           off, silently: a workspace that never set Jev up
//
// Any other value is a mistake, said in the error, and Jev stays off.
func jevSettings(ws *store.Workspace) (env map[string]string, on bool, err error) {
	env, err = ws.LoadEnv()
	if err != nil {
		return nil, false, fmt.Errorf("Jev disabled: %w", err)
	}
	switch value := strings.ToLower(strings.TrimSpace(env["MATE_JEV"])); value {
	case "":
		return env, env["MATE_JEV_API_KEY_FILE"] != "", nil
	case "off", "false", "0", "no":
		return env, false, nil
	case "on", "true", "1", "yes", "observer", "fixture":
		return env, true, nil
	}
	return nil, false, errors.New("Jev disabled: MATE_JEV must be on or off")
}

// jevClient is the Jev client over the key file `.mate/.env` names.
func jevClient(ws *store.Workspace, env map[string]string) (*notice.Client, error) {
	path := env["MATE_JEV_API_KEY_FILE"]
	if path == "" {
		return nil, errors.New("Jev disabled: MATE_JEV_API_KEY_FILE is not set in .mate/.env")
	}
	f, err := os.Open(keyFilePath(ws.Root(), path))
	if err != nil {
		return nil, errors.New("Jev disabled: cannot read MATE_JEV_API_KEY_FILE")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	key := strings.TrimSpace(string(b))
	if err != nil || len(b) > 4096 || key == "" || strings.ContainsAny(key, "\r\n\t ") {
		return nil, errors.New("Jev disabled: invalid API key file")
	}
	return notice.New(key), nil
}

// keyFilePath expands a leading `~/` and anchors a relative path at the
// workspace root, the directory `.mate/.env` describes.
func keyFilePath(root, path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}
