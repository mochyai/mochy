package toolbase

import (
	"strings"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// CompletionNoticeKey is the inbox idempotency key of the completion notice
// for background execution exec. Both completion delivery and ended-session
// write_stdin lookup derive the notice key and item ID from it.
func CompletionNoticeKey(exec kernel.ExecID) inboxdomain.IdempotencyKey {
	return inboxdomain.IdempotencyKey(exec)
}

// TaskNotice names background task exec and how it ended, in the status
// vocabulary the model has always read (completed, failed, cancelled).
// run writes it for background calls and background delegations alike.
func TaskNotice(exec kernel.ExecID, s execdomain.Status) inboxdomain.Notice {
	return inboxdomain.Notice{Source: "background_task:" + string(exec), Status: string(s), TaskID: string(exec)}
}

// AwaitingInputNotice is the text and notice of background session exec
// that went quiet on what looks like a prompt, quoting tail; the task
// still runs.
func AwaitingInputNotice(exec kernel.ExecID, tail string) (string, inboxdomain.Notice) {
	return domain.AwaitingInputText(string(exec), tail), inboxdomain.Notice{Source: "background_task:" + string(exec), Status: "running", TaskID: string(exec), Tail: tail}
}

// OrNoOutput keeps a notice's text non-empty for a task that printed nothing.
func OrNoOutput(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(no output)"
	}
	return s
}
