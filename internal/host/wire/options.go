package wire

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"time"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/hostui"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/obs/otlp"
	"github.com/mochyai/mochy/internal/push/apns"
	"github.com/mochyai/mochy/internal/push/relay"
	titlesdomain "github.com/mochyai/mochy/internal/titles/domain"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// Options are what a binary injects beyond the catalog (decision M25).
type Options struct {
	Extension Extension
	// LocalMachine registers and connects desktop's local machine; cmd/desktop
	// supplies it because inproc links only there. managedRoot is the shared
	// local memory root when memory is enabled (nil otherwise).
	LocalMachine func(ctx context.Context, svc *machineapp.Service, owner kernel.OwnerID, install string, managedRoot *localroot.Root) (io.Closer, error)
	// HostUI is the screen of the server's own host (hostui); nil, as on a
	// server whose pages reach remote browsers, offers none.
	HostUI hostui.UI
	// FgWindow is how long a delegation stays in the foreground; zero is
	// DefaultFgWindow.
	FgWindow time.Duration
	// WebAllowPrivate lets WebFetch reach private networks; RawConfig's
	// WebFetchAllowPrivate turns it on as well.
	WebAllowPrivate bool
	// Web is the deployment's default hosted search and fetch providers,
	// what a user on auto gets; none of either is the zero value, when a
	// search falls to the conversation model's and a fetch is made
	// directly behind the dial guard. WebSearch and WebFetch are
	// registered either way.
	Web toolsapp.Deployment
	// Version is the build version GET /api/health reports.
	Version string
	// Frontend holds the built frontend host serves outside /api/; nil
	// serves none.
	Frontend fs.FS
	// Deploy is the deployment config's eino block; nil configures no
	// catalog or channel defaults, and agent defaults that enable every
	// tool group.
	Deploy *DeployConfig
	// SkillsDirs is the comma-separated global skill directories (the old
	// SKILLS_DIRS); empty has no global skills.
	SkillsDirs string
	// SiteURL is this deployment's site address, which known channels'
	// requests may carry (OpenRouter's HTTP-Referer); empty sends none.
	SiteURL string
	// BaseURL is the backend's public address (the old server.base_url).
	// The terminal WebSocket accepts its origin and SiteURL's besides the
	// request's own, as the old server did.
	BaseURL string
	// ModelAttachmentKey opts in to stable model reads at BaseURL.
	ModelAttachmentKey kernel.Secret
	// ModelEdge opts in to stateless direct edge signing for immutable
	// model attachments on S3-backed deployments.
	ModelEdge filesapp.ModelEdgeConfig
	// Memory is the deployment's memory configuration; memory is off
	// unless it has Enabled.
	Memory memorydomain.Config
	// MemoryLockDir is the external cross-process lock directory for MemoryDir
	// (must live outside MemoryDir and stay independent of stateDir so two
	// distinct state directories pointing at the same physical memory root
	// contend on one lock). Empty disables the cross-process lockfile.
	MemoryLockDir string
	// Titles is the deployment's background session title summarization
	// configuration; background summarization is off unless it has Enabled.
	// The SetSessionTitle tool stays registered either way.
	Titles titlesdomain.Config
	// RetryBackoff replaces the wait before each retry of a model call; nil
	// is the retry curve (model/domain.Backoff).
	RetryBackoff func(attempt int) time.Duration
	// Machines turns user machines on; nil leaves them off.
	Machines *Machines
	// TrustedProxies are the reverse-proxy CIDRs whose forwarded client-IP
	// headers (X-Forwarded-For, X-Real-IP, CF-Connecting-IP) are trusted.
	TrustedProxies httpkit.TrustedProxies
	// DisableCloudSpace turns off cloud space tools, routes, user skills, and
	// space:/ reads while keeping chat attachments and local image reads
	// working. Zero value (false) leaves cloud space enabled.
	DisableCloudSpace bool
	// ModelCatalogURL, when non-empty, enables periodic and on-demand remote
	// refresh of the built-in model catalog JSON (models.json). Empty disables
	// remote fetches (tests stay offline).
	ModelCatalogURL string
	// OnMetrics, when non-nil, is called during Assemble with the process
	// Prometheus metrics handler so binaries with a loopback pprof listener can
	// serve /metrics alongside /debug/pprof/ without a global singleton.
	OnMetrics func(http.Handler)
	// OTLP, when non-nil, enables batched OTLP/HTTP JSON export of completed
	// spans. Nil keeps tracing local-only (W3C traceparent propagation and
	// trace_id/span_id log correlation with zero outbound export).
	OTLP *otlp.Config
	// Push, when non-nil, enables native iOS APNs device push and Live Activity
	// delivery (direct APNs or via a self-hosted wake relay). Nil leaves push
	// completely off (+0 SQL statements per round).
	Push *PushConfig
}

// PushConfig configures push delivery for a deployment: either direct APNs
// credentials (optionally also hosting the stateless wake relay endpoint) or an
// outbound stateless wake relay client. APNs and Relay are mutually exclusive,
// and ServeRelay requires APNs.
type PushConfig struct {
	APNs       *apns.Config
	Relay      *relay.ClientConfig
	ServeRelay *relay.ServerConfig
}

// Validate checks that the push delivery configuration is internally
// consistent and that its selected sub-configuration is valid.
func (c *PushConfig) Validate() error {
	if c == nil || (c.APNs == nil && c.Relay == nil && c.ServeRelay == nil) {
		return nil
	}
	if c.APNs != nil && c.Relay != nil {
		return fmt.Errorf("%w: push cannot enable both APNs and relay client", hostdomain.ErrInvalidConfig)
	}
	if c.ServeRelay != nil && c.APNs == nil {
		return fmt.Errorf("%w: push relay server requires APNs credentials", hostdomain.ErrInvalidConfig)
	}
	if c.APNs != nil {
		if err := apns.Check(*c.APNs); err != nil {
			return fmt.Errorf("%w: push: %w", hostdomain.ErrInvalidConfig, err)
		}
	}
	if c.Relay != nil {
		if err := relay.CheckClientConfig(*c.Relay); err != nil {
			return fmt.Errorf("%w: push: %w", hostdomain.ErrInvalidConfig, err)
		}
	}
	return nil
}
