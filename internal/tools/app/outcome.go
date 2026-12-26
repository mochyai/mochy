package app

import (
	"context"
	"errors"
	"strings"

	"github.com/cloudwego/eino/schema"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// CallOutcome is how the execution of a call that ended with o ends, in
// the foreground and the background alike: an error the tool returned
// for a cancelled or expired context is cancelled or timed out, any other
// error result failed, and so is a result whose work failed. A stop the
// run recorded is the caller's to apply first.
func CallOutcome(o toolrt.Outcome) execdomain.Outcome {
	switch {
	case o.IsError && errors.Is(o.Err, context.Canceled):
		return execdomain.Outcome{Status: execdomain.Cancelled}
	case o.IsError && errors.Is(o.Err, context.DeadlineExceeded):
		return execdomain.TimedOutOutcome("")
	case o.IsError || o.Failed:
		return execdomain.Outcome{Status: execdomain.Failed}
	}
	return execdomain.Outcome{Status: execdomain.Completed}
}

// shape fits the text of a final result of tool name for the model. A
// long result is saved to blob attachment storage (never waking or writing
// into a machine) and previewed with an attachment:/ reference; when storage
// is unavailable or fails, the preview says it was not saved.
func shape(ctx context.Context, name tool.ToolName, images ImageStore, owner kernel.OwnerID, exec kernel.ExecID, o toolrt.Outcome) toolrt.Outcome {
	if o.Deferred != nil || o.Result == nil {
		return o
	}
	text := toolbase.ResultText(o.Result)
	if len(text) <= domain.ResultLimit {
		return o
	}
	var (
		out      string
		card     domain.Output
		filePart *schema.ToolOutputPart
	)
	switch {
	case images == nil:
		out, card = domain.UnsavedText(name, text, domain.UnsavedNoStore), domain.UnsavedOutput(name, text, domain.UnsavedNoStore)
	default:
		attachIdx := 0
		for _, p := range o.Result.Parts {
			if p.Type == schema.ToolPartTypeImage || p.Type == schema.ToolPartTypeFile {
				attachIdx++
			}
		}
		s := domain.ShapeText(name, text, wire.PendingAttachmentRef(attachIdx))
		const mime = "text/plain; charset=utf-8"
		key, err := images.PutImage(ctx, owner, mime, strings.NewReader(s.Saved))
		if err != nil {
			out, card = domain.UnsavedText(name, text, domain.UnsavedFailed), domain.UnsavedOutput(name, text, domain.UnsavedFailed)
		} else {
			out, o.Spill, card = s.Text, s.Spill, s.Output
			fp := msg.ToolFilePart(key, string(exec)+".txt", mime, int64(len(s.Saved)))
			filePart = &fp
		}
	}
	o.Display = toolbase.WithDisplay(o.Display, domain.OutputKey, card)
	parts := []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: out}}
	for _, p := range o.Result.Parts {
		if p.Type != schema.ToolPartTypeText {
			parts = append(parts, p)
		}
	}
	if filePart != nil {
		parts = append(parts, *filePart)
	}
	o.Result = &schema.ToolResult{Parts: parts}
	return o
}
