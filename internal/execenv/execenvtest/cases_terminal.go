package execenvtest

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/testkit"
)

var terminalCases = []testCase{
	{"TerminalEchoAndResize", testTerminalEchoAndResize},
	{"TerminalCloseOnDisconnect", testTerminalCloseOnDisconnect},
}

var termSpec = execenv.TermSpec{Argv: []string{"sh"}, Env: []string{"TERM=dumb", "PS1=$ "}, Rows: 24, Cols: 80}

// screen collects a terminal's output until Read fails.
type screen struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	done chan error
}

func attach(t *testing.T, s Subject, ref execenv.Ref) (execenv.Terminal, *screen) {
	t.Helper()
	term, err := s.Driver.Provisioner.AttachTerminal(testCtx(t), ref, termSpec)
	must(t, "AttachTerminal", err)
	if term == nil {
		t.Fatal("AttachTerminal returned nil terminal")
	}
	assertNotTypedNil(t, "AttachTerminal", term)
	t.Cleanup(func() { term.Close() })
	assertNotTypedNil(t, "Terminal.Waiter()", term.Waiter())
	sc := &screen{done: make(chan error, 1)}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := term.Read(b)
			sc.mu.Lock()
			sc.buf.Write(b[:n])
			sc.mu.Unlock()
			if err != nil {
				sc.done <- err
				return
			}
		}
	}()
	return term, sc
}

func (sc *screen) wait(t *testing.T, want string) {
	t.Helper()
	testkit.Eventually(t, "terminal output "+want, testkit.Patience, func() bool {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		return strings.Contains(sc.buf.String(), want)
	})
}

func typeLine(t *testing.T, term execenv.Terminal, line string) {
	t.Helper()
	if _, err := io.WriteString(term, line+"\n"); err != nil {
		t.Fatalf("write %q: %v", line, err)
	}
}

func testTerminalEchoAndResize(t *testing.T, s Subject) {
	ref := ensure(t, s).ref
	term, sc := attach(t, s, ref)
	// Markers are computed by the shell, so echo of the typed line cannot match.
	typeLine(t, term, `echo "got-$((40+2))"`)
	sc.wait(t, "got-42")
	typeLine(t, term, askSize)
	sc.wait(t, "size-24x80")
	must(t, "Resize", term.Resize(testCtx(t), 40, 100))
	sc.waitSize(t, term, "size-40x100")
	sc.wait(t, "stty size") // the typed line was echoed back
}

// askSize has the shell print the terminal's size as size-<rows>x<cols>.
const askSize = `echo "size-$(stty size | tr ' ' x)"`

var sizeReply = regexp.MustCompile(`size-[0-9]+x[0-9]+`)

// waitSize asks the shell for the terminal's size until it answers want. A
// resize reaches the shell asynchronously on some terminals (a Windows
// pseudoconsole applies it on a thread of its own), so an answer given just
// after Resize may still be the old size; each answer gets one more ask.
func (sc *screen) waitSize(t *testing.T, term execenv.Terminal, want string) {
	t.Helper()
	asked := -1
	testkit.Eventually(t, "terminal output "+want, testkit.Patience, func() bool {
		sc.mu.Lock()
		out := sc.buf.String()
		sc.mu.Unlock()
		if strings.Contains(out, want) {
			return true
		}
		if n := len(sizeReply.FindAllString(out, -1)); n > asked {
			asked = n
			typeLine(t, term, askSize)
		}
		return false
	})
}

func testTerminalCloseOnDisconnect(t *testing.T, s Subject) {
	wd := ensure(t, s)
	term, sc := attach(t, s, wd.ref)
	typeLine(t, term, "echo $$ > termpid")
	pid := waitFile(t, wd.w, "termpid")
	must(t, "Close", term.Close())
	select {
	case err := <-sc.done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Read after Close: %v, want io.EOF", err)
		}
	case <-time.After(testkit.Patience):
		t.Fatal("Read did not end after Close")
	}
	testkit.Eventually(t, "terminal shell "+pid+" to end", testkit.Patience, func() bool { return !alive(t, wd.w, pid) })
}
