package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// focusJSON is a focus: kind "none", kind "machine" with machine_id, or
// kind "sandbox" with world_id / environment_id.
type focusJSON struct {
	Kind        string `json:"kind"`
	Machine     string `json:"machine_id,omitempty"`
	Environment string `json:"environment_id,omitempty"`
	WorldID     string `json:"world_id,omitempty"`
}

const (
	focusNone    = "none"
	focusMachine = "machine"
	focusSandbox = "sandbox"
)

func focusOut(f domain.Focus, worldID string) focusJSON {
	switch {
	case f.Machine != "":
		return focusJSON{Kind: focusMachine, Machine: string(f.Machine)}
	case f.OnSandbox() || worldID != "":
		return focusJSON{Kind: focusSandbox, Environment: app.ShortID(f.Sandbox.Handle), WorldID: worldID}
	}
	return focusJSON{Kind: focusNone}
}

func (j focusJSON) focus() (domain.Focus, error) {
	switch j.Kind {
	case focusNone:
		if j.Machine == "" && j.WorldID == "" {
			return domain.Focus{}, nil
		}
	case focusMachine:
		m, err := parseID[kernel.MachineID](j.Machine)
		return domain.Focus{Machine: m}, err
	}
	return domain.Focus{}, errBadRequest
}

type mountJSON struct {
	Machine    string    `json:"machine_id"`
	AttachedAt time.Time `json:"attached_at"`
}

type branchEnvJSON struct {
	Branch            string      `json:"branch_id"`
	Tree              string      `json:"tree_id"`
	Trust             string      `json:"trust,omitempty"`
	EnvLocked         bool        `json:"env_locked"`
	Focus             focusJSON   `json:"focus"`
	Mounts            []mountJSON `json:"mounts"`
	MountedWorlds     []string    `json:"mounted_worlds"`
	UnmountedMachines []string    `json:"unmounted_machines,omitempty"`
}

func branchEnvOut(s domain.BranchEnvSnapshot) branchEnvJSON {
	out := branchEnvJSON{
		Branch:        string(s.Branch),
		Tree:          string(s.Tree),
		Trust:         string(s.Boundary.EffectiveTrust()),
		EnvLocked:     s.EnvLocked,
		Focus:         focusOut(s.Focus, s.FocusWorldID),
		Mounts:        []mountJSON{},
		MountedWorlds: []string{},
	}
	for _, m := range s.Mounts {
		out.Mounts = append(out.Mounts, mountJSON{Machine: string(m.Machine), AttachedAt: m.AttachedAt})
	}
	if len(s.MountedWorlds) > 0 {
		out.MountedWorlds = append(out.MountedWorlds, s.MountedWorlds...)
	}
	for _, m := range s.UnmountedMachines {
		out.UnmountedMachines = append(out.UnmountedMachines, string(m))
	}
	return out
}

type mountReq struct {
	Machine string `json:"machine_id"`
	WorldID string `json:"world_id"`
}

type lockReq struct {
	Locked *bool `json:"locked"`
}

type defaultMachineReq struct {
	Machine *string `json:"machine_id"`
}

// defaultMachineJSON is the caller's effective default machine and this
// server's own host, "" for none, and whether a sandbox runs, the only
// place a choice of no machine still works.
type defaultMachineJSON struct {
	Machine       string `json:"machine_id"`
	Host          string `json:"host_id"`
	SandboxLocked bool   `json:"sandbox_locked,omitzero"`
	Sandbox       bool   `json:"sandbox"`
}

// target reads the authenticated caller and the {branch} path value.
func (h handler) target(w http.ResponseWriter, r *http.Request) (kernel.Principal, kernel.BranchID, bool) {
	p, ok := principal(w, r)
	if !ok {
		return p, "", false
	}
	b, err := parseID[kernel.BranchID](r.PathValue("branch"))
	if err != nil {
		h.writeErr(w, r, err, nil)
		return p, "", false
	}
	return p, b, true
}

func (h handler) getBranchEnv(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	if !ok {
		return
	}
	s, err := h.u.GetBranchEnv.Do(r.Context(), p, b)
	if err != nil {
		h.writeErr(w, r, err, h.u.NotFound)
		return
	}
	writeJSON(w, http.StatusOK, branchEnvOut(s))
}

