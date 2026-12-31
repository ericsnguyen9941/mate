package process

import (
	"context"
	"strconv"
	"strings"
)

// InDir is one running process and its working directory.
type InDir struct {
	PID int
	// Name is the program's, as lsof says it.
	Name string
	Dir  string
}

// Interactive reports whether the program is one a person may have open in
// any directory: a shell or an editor.
func (p InDir) Interactive() bool { return interactive[p.Name] }

var interactive = map[string]bool{
	"zsh": true, "bash": true, "sh": true, "fish": true, "nu": true, "tmux": true,
	"vim": true, "nvim": true, "emacs": true, "zed": true, "Zed": true, "Code": true, "code": true,
}

// WorkingDirs lists the processes of this user by working directory, with
// lsof. It leaves out what lsof could not read, so a caller that must know
// that nothing is missing looks for a process it knows runs: its own.
func WorkingDirs(ctx context.Context, run Runner) ([]InDir, error) {
	// -d cwd alone lists every process's working directory; -F pcn prints
	// pid, command and path one field per line.
	res, err := run.Run(ctx, Spec{Name: "lsof", Args: []string{"-n", "-w", "-d", "cwd", "-F", "pcn"}})
	if err != nil {
		return nil, err
	}
	var out []InDir
	cur := InDir{}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			cur = InDir{}
			cur.PID, _ = strconv.Atoi(line[1:])
		case 'c':
			cur.Name = line[1:]
		case 'n':
			cur.Dir = line[1:]
			out = append(out, cur)
		}
	}
	return out, nil
}
