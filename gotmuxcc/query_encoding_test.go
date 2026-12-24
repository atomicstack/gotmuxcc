package gotmuxcc

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// formatTransport answers every query by rendering the -F (or -p) format the
// library actually sent against fixed variable values, the way tmux would. The
// tests built on it therefore exercise the real request/response encoding
// rather than a hand-written output line, and keep passing if that encoding
// changes.
type formatTransport struct {
	records []map[string]string

	lines chan string
	done  chan error
	quit  chan struct{}

	mu         sync.Mutex
	sent       []string
	closing    bool
	responders sync.WaitGroup

	closeOnce sync.Once
}

func newFormatTransport(records ...map[string]string) *formatTransport {
	return &formatTransport{
		records: records,
		lines:   make(chan string, 64),
		done:    make(chan error, 1),
		quit:    make(chan struct{}),
	}
}

// formatArgument extracts the quoted format the query builder attached with
// -F or -p. Formats never contain a single quote, so the closing quote is the
// first one after the flag.
func formatArgument(cmd string) (string, bool) {
	for _, flag := range []string{" -F '", " -p '"} {
		i := strings.Index(cmd, flag)
		if i < 0 {
			continue
		}
		rest := cmd[i+len(flag):]
		if j := strings.IndexByte(rest, '\''); j >= 0 {
			return rest[:j], true
		}
	}
	return "", false
}

func (f *formatTransport) Send(cmd string) error {
	f.mu.Lock()
	f.sent = append(f.sent, cmd)
	if f.closing {
		f.mu.Unlock()
		return errors.New("transport closed")
	}
	f.responders.Add(1)
	f.mu.Unlock()

	format, ok := formatArgument(cmd)
	if !ok {
		f.responders.Done()
		return fmt.Errorf("no -F or -p format in %q", cmd)
	}
	go func() {
		defer f.responders.Done()
		send := func(line string) bool {
			select {
			case f.lines <- line:
				return true
			case <-f.quit:
				return false
			}
		}
		if !send("%begin 1 1 1") {
			return
		}
		for _, record := range f.records {
			// tmux writes the expanded format verbatim, so a value holding a
			// newline arrives as more than one line.
			for _, line := range strings.Split(fillFormat(format, record), "\n") {
				if !send(line) {
					return
				}
			}
		}
		send("%end 1 1 1")
	}()
	return nil
}

func (f *formatTransport) Lines() <-chan string { return f.lines }

func (f *formatTransport) Done() <-chan error { return f.done }

func (f *formatTransport) Close() error {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closing = true
		f.mu.Unlock()
		close(f.quit)
		f.responders.Wait()
		close(f.lines)
		close(f.done)
	})
	return nil
}

// TestListAllPanesPreservesSeparatorLikeTitle pins that a pane title — which
// is set by whatever program runs in the pane — cannot shift the fields that
// follow it, however the library encodes its query. Before the fix the fields
// were joined with "-:-" and split on it, so a title of "evil-:-title" came
// back as Title "evil" and pushed every later field along by one (Tty became
// the value of pane_top).
func TestListAllPanesPreservesSeparatorLikeTitle(t *testing.T) {
	tr := newFormatTransport(
		map[string]string{
			varPaneId:    "%0",
			varPaneTitle: "evil-:-title",
			varPaneTop:   "0",
			varPaneTty:   "/dev/ttys093",
			varPaneWidth: "80",
		},
		map[string]string{
			varPaneId:    "%1",
			varPaneTitle: "'quoted title'",
			varPaneTop:   "13",
			varPaneTty:   "/dev/ttys094",
			varPaneWidth: "80",
		},
	)
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	panes, err := tmux.ListAllPanes()
	if err != nil {
		t.Fatalf("ListAllPanes returned error: %v", err)
	}
	if len(panes) != 2 {
		t.Fatalf("expected 2 panes, got %d: %#v", len(panes), panes)
	}

	first := panes[0]
	if first.Id != "%0" || first.Title != "evil-:-title" || first.Top != "0" || first.Tty != "/dev/ttys093" || first.Width != 80 {
		t.Fatalf("a separator-like title shifted the fields after it: id=%q title=%q top=%q tty=%q width=%d",
			first.Id, first.Title, first.Top, first.Tty, first.Width)
	}

	second := panes[1]
	if second.Id != "%1" || second.Title != "'quoted title'" || second.Tty != "/dev/ttys094" {
		t.Fatalf("a quoted title was not preserved verbatim: id=%q title=%q tty=%q",
			second.Id, second.Title, second.Tty)
	}
}

// TestCollectRejectsMalformedRecord pins that a reply line the decoder cannot
// account for is reported as an error rather than silently mapped onto the
// wrong fields. Only a tmux bug or a desynchronised connection can produce
// one, and both deserve to be loud.
func TestCollectRejectsMalformedRecord(t *testing.T) {
	qo := &queryOutput{
		result:    commandResult{Lines: []string{"not a record at all"}},
		variables: []string{"first", "second"},
	}
	if _, err := qo.collect(); err == nil {
		t.Fatalf("collect accepted a malformed record")
	}

	qo = &queryOutput{
		result:    commandResult{Lines: []string{"one|two|three|"}},
		variables: []string{"first", "second"},
	}
	if _, err := qo.collect(); err == nil {
		t.Fatalf("collect accepted a record with more fields than were asked for")
	}
}

