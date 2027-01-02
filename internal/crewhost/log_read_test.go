package crewhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogReaderReturnsEachItemOnceAndLeavesAHalfWrittenLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(text string) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(dir, LogName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	r := LogReader{Dir: dir}
	next := func() string {
		t.Helper()
		items, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		var said []string
		for _, it := range items {
			said = append(said, it.Text)
		}
		return strings.Join(said, ",")
	}
	for _, step := range []struct{ write, want string }{
		{"", ""},
		{`{"kind":"said","text":"a"}` + "\n" + `{"kind":"said","te`, "a"},
		{"", ""},
		{`xt":"b"}` + "\n", "b"},
		// A host killed at the line's end: the next one ends the line.
		{`{"kind":"said","text":"c"}`, "c"},
		{"\nnot json\n" + `{"kind":"said","text":"d"}` + "\n", "d"},
		{"", ""},
	} {
		if step.write != "" {
			write(step.write)
		}
		if got := next(); got != step.want {
			t.Errorf("after %q: %q, want %q", step.write, got, step.want)
		}
	}

	// A long log is read from near its end, whole lines only.
	long := t.TempDir()
	line := `{"kind":"said","text":"` + strings.Repeat("x", 1000) + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(long, LogName), []byte(strings.Repeat(line, 400)), 0o600); err != nil {
		t.Fatal(err)
	}
	r = LogReader{Dir: long}
	if n := len(strings.Split(next(), ",")); n < 200 || n >= 400 {
		t.Errorf("read %d items of a long log", n)
	}
	if got := next(); got != "" {
		t.Errorf("read again: %d bytes", len(got))
	}
}

func TestPrinterNamesAStepThatFailsAfterItWasShown(t *testing.T) {
	t.Parallel()
	var p Printer
	if got := p.Text([]Item{{Kind: "step", ID: "1", Name: "Bash", Text: "make"}, {Kind: "step", ID: "2", Name: "Read"}}, 0); !strings.Contains(got, "$ Bash: make\n") {
		t.Errorf("shown = %q", got)
	}
	if got := p.Text([]Item{{Kind: "step_end", ID: "2"}}, 0); got != "" {
		t.Errorf("a step that ended well shows %q", got)
	}
	if got := p.Text([]Item{{Kind: "step_end", ID: "1", Failed: true}}, 0); !strings.HasSuffix(got, "$ Bash (failed)\n") || strings.Count(got, "\n") != 1 {
		t.Errorf("failed = %q", got)
	}
	if got := p.Text([]Item{{Kind: "step_end", ID: "1", Failed: true}}, 0); got != "" {
		t.Errorf("named twice: %q", got)
	}
}

func TestTextLeavesOutWhatATerminalWouldActOn(t *testing.T) {
	t.Parallel()
	if got := Text([]Item{{Kind: "said", Text: "a\x1b[2Jb\r\u202ec\td"}}, 0); !strings.HasSuffix(got, " a[2Jbc\td\n") {
		t.Errorf("text = %q", got)
	}
}
