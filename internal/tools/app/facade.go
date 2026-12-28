package app

import (
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/envtool"
	"github.com/mochyai/mochy/internal/tools/app/fstool"
	"github.com/mochyai/mochy/internal/tools/app/imagetool"
	"github.com/mochyai/mochy/internal/tools/app/shelltool"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/app/webtool"
)

// Re-exported subpackage types, constants, and constructors so external
// callers see an unchanged internal/tools/app surface.
type (
	// Shared toolbase ports
	Worlds             = toolbase.Worlds
	ImageStore         = toolbase.ImageStore
	CloudSpace         = toolbase.CloudSpace
	ConversationImages = toolbase.ConversationImages
	ModelCatalog       = toolbase.ModelCatalog

	// Shell tool ports
	Sessions = shelltool.Sessions
	Reads    = shelltool.Reads
	Notices  = shelltool.Notices

	// Web tools & settings
	WebRepo           = webtool.WebRepo
	StoredKey         = webtool.StoredKey
	WebUpdate         = webtool.WebUpdate
	ModelSearch       = webtool.ModelSearch
	HostedProviders   = webtool.HostedProviders
	Deployment        = webtool.Deployment
	WebDeps           = webtool.WebDeps
	Web               = webtool.Web
	SearchUnavailable = webtool.SearchUnavailable
	FetchUnavailable  = webtool.FetchUnavailable
	WebView           = webtool.WebView

	// Environment & preview tools
	EnvDeps        = envtool.EnvDeps
	PreviewDisplay = envtool.PreviewDisplay

	// Filesystem & cloud transfer tools
	CopyOutput = fstool.CopyOutput
	MoveOutput = fstool.MoveOutput

	// Image generation tools
	ImageModelRunner   = imagetool.ImageModelRunner
	ImageModelSettings = imagetool.ImageModelSettings
	ImageDeps          = imagetool.ImageDeps
	ImageGenDisplay    = imagetool.ImageGenDisplay
)

const (
	GroupFS    = toolbase.GroupFS
	GroupShell = toolbase.GroupShell
	GroupTodo  = toolbase.GroupTodo
	GroupWeb   = toolbase.GroupWeb
	GroupImage = toolbase.GroupImage

	ToolWebSearch = webtool.ToolWebSearch
	ToolWebFetch  = webtool.ToolWebFetch

	ToolPreview = envtool.ToolPreview

	ToolExecCommand = shelltool.ToolExecCommand
	ToolWriteStdin  = shelltool.ToolWriteStdin

	ToolReadFile   = fstool.ToolReadFile
	ToolWriteFile  = fstool.ToolWriteFile
	ToolDeleteFile = fstool.ToolDeleteFile
	ToolEditFile   = fstool.ToolEditFile
	ToolGlob       = fstool.ToolGlob
	ToolGrep       = fstool.ToolGrep
	ToolTree       = fstool.ToolTree

	ToolGenerateImage       = imagetool.ToolGenerateImage
	DefaultMaxImageGenCalls = imagetool.DefaultMaxImageGenCalls
)

func EnvTools(d EnvDeps) []toolrt.Tool     { return envtool.EnvTools(d) }
func ImageTools(d ImageDeps) []toolrt.Tool { return imagetool.ImageTools(d) }
func NewWeb(d WebDeps) (*Web, error)       { return webtool.NewWeb(d) }
func NewWebTools(s *Web) []toolrt.Tool     { return webtool.NewWebTools(s) }
func CompletionNoticeKey(exec kernel.ExecID) inboxdomain.IdempotencyKey {
	return toolbase.CompletionNoticeKey(exec)
}
func TaskNotice(exec kernel.ExecID, s execdomain.Status) inboxdomain.Notice {
	return toolbase.TaskNotice(exec, s)
}
func AwaitingInputNotice(exec kernel.ExecID, tail string) (string, inboxdomain.Notice) {
	return toolbase.AwaitingInputNotice(exec, tail)
}
func OrNoOutput(s string) string { return toolbase.OrNoOutput(s) }