// TestDecodeRecordUnescapes pins the decoding rule: a backslash makes the next
// byte literal and an unescaped "|" ends a field. Newlines are covered both
// ways, because tmux escapes them only since 2026 and older servers write
// them bare.
func TestDecodeRecordUnescapes(t *testing.T) {
	variables := []string{"first", "second", "third"}
	cases := []struct {
		name  string
		lines []string
		want  [3]string
	}{
		{"plain", []string{`a|b|c|`}, [3]string{"a", "b", "c"}},
		{"empty fields", []string{`||c|`}, [3]string{"", "", "c"}},
		{"separator and backslash in a value", []string{`a\|b\\|\\\|x|c\ d|`}, [3]string{"a|b\\", "\\|x", "c d"}},
		{"escaped newline", []string{`a\`, `b|c|d|`}, [3]string{"a\nb", "c", "d"}},
		{"bare newline", []string{`a`, `b|c|d|`}, [3]string{"a\nb", "c", "d"}},
		{"bare blank line", []string{`a`, ``, `b|c|d|`}, [3]string{"a\n\nb", "c", "d"}},
		{"value ending in a backslash before a bare newline", []string{`a\\`, `b|c|d|`}, [3]string{"a\\\nb", "c", "d"}},
	}
	for _, tc := range cases {
		qo := &queryOutput{result: commandResult{Lines: tc.lines}, variables: variables}
		got, err := qo.collect()
		if err != nil {
			t.Errorf("%s: collect returned error: %v", tc.name, err)
			continue
		}
		if len(got) != 1 {
			t.Errorf("%s: expected 1 record, got %d", tc.name, len(got))
			continue
		}
		for i, variable := range variables {
			if got[0].get(variable) != tc.want[i] {
				t.Errorf("%s: %s = %q, want %q", tc.name, variable, got[0].get(variable), tc.want[i])
			}
		}
	}
}

// variablesOf returns the format variables a query builder method requests,
// so a fixture can be rendered for exactly the fields the library will decode.
func variablesOf(fill func(*query) *query) []string {
	q := newQuery(nil)
	fill(q)
	return append([]string(nil), q.variables...)
}

// TestListAllPanesReassemblesValueContainingNewline pins that a value holding a
// newline — a directory name can — comes back intact. tmux writes the expanded
// format verbatim, so such a record arrives split over two output lines, and
// the decoder puts it back together.
func TestListAllPanesReassemblesValueContainingNewline(t *testing.T) {
	tr := newFormatTransport(map[string]string{
		varPaneId:          "%0",
		varPaneCurrentPath: "/tmp/odd\ndir",
		varPaneTty:         "/dev/ttys001",
		varPaneWidth:       "80",
	})
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	panes, err := tmux.ListAllPanes()
	if err != nil {
		t.Fatalf("ListAllPanes returned error: %v", err)
	}
	if len(panes) != 1 {
		t.Fatalf("expected 1 pane, got %d: %#v", len(panes), panes)
	}
	if p := panes[0]; p.Id != "%0" || p.CurrentPath != "/tmp/odd\ndir" || p.Tty != "/dev/ttys001" || p.Width != 80 {
		t.Fatalf("record split by a newline was not reassembled: id=%q path=%q tty=%q width=%d", p.Id, p.CurrentPath, p.Tty, p.Width)
	}
}

// TestNewSessionExecPathKeepsEmptyLinesInsideRecord pins that the one-shot
// exec path used while no server is running preserves a record's blank lines.
// A value holding two consecutive newlines arrives with an empty line in the
// middle; dropping it changes the value.
func TestNewSessionExecPathKeepsEmptyLinesInsideRecord(t *testing.T) {
	stubTmuxExec(t, func(_ string, _ []string, _ string, args []string) ([]byte, error) {
		for i, arg := range args {
			if arg == "-F" && i+1 < len(args) {
				values := map[string]string{"session_id": "$7", "session_name": "odd", "session_path": "/tmp/a\n\nb"}
				return []byte(fillFormat(args[i+1], values) + "\n"), nil
			}
		}
		return nil, errors.New("no -F format in new-session args")
	})
	dialer := &lazyDialer{next: func(int) (controlTransport, error) { return nil, ErrNoServer }}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	session, err := tmux.NewSession(&SessionOptions{Name: "odd"})
	if err != nil {
		t.Fatalf("NewSession returned error: %v", err)
	}
	if session.Id != "$7" || session.Path != "/tmp/a\n\nb" {
		t.Fatalf("exec-path record was not preserved: id=%q path=%q", session.Id, session.Path)
	}
}
