package fstool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/eino/schema"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Deps are the ports the filesystem and cloud-space tools use.
type Deps struct {
	Images          toolbase.ImageStore
	CloudSpace      toolbase.CloudSpace
	Conversation    toolbase.ConversationImages
	Clock           kernel.Clock
	MaxFileSize     int64
	LocalMemoryRoot *localroot.Root
}

// CoreTools returns Read, Write, Delete, Edit, Glob, Tree, Grep, Copy, and Move.
func CoreTools(d Deps) []toolrt.Tool {
	return []toolrt.Tool{
		readFile(d.Images, d.CloudSpace, d.Conversation),
		writeFile(d.CloudSpace, d.LocalMemoryRoot),
		deleteFile(d.CloudSpace, d.LocalMemoryRoot),
		editFile(d.CloudSpace, d.LocalMemoryRoot),
		globFiles(d.CloudSpace),
		treeTool(d.CloudSpace),
		grepFiles(d.Images, d.Conversation, d.CloudSpace),
		copyTool(d),
		moveTool(d.CloudSpace, d.Clock),
	}
}

// SpaceInfoTools returns FileInfo and FileDownloadLink when CloudSpace is enabled.
func SpaceInfoTools(d Deps) []toolrt.Tool {
	if d.CloudSpace == nil {
		return nil
	}
	return []toolrt.Tool{
		fileInfoTool(d.CloudSpace),
		fileDownloadLinkTool(d.CloudSpace, d.Clock),
	}
}

// resultJSON encodes v compactly without escaping HTML characters.
func resultJSON(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// isAgentsPath reports whether a normalized space path targets the protected
// .agents/ hierarchy (memories, skills, and internal metadata).
func isAgentsPath(p string) bool {
	p = strings.Trim(p, "/")
	return p == ".agents" || strings.HasPrefix(p, ".agents/")
}

// IsDeletedAttachmentErr reports whether err indicates a revoked/deleted
// attachment object (files/domain.ErrObjectDeleted).
func IsDeletedAttachmentErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, filesdomain.ErrObjectDeleted) || strings.Contains(err.Error(), "files: object deleted")
}

// isDeleteConfirmErr reports whether err is a delete-confirmation conflict
// from files/app refusing deletion of referenced space entries.
func isDeleteConfirmErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, filesdomain.ErrDeleteConfirmationRequired) || strings.Contains(err.Error(), "files: delete confirmation required")
}

// spacePathArg parses a space:/ file reference (or a relative space path) for
// FileInfo and FileDownloadLink, rejecting directories, attachments, and
// unknown schemes.
func spacePathArg(raw string) (filesdomain.Path, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return filesdomain.Path{}, errors.New("path is required")
	}
	ref, err := resourceuri.Parse(raw)
	_, afterColon, _ := strings.Cut(raw, ":")
	switch {
	case errors.Is(err, resourceuri.ErrUnknownScheme) && !strings.HasPrefix(afterColon, "/"):
		return filesdomain.ParsePath(strings.Trim(raw, "/"))
	case err != nil:
		return filesdomain.Path{}, err
	case ref.Kind == resourceuri.KindSpace:
		if ref.Dir {
			return filesdomain.Path{}, domain.DirError(raw)
		}
		return filesdomain.ParsePath(ref.Path)
	case ref.Kind == resourceuri.KindPath:
		if strings.HasSuffix(raw, "/") {
			return filesdomain.Path{}, domain.DirError(raw)
		}
		return filesdomain.ParsePath(strings.Trim(raw, "/"))
	default:
		return filesdomain.Path{}, fmt.Errorf("%w: %s is not a space:/ path", filesdomain.ErrInvalidPath, raw)
	}
}

func spaceInfoTraits() tool.Traits {
	t := toolbase.Pure(toolbase.GroupFS, tool.Yes, tool.Needs{})
	t.NoSpill = true
	return t
}

type pathArgs struct {
	Path string `json:"path"`
}

func fileInfoTool(space toolbase.CloudSpace) toolrt.Tool {
	return toolbase.NewFn(
		toolbase.Info(domain.ToolFileInfo, "Get a file's size in bytes and content type, plus its ID and modification time when available. Use Tree or Glob for directories.", map[string]*schema.ParameterInfo{
			"path": toolbase.Str("Path of the file in space:/ (e.g. space:/docs/report.pdf)."),
		}, "path"),
		spaceInfoTraits(),
		func(ctx context.Context, sc toolrt.Scope, args string) (string, error) {
			if space == nil {
				return "", errCloudUnavailable
			}
			if !FSPerms(sc, space).AllowSpaceFS {
				return "", errSpaceFSDenied
			}
			var a pathArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", err
			}
			p, err := spacePathArg(a.Path)
			if err != nil {
				return "", err
			}
			if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, p.String()); err != nil {
				return "", err
			}
			v, err := space.Stat(ctx, sc.Owner, p)
			if err != nil {
				return "", fmt.Errorf("file info: %w", err)
			}
			mod := ""
			if !v.Modified.IsZero() {
				mod = v.Modified.Format(time.RFC3339)
			}
			return resultJSON(struct {
				Path        string `json:"path"`
				FileID      string `json:"file_id,omitempty"`
				Size        int64  `json:"size"`
				ContentType string `json:"content_type"`
				ModTime     string `json:"mod_time,omitempty"`
			}{
				Path:        resourceuri.FormatSpace(p.String()),
				FileID:      string(v.FileID),
				Size:        v.Size,
				ContentType: v.MediaType,
				ModTime:     mod,
			})
		},
	)
}

func fileDownloadLinkTool(space toolbase.CloudSpace, clock kernel.Clock) toolrt.Tool {
	return toolbase.NewFn(
		toolbase.Info(domain.ToolFileDownloadLink, "Generate a temporary download URL for a file in space:/. Returns url and expires_in (lifetime in seconds).", map[string]*schema.ParameterInfo{
			"path": toolbase.Str("Path of the file in space:/ (e.g. space:/docs/report.pdf)."),
		}, "path"),
		spaceInfoTraits(),
		func(ctx context.Context, sc toolrt.Scope, args string) (string, error) {
			if space == nil {
				return "", errCloudUnavailable
			}
			if !FSPerms(sc, space).AllowSpaceFS {
				return "", errSpaceFSDenied
			}
			var a pathArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", err
			}
			p, err := spacePathArg(a.Path)
			if err != nil {
				return "", err
			}
			if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, p.String()); err != nil {
				return "", err
			}
			type downloadLinkOut struct {
				Path      string `json:"path"`
				URL       string `json:"url"`
				ExpiresIn int    `json:"expires_in,omitempty"`
			}
			s, _, err := space.URL(ctx, sc.Owner, p)
			if err != nil {
				return "", fmt.Errorf("generate download link: %w", err)
			}
			secs := 0
			if !s.ExpiresAt.IsZero() && clock != nil {
				secs = max(int((s.ExpiresAt.Sub(clock.Now())+time.Second/2)/time.Second), 0)
			}
			return resultJSON(downloadLinkOut{
				Path:      resourceuri.FormatSpace(p.String()),
				URL:       s.URL,
				ExpiresIn: secs,
			})
		},
	)
}
