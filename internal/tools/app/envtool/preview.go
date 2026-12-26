package envtool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolPreview manages preview grants in the active environment.
const ToolPreview = domain.ToolPreview

type previewToolResult struct {
	PreviewID string `json:"preview_id"`
	WorldID   string `json:"world_id,omitempty"`
	Port      int    `json:"port"`
	Path      string `json:"path"`
	Title     string `json:"title,omitempty"`
	ExpiresAt string `json:"expires_at"`
}

// PreviewDisplay adds the UI-only ticket endpoint to the model's summary.
type PreviewDisplay struct {
	previewToolResult
	OpenTicketPath string `json:"open_ticket_path"`
}

func previewResult(g envdomain.PreviewGrant) previewToolResult {
	return previewToolResult{PreviewID: g.ID, WorldID: g.WorldID, Port: int(g.Port), Path: g.InitialPath, Title: g.Title, ExpiresAt: g.ExpiresAt.UTC().Format(time.RFC3339)}
}

const previewDesc = `Manage HTTP/WebSocket previews in the current environment. For user-facing services, verify the localhost port is listening, then proactively open a preview. Skip services used only for internal tests.`

type previewArgs struct {
	Action     string `json:"action"`
	Port       int    `json:"port"`
	Path       string `json:"path"`
	TTLMinutes int    `json:"ttl_minutes"`
	Title      string `json:"title"`
	PreviewID  string `json:"preview_id"`
}

func previewTool(previews *envapp.Previews, cur *envapp.ResolveWorld) toolrt.Tool {
	return toolbase.NewOutcomeTool(
		toolbase.Info(ToolPreview, previewDesc, map[string]*schema.ParameterInfo{
			"action":      {Type: schema.String, Enum: []string{"open", "list", "close"}, Desc: "open creates or reuses a preview for the same port and path. list shows active previews. close revokes access without stopping the service (closed=false if already inactive)."},
			"port":        toolbase.Integer("TCP port (1–65535), required for open."),
			"path":        toolbase.Str("Initial URL path for open, starting with / (default /)."),
			"ttl_minutes": toolbase.Integer("Set only if requested. Lifetime in minutes for a new preview (default 120, maximum 1440)."),
			"title":       toolbase.Str("Optional label for a new preview."),
			"preview_id":  toolbase.Str("ID from open or list (required for close)."),
		}, "action"),
		tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: toolbase.GroupShell, NoSpill: true},
		func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var in previewArgs
			if err := toolbase.Decode(args, &in); err != nil {
				return toolbase.ErrorOutcome(err), nil
			}
			in.PreviewID = strings.TrimSpace(in.PreviewID)
			switch in.Action {
			case "open":
				if in.Port < 1 || in.Port > 65535 {
					return toolbase.ErrorOutcome(envdomain.ErrInvalidPreviewPort), nil
				}
			case "close":
				if in.PreviewID == "" {
					return toolbase.ErrorOutcome(errors.New("close requires preview_id")), nil
				}
			case "list":
			default:
				return toolbase.ErrorOutcome(errors.New("action must be open, list, or close")), nil
			}
			req, err := resolvePreviewTarget(ctx, cur, sc, in.Action == "open")
			if err != nil {
				return toolbase.Settle(ctx, err)
			}
			p := kernel.Principal{Owner: sc.Owner}
			switch in.Action {
			case "list":
				grants, err := previews.ListForTarget(ctx, p, req)
				if err != nil {
					return toolbase.Settle(ctx, err)
				}
				items := make([]previewToolResult, 0, len(grants))
				for _, g := range grants {
					items = append(items, previewResult(g))
				}
				return toolbase.TextOutcome(jsonText(map[string]any{"previews": items})), nil
			case "close":
				closed, err := previews.CloseForTarget(ctx, p, req, in.PreviewID)
				if err != nil {
					return toolbase.Settle(ctx, err)
				}
				return toolbase.TextOutcome(jsonText(map[string]any{
					"preview_id": in.PreviewID, "closed": closed,
					"status": "inactive", "service": "unchanged",
				})), nil
			}
			req.Port = uint16(in.Port)
			req.InitialPath = in.Path
			req.Title = in.Title
			if in.TTLMinutes > 0 {
				req.TTL = time.Duration(min(in.TTLMinutes, 1440)) * time.Minute
			}
			g, reused, err := previews.Open(ctx, p, req)
			if err != nil {
				return toolbase.Settle(ctx, err)
			}
			result := previewResult(g)
			disp := PreviewDisplay{previewToolResult: result, OpenTicketPath: "/api/environments/previews/" + g.ID + "/open-ticket"}
			o := toolbase.TextOutcome(jsonText(struct {
				previewToolResult
				Status   string `json:"status"`
				Reused   bool   `json:"reused"`
				Delivery string `json:"delivery"`
			}{result, "active", reused, "The preview link is available in chat."}))
			o.Display, err = json.Marshal(map[string]PreviewDisplay{"preview": disp})
			if err != nil {
				return toolrt.Outcome{}, fmt.Errorf("encode preview display: %w", err)
			}
			return o, nil
		},
	)
}

func resolvePreviewTarget(ctx context.Context, cur *envapp.ResolveWorld, sc toolrt.Scope, open bool) (envapp.CreatePreviewReq, error) {
	p := kernel.Principal{Owner: sc.Owner}
	if cur == nil {
		return envapp.CreatePreviewReq{}, errors.New("no active environment is available for preview")
	}
	c, err := cur.Current(ctx, p, sc.Branch)
	if err != nil {
		return envapp.CreatePreviewReq{}, err
	}
	req := envapp.CreatePreviewReq{CallerBoundary: c.Boundary, CallerMountedWorlds: c.MountedWorlds, CallerMountedMachines: c.MountedMachines}
	// Resolving a lazy call world can start a machine. Listing and closing only need its identity.
	if open && sc.World != nil {
		target, err := envapp.ResolveCallTarget(ctx, sc.World)
		if err != nil {
			return envapp.CreatePreviewReq{}, err
		}
		if target.Machine != "" {
			req.TargetKind, req.MachineID = envdomain.TargetLocalHost, target.Machine
			return req, nil
		}
		if target.WorldID != "" {
			req.TargetKind, req.WorldID = envdomain.TargetSandbox, target.WorldID
			return req, nil
		}
	}
	switch c.Kind {
	case envapp.CurrentMachine:
		req.TargetKind, req.MachineID = envdomain.TargetLocalHost, kernel.MachineID(c.ID)
	case envapp.CurrentSandbox:
		req.TargetKind, req.WorldID = envdomain.TargetSandbox, c.WorldID
		if req.WorldID == "" {
			req.WorldID = c.ID
		}
		if req.WorldID == "" {
			return envapp.CreatePreviewReq{}, errors.New("no active sandbox environment exists yet; start the service with exec_command first")
		}
	default:
		return envapp.CreatePreviewReq{}, errors.New("no active environment is available for preview")
	}
	return req, nil
}
