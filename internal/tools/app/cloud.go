package app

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
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// startsInBackground reports whether name honours run_in_background: such a
// call moves to the background as soon as it starts.
func startsInBackground(name tool.ToolName) bool {
	return name == domain.ToolCopy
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

// isDeletedAttachmentErr reports whether err indicates a revoked/deleted
// attachment object (files/domain.ErrObjectDeleted).
func isDeletedAttachmentErr(err error) bool {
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
	t := pure(GroupFS, tool.Yes, tool.Needs{})
	t.NoSpill = true
	return t
}

type pathArgs struct {
	Path string `json:"path"`
}

func fileInfoTool(space CloudSpace) fn {
	return fn{
		info: info(domain.ToolFileInfo, "Get a file's size in bytes and content type, plus its ID and modification time when available. Use Tree or Glob for directories.", map[string]*schema.ParameterInfo{
			"path": str("Path of the file in space:/ (e.g. space:/docs/report.pdf)."),
		}, "path"),
		traits: spaceInfoTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (string, error) {
			if space == nil {
				return "", errCloudUnavailable
			}
			if !fsPerms(sc, space).AllowSpaceFS {
				return "", errSpaceFSDenied
			}
			var a pathArgs
			if err := decode(args, &a); err != nil {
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
	}
}

func fileDownloadLinkTool(space CloudSpace, clock kernel.Clock) fn {
	return fn{
		info: info(domain.ToolFileDownloadLink, "Generate a temporary download URL for a file in space:/. Returns url and expires_in (lifetime in seconds).", map[string]*schema.ParameterInfo{
			"path": str("Path of the file in space:/ (e.g. space:/docs/report.pdf)."),
		}, "path"),
		traits: spaceInfoTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (string, error) {
			if space == nil {
				return "", errCloudUnavailable
			}
			if !fsPerms(sc, space).AllowSpaceFS {
				return "", errSpaceFSDenied
			}
			var a pathArgs
			if err := decode(args, &a); err != nil {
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
	}
}