func (h handler) setFocus(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	var req focusJSON
	if !ok || !h.decode(w, r, &req) {
		return
	}
	if req.Kind == focusSandbox {
		if req.Machine != "" {
			h.writeErr(w, r, errBadRequest, nil)
			return
		}
		wid := strings.TrimSpace(req.WorldID)
		if wid == "" {
			wid = strings.TrimSpace(req.Environment)
		}
		h.done(w, r, h.u.SetFocus.DoWorld(r.Context(), p, b, wid))
		return
	}
	f, err := req.focus()
	if err == nil {
		err = h.u.SetFocus.Do(r.Context(), p, b, f)
	}
	h.done(w, r, err)
}

func (h handler) setLock(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	var req lockReq
	if !ok || !h.decodeStrict(w, r, &req) {
		return
	}
	if req.Locked == nil {
		h.writeErr(w, r, errBadRequest, nil)
		return
	}
	if h.u.SetBranchLock == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "environment lock is not configured")
		return
	}
	snap, err := h.u.SetBranchLock.Do(r.Context(), p, b, *req.Locked)
	if err != nil {
		h.writeErr(w, r, err, h.u.NotFound)
		return
	}
	writeJSON(w, http.StatusOK, branchEnvOut(snap))
}

func (h handler) mount(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	var req mountReq
	if !ok || !h.decode(w, r, &req) {
		return
	}
	hasMachine := strings.TrimSpace(req.Machine) != ""
	hasWorld := strings.TrimSpace(req.WorldID) != ""
	if hasMachine == hasWorld {
		h.writeErr(w, r, errBadRequest, nil)
		return
	}
	if hasWorld {
		if h.u.MountWorld == nil {
			writeError(w, http.StatusServiceUnavailable, "sandbox_unavailable", app.ErrNoSandbox.Error())
			return
		}
		h.done(w, r, h.u.MountWorld.Do(r.Context(), p, b, strings.TrimSpace(req.WorldID)))
		return
	}
	m, err := parseID[kernel.MachineID](req.Machine)
	if err == nil {
		err = h.u.MountMachine.Do(r.Context(), p, b, m)
	}
	h.done(w, r, err)
}

func (h handler) detachWorld(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	if !ok {
		return
	}
	wid := strings.TrimSpace(r.PathValue("world"))
	if wid == "" {
		h.writeErr(w, r, errBadRequest, nil)
		return
	}
	if h.u.DetachWorld == nil {
		writeError(w, http.StatusNotImplemented, "not_configured", "world mounts are not configured")
		return
	}
	h.done(w, r, h.u.DetachWorld.Do(r.Context(), p, b, wid))
}

func (h handler) detachAll(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	if !ok {
		return
	}
	h.done(w, r, h.u.DetachMount.Clear(r.Context(), p, b))
}

func (h handler) detach(w http.ResponseWriter, r *http.Request) {
	p, b, ok := h.target(w, r)
	if !ok {
		return
	}
	m, err := parseID[kernel.MachineID](r.PathValue("machine"))
	if err == nil {
		err = h.u.DetachMount.Do(r.Context(), p, b, m)
	}
	h.done(w, r, err)
}

func (h handler) getDefault(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	v, err := h.u.Default.Get(r.Context(), p)
	if err != nil {
		h.writeErr(w, r, err, h.u.NotFound)
		return
	}
	writeJSON(w, http.StatusOK, defaultMachineJSON{Machine: string(v.Machine), Host: string(v.Host), Sandbox: v.Sandbox, SandboxLocked: v.SandboxLocked})
}

func (h handler) setDefault(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	var req defaultMachineReq
	if !ok || !h.decodeStrict(w, r, &req) {
		return
	}
	if req.Machine == nil {
		h.writeErr(w, r, errBadRequest, nil)
		return
	}
	raw := strings.TrimSpace(*req.Machine)
	var (
		m   kernel.MachineID
		err error
	)
	if raw != "" {
		m, err = parseID[kernel.MachineID](raw)
	}
	if err == nil {
		err = h.u.Default.Set(r.Context(), p, m)
	}
	h.done(w, r, err)
}

// done answers a command: 204 on success.
func (h handler) done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.writeErr(w, r, err, h.u.NotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
