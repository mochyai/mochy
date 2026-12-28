package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
)

// messageJSON is the only message shape a client may post: user text as
// Content, or text and images as Parts in the part shape history reads
// return (wire.PartJSON, an image by exactly one of its key and inline
// data), never both. Role, tool calls and extras are the server's.
type messageJSON struct {
	Content string     `json:"content"`
	Parts   wire.Parts `json:"parts,omitempty"`
}

type postJSON struct {
	Key      string              `json:"key"`
	Message  *messageJSON        `json:"message"`
	ClientID string              `json:"client_id,omitempty"`
	Agent    *app.AgentSelection `json:"agent,omitempty"`
	Mount    *string             `json:"mount,omitempty"`
}

type newTreeFocusJSON struct {
	Kind      string `json:"kind"`
	MachineID string `json:"machine_id,omitempty"`
	WorldID   string `json:"world_id,omitempty"`
}

type newTreeEnvJSON struct {
	MachineIDs          []string          `json:"machine_ids,omitempty"`
	WorldIDs            []string          `json:"world_ids,omitempty"`
	UnmountedMachineIDs []string          `json:"unmounted_machine_ids,omitempty"`
	Focus               *newTreeFocusJSON `json:"focus,omitempty"`
}

// newTreeJSON extends postJSON with optional session-level env_policy
// ("" | "isolated"), explicit lock_env override, and initial multi-mount
// environment configuration for POST /trees.
type newTreeJSON struct {
	postJSON
	Environment *newTreeEnvJSON `json:"environment,omitempty"`
	EnvPolicy   string          `json:"env_policy,omitempty"`
	LockEnv     *bool           `json:"lock_env,omitempty"`
}

// sendJSON extends postJSON with queue and busy-branch options for
// POST /branches/{id}/messages.
type sendJSON struct {
	postJSON
	Queue      bool                 `json:"queue,omitempty"`
	Deliver    inboxdomain.Delivery `json:"deliver,omitempty"`
	RejectBusy bool                 `json:"reject_busy,omitempty"`
}

// forkJSON names the fork point by exactly one of From (node id), FromNo
// (message number) and FromRoot.
type forkJSON struct {
	postJSON
	From     kernel.NodeID `json:"from,omitempty"`
	FromNo   int64         `json:"from_no,omitempty"`
	FromRoot bool          `json:"from_root,omitempty"`
}

// regenerateJSON: AtNo is the user node to rerun from, 0 for the branch's
// last visible one; Tree, when given, must be the branch's.
type regenerateJSON struct {
	Key   string              `json:"key"`
	Tree  kernel.TreeID       `json:"tree,omitempty"`
	AtNo  int64               `json:"at_no,omitempty"`
	Agent *app.AgentSelection `json:"agent,omitempty"`
	Mount *string             `json:"mount,omitempty"`
}

// continueJSON accepts an admit key plus optional agent selection, mount
// change and channel-switch directives.
type continueJSON struct {
	Key           string              `json:"key"`
	Agent         *app.AgentSelection `json:"agent,omitempty"`
	Mount         *string             `json:"mount,omitempty"`
	SwitchChannel bool                `json:"switch_channel,omitempty"`
	Channel       string              `json:"channel,omitempty"`
}

// compactJSON accepts an admit key plus an optional agent selection.
type compactJSON struct {
	Key   string              `json:"key"`
	Agent *app.AgentSelection `json:"agent,omitempty"`
}

type keyJSON struct {
	Key string `json:"key"`
}

