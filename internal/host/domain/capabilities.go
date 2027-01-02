package domain

import "slices"

// Optional says which optional backends and runtime isolation facts are active.
type Optional struct {
	WebSearch          bool
	BlobPublicOrigin   string
	CloudSpace         bool
	Extensions         []string
	Memory             bool
	Pairing            bool
	MachinesEnabled    bool
	ClientExecutor     bool
	IsolationAvailable bool
	StrongIsolation    bool
}

// Capabilities are deployment-level facts derived once at boot. The public
// HTTP view exposes a subset. No account switch or credential belongs here.
type Capabilities struct {
	Form               Form
	Identity           string // identity Provider.ID()
	Sandboxes          []SandboxProviderID
	SandboxTiers       []string
	SandboxProfiles    []string
	PreviewMode        string // "isolated_proxy" | "disabled"
	IsolationAvailable bool
	StrongIsolation    bool
	WebSearch          bool
	BlobPublicURL      bool   // blob signed URLs reachable from the public internet
	BlobPublicOrigin   string // origin of public signed blob URLs when BlobPublicURL is true
	CloudSpace         bool
	Extensions         []string
	Memory             bool // the memory service runs, so its sections and readiness are served
	Pairing            bool // other computers may pair, regardless of which ones are online
	MachinesEnabled    bool // local host or paired machines are enabled on this deployment
	ClientExecutor     bool // browser direct-send executor is enabled on this deployment
}

// DeriveCapabilities is pure; the sandboxes and policy come from plan.
func DeriveCapabilities(plan DeploymentPlan, opt Optional) Capabilities {
	var (
		sb       []SandboxProviderID
		tiers    []string
		profiles []string
	)
	if plan.Sandbox != "" {
		sb = []SandboxProviderID{plan.Sandbox}
		tiers = slices.Clone(plan.SandboxPolicy.AllowedTiers)
		profiles = slices.Clone(plan.SandboxPolicy.AllowedProfiles)
	}
	previewMode := plan.SandboxPolicy.PreviewMode
	if previewMode == "" {
		previewMode = PreviewModeDisabled
	}
	isolationAvail := plan.Sandbox != "" && opt.IsolationAvailable
	strongIso := isolationAvail && opt.StrongIsolation
	blobPublicURL := plan.Blob == BlobS3 && (plan.Cfg.PresignEndpoint != "" || plan.Cfg.PresignPublicOrigin != "")
	var blobPublicOrigin string
	if blobPublicURL {
		blobPublicOrigin = opt.BlobPublicOrigin
	}
	return Capabilities{
		Form:               plan.Form,
		Identity:           string(plan.Identity),
		Sandboxes:          sb,
		SandboxTiers:       tiers,
		SandboxProfiles:    profiles,
		PreviewMode:        previewMode,
		IsolationAvailable: isolationAvail,
		StrongIsolation:    strongIso,
		WebSearch:          opt.WebSearch,
		BlobPublicURL:      blobPublicURL,
		BlobPublicOrigin:   blobPublicOrigin,
		CloudSpace:         opt.CloudSpace,
		Extensions:         slices.Clone(opt.Extensions),
		Memory:             opt.Memory,
		Pairing:            opt.Pairing,
		MachinesEnabled:    opt.MachinesEnabled || opt.Pairing,
		ClientExecutor:     opt.ClientExecutor,
	}
}