func (h *handler) send(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body sendJSON
	if err := decode(r, &body); err != nil {
		h.writeError(w, r, err)
		return
	}
	if body.Queue && body.RejectBusy {
		h.writeError(w, r, fmt.Errorf("%w: queue and reject_busy cannot both be set", errBadRequest))
		return
	}
	if body.Deliver != "" && body.Deliver != inboxdomain.DeliverNextCall && body.Deliver != inboxdomain.DeliverRunEnd {
		h.writeError(w, r, fmt.Errorf("%w: %q", inboxdomain.ErrInvalidDelivery, body.Deliver))
		return
	}
	in, err := h.buildSendInput(r.Context(), p.Owner, &body.postJSON, false)
	if err == nil {
		in.Branch, err = pathID[kernel.BranchID](r)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	in.Queue = body.Queue
	in.Deliver = body.Deliver
	in.RejectBusy = body.RejectBusy
	out, err := h.admission.Send(r.Context(), p, in)
	h.respondAdmit(w, r, p, in.Key, out, err)
}

func (h *handler) sendNowRoute(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body postJSON
	if err := decode(r, &body); err != nil {
		h.writeError(w, r, err)
		return
	}
	in, err := h.buildSendInput(r.Context(), p.Owner, &body, false)
	if err == nil {
		in.Branch, err = pathID[kernel.BranchID](r)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out, err := h.sendNow.Do(r.Context(), p, in)
	h.respondAdmit(w, r, p, in.Key, out, err)
}

func (h *handler) continueRun(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body continueJSON
	err := decode(r, &body)
	b, berr := pathID[kernel.BranchID](r)
	key, kerr := admitKey(body.Key)
	channel := strings.TrimSpace(body.Channel)
	if err = firstErr(err, berr, kerr); err == nil && channel != "" && !body.SwitchChannel {
		err = fmt.Errorf("%w: channel requires switch_channel", errBadRequest)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	sel, err := h.prepareAgent(r.Context(), p.Owner, body.Agent)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out, err := h.admission.ContinueWith(r.Context(), p, app.ContinueInput{
		Branch: b, Key: key, Agent: sel, Mount: trimmedMachine(body.Mount),
		SwitchChannel: body.SwitchChannel, Channel: channel,
	})
	h.respondAdmit(w, r, p, key, out, err)
}

func (h *handler) newTree(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body newTreeJSON
	if err := decode(r, &body); err != nil {
		h.writeError(w, r, err)
		return
	}
	if body.EnvPolicy != agentdomain.EnvPolicyDefault && body.EnvPolicy != agentdomain.EnvPolicyIsolated {
		h.writeError(w, r, fmt.Errorf("%w: invalid env_policy %q", errBadRequest, body.EnvPolicy))
		return
	}
	if body.Mount != nil && body.Environment != nil {
		h.writeError(w, r, fmt.Errorf("%w: mount and environment cannot both be set", errBadRequest))
		return
	}
	initEnv, err := parseNewTreeEnv(body.Environment)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	in, err := h.buildSendInput(r.Context(), p.Owner, &body.postJSON, true)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out, err := h.admission.AdmitRun(r.Context(), p, app.AdmitRunInput{
		Target: domain.NewTree(), Key: in.Key, Message: in.Message, Sent: in.Sent,
		ClientID: in.ClientID, Agent: in.Agent, Mount: in.Mount, InitialEnv: initEnv,
		EnvPolicy: body.EnvPolicy, LockEnv: body.LockEnv, ShareTargets: in.ShareTargets,
	})
	h.respondAdmit(w, r, p, in.Key, out, err)
}

func parseNewTreeEnv(raw *newTreeEnvJSON) (*envapp.InitialBranchEnvInput, error) {
	if raw == nil {
		return nil, nil
	}
	out := &envapp.InitialBranchEnvInput{
		WorldIDs: raw.WorldIDs,
	}
	for _, s := range raw.MachineIDs {
		id, err := kernel.ParseID[kernel.MachineID](strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("%w: machine_ids: %w", errBadRequest, err)
		}
		out.MachineIDs = append(out.MachineIDs, id)
	}
	for _, s := range raw.UnmountedMachineIDs {
		id, err := kernel.ParseID[kernel.MachineID](strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("%w: unmounted_machine_ids: %w", errBadRequest, err)
		}
		out.UnmountedMachineIDs = append(out.UnmountedMachineIDs, id)
	}
	if raw.Focus != nil {
		f := &envapp.InitialFocus{
			Kind:    strings.TrimSpace(raw.Focus.Kind),
			WorldID: strings.TrimSpace(raw.Focus.WorldID),
		}
		if mid := strings.TrimSpace(raw.Focus.MachineID); mid != "" {
			id, err := kernel.ParseID[kernel.MachineID](mid)
			if err != nil {
				return nil, fmt.Errorf("%w: focus.machine_id: %w", errBadRequest, err)
			}
			f.MachineID = id
		}
		out.Focus = f
	}
	return out, nil
}

func (h *handler) fork(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body forkJSON
	if err := decode(r, &body); err != nil {
		h.writeError(w, r, err)
		return
	}
	t, terr := pathID[kernel.TreeID](r)
	target, ferr := forkTarget(t, body)
	if err := firstErr(terr, ferr); err != nil {
		h.writeError(w, r, err)
		return
	}
	in, err := h.buildSendInput(r.Context(), p.Owner, &body.postJSON, false)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out, err := h.admission.AdmitRun(r.Context(), p, app.AdmitRunInput{
		Target: target, Key: in.Key, Message: in.Message, Sent: in.Sent,
		ClientID: in.ClientID, Agent: in.Agent, Mount: in.Mount,
		ShareTargets: in.ShareTargets,
	})
	h.respondAdmit(w, r, p, in.Key, out, err)
}

func forkTarget(t kernel.TreeID, b forkJSON) (domain.AdmitTarget, error) {
	n := 0
	for _, set := range []bool{b.From != "", b.FromNo != 0, b.FromRoot} {
		if set {
			n++
		}
	}
	switch {
	case n != 1 || b.FromNo < 0:
		return domain.AdmitTarget{}, fmt.Errorf("%w: give one of from, from_no, from_root", errBadRequest)
	case b.FromNo > 0:
		return domain.ForkAtNo(t, b.FromNo), nil
	case b.FromRoot:
		return domain.ForkFromRoot(t), nil
	}
	from, err := kernel.ParseID[kernel.NodeID](string(b.From))
	return domain.Fork(t, from), err
}

func (h *handler) regenerate(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body regenerateJSON
	err := decode(r, &body)
	b, berr := pathID[kernel.BranchID](r)
	key, kerr := admitKey(body.Key)
	if err = firstErr(err, berr, kerr); err == nil && body.AtNo < 0 {
		err = fmt.Errorf("%w: at_no", errBadRequest)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	sel, err := h.prepareAgent(r.Context(), p.Owner, body.Agent)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out, err := h.admission.Regenerate(r.Context(), p, app.RegenerateInput{
		Branch: b, Tree: body.Tree, AtNo: body.AtNo, Key: key, Agent: sel, Mount: trimmedMachine(body.Mount),
	})
	h.respondAdmit(w, r, p, key, out, err)
}

func (h *handler) compactBranch(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body compactJSON
	err := decodeLimit(r, smallBody, &body, false)
	b, berr := pathID[kernel.BranchID](r)
	key, kerr := admitKey(body.Key)
	if err = firstErr(err, berr, kerr); err != nil {
		h.writeError(w, r, err)
		return
	}
	sel, err := h.prepareAgent(r.Context(), p.Owner, body.Agent)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	out, err := h.admission.Compact(r.Context(), p, app.CompactInput{
		Branch: b, Key: key, Agent: sel,
	})
	h.respondAdmit(w, r, p, key, out, err)
}

// buildSendInput validates postJSON, ingests any inline base64 images via
// Files.PutImage (inputMessage), and normalizes the agent selection.
func (h *handler) buildSendInput(ctx context.Context, owner kernel.OwnerID, b *postJSON, isNewTree bool) (app.SendInput, error) {
	key, err := admitKey(b.Key)
	if err != nil {
		return app.SendInput{}, err
	}
	if b.Message == nil {
		return app.SendInput{}, fmt.Errorf("%w: message is required", errBadRequest)
	}
	in := app.SendInput{Key: key, ClientID: b.ClientID, Mount: trimmedMachine(b.Mount)}
	allowFiles := allowsFileParts(b.Agent, isNewTree)
	if in.Sent, in.Message, in.ShareTargets, err = h.inputMessage(ctx, owner, *b.Message, allowFiles); err != nil {
		return app.SendInput{}, err
	}
	in.Agent, err = h.prepareAgent(ctx, owner, b.Agent)
	if err != nil {
		return app.SendInput{}, err
	}
	return in, nil
}

func allowsFileParts(sel *app.AgentSelection, isNewTree bool) bool {
	if sel == nil {
		return !isNewTree
	}
	if sel.PresetID == agentdomain.BuiltinPrefix+string(agentdomain.ModeChat) {
		return false
	}
	return sel.PresetID != "" || sel.Inline != nil || !isNewTree
}

// admitKey requires a request identifier, then applies the shared client key rule.
func admitKey(s string) (domain.AdmitKey, error) {
	if s == "" {
		return "", fmt.Errorf("%w: key is required", errBadRequest)
	}
	k, err := domain.ParseAdmitKey(s)
	if err != nil {
		return "", fmt.Errorf("%w: key: %w", errBadRequest, err)
	}
	return k, nil
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

type admitJSON struct {
	Run         kernel.RunID              `json:"run,omitempty"`
	Exec        kernel.ExecID             `json:"exec,omitempty"`
	Tree        kernel.TreeID             `json:"tree"`
	Branch      kernel.BranchID           `json:"branch"`
	Item        string                    `json:"item,omitempty"`
	Queued      bool                      `json:"queued"`
	Replayed    bool                      `json:"replayed"`
	Seq         int64                     `json:"seq,omitempty"`
	Deliver     string                    `json:"deliver,omitempty"`
	Status      string                    `json:"status,omitempty"`
	Key         string                    `json:"key,omitempty"`
	MessageID   string                    `json:"message_id,omitempty"`
	Message     *inboxapp.TurnMessageView `json:"message,omitempty"`
	QueuedAt    time.Time                 `json:"queued_at,omitzero"`
	Model       string                    `json:"model,omitempty"`
	ImageParams *kernel.ImageParams       `json:"image_params,omitempty"`
	Isolated    bool                      `json:"isolated,omitempty"`
}

// respondAdmit writes 202 Accepted for an admission; when queued and inbox
// turns lookup is wired, it enriches the reply with the canonical TurnView.
func (h *handler) respondAdmit(w http.ResponseWriter, r *http.Request, p kernel.Principal, key domain.AdmitKey, out app.AdmitOutput, err error) {
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	resp := admitJSON{
		Run: out.Run, Exec: out.Exec, Tree: out.Tree, Branch: out.Branch,
		Item: out.Item, Queued: out.Queued, Replayed: out.Replayed,
	}
	if out.Queued && h.turns != nil {
		items, qerr := h.turns.Do(r.Context(), p, out.Branch, inboxdomain.IdempotencyKey(key))
		if qerr != nil {
			h.log.WarnContext(r.Context(), "run/httpapi: read queued turn", "branch", out.Branch, "err", qerr)
		} else if len(items) > 0 {
			v := inboxapp.TurnViewOf(r.Context(), h.files, p.Owner, items[0])
			resp.Item, resp.Seq, resp.Deliver, resp.Status = v.Item, v.Seq, v.Deliver, v.Status
			resp.Key, resp.MessageID, resp.Message, resp.QueuedAt = v.Key, v.MessageID, &v.Message, v.QueuedAt
			resp.Model, resp.ImageParams, resp.Isolated = v.Model, v.ImageParams, v.Isolated
		}
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// stopByKey stops what the caller admitted under its key: 204 once the
// stop is recorded, 409 when the queued receipt was already delivered.
func (h *handler) stopByKey(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var body keyJSON
	err := decodeLimit(r, smallBody, &body, false)
	key, kerr := admitKey(body.Key)
	if err = firstErr(err, kerr); err == nil {
		err = h.stop.Do(r.Context(), p, key)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
