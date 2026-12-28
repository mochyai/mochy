package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ErrBadGrant: a put grant is malformed, forged or expired, or the upload
// breaks what it binds. Its text never says which.
var ErrBadGrant = errors.New("files: invalid upload grant")

// PutGrants mint and honour put grants: signed, expiring permissions to
// write one entry path of one owner with one media type, for a client
// that sends its bytes through the server with no credentials and no
// SHA-256 (the old frontend's upload plan, whose PUT carries only
// Content-Type). The key is the deployment's, so any process honours a
// grant another minted.
type PutGrants struct {
	key   []byte
	ttl   time.Duration
	tx    txRepos
	blobs Blobs
	clock Clock
	cfg   Config
	put   *PutEntry
}

func NewPutGrants(key []byte, ttl time.Duration, t store.Transactor, bind Binder, b Blobs, c Clock, cfg Config) *PutGrants {
	return &PutGrants{key: key, ttl: ttl, tx: txRepos{t, bind}, blobs: b, clock: c, cfg: cfg, put: NewPutEntry(t, bind, b, c, cfg)}
}

// grant is a put grant's signed body.
type grant struct {
	Owner      kernel.OwnerID `json:"o"`
	Path       string         `json:"p,omitempty"`
	MediaType  string         `json:"m"`
	Expires    int64          `json:"e"`
	BoundEpoch *int64         `json:"be,omitempty"`
}

// TTL is how long a minted grant lives.
func (g *PutGrants) TTL() time.Duration { return g.ttl }

// Mint signs a grant to write p as owner with mediaType.
func (g *PutGrants) Mint(owner kernel.OwnerID, p domain.Path, mediaType string) (string, error) {
	return g.MintWithEpoch(owner, p, mediaType, nil)
}

// MintWithEpoch signs a grant to write p as owner with mediaType stamped with
// an optional namespace gate epoch.
func (g *PutGrants) MintWithEpoch(owner kernel.OwnerID, p domain.Path, mediaType string, boundEpoch *int64) (string, error) {
	return g.sign(grant{Owner: owner, Path: p.String(), MediaType: mediaType,
		Expires: g.clock.Now().Add(g.ttl).Unix(), BoundEpoch: boundEpoch})
}

func (g *PutGrants) sign(gr grant) (string, error) {
	body, err := json.Marshal(gr)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(body) + "." + enc.EncodeToString(g.mac(body)), nil
}

func (g *PutGrants) mac(body []byte) []byte {
	h := hmac.New(sha256.New, g.key)
	h.Write(body)
	return h.Sum(nil)
}

// openGrant checks token's signature and expiry.
func (g *PutGrants) openGrant(token string) (grant, error) {
	b64, sig64, ok := strings.Cut(token, ".")
	enc := base64.RawURLEncoding
	body, err1 := enc.DecodeString(b64)
	sig, err2 := enc.DecodeString(sig64)
	if !ok || err1 != nil || err2 != nil || !hmac.Equal(sig, g.mac(body)) {
		return grant{}, ErrBadGrant
	}
	var gr grant
	if err := json.Unmarshal(body, &gr); err != nil || !g.clock.Now().Before(time.Unix(gr.Expires, 0)) {
		return grant{}, ErrBadGrant
	}
	return gr, nil
}

// Put writes the body token grants, sent with mediaType, over whatever the
// path holds.
// More bytes than the limit allows is domain.ErrTooLarge.
func (g *PutGrants) Put(ctx context.Context, token, mediaType string, body io.Reader) (domain.EntryView, error) {
	gr, err := g.openGrant(token)
	if err != nil {
		return domain.EntryView{}, err
	}
	p, err := domain.ParsePath(gr.Path)
	if err != nil {
		return domain.EntryView{}, ErrBadGrant
	}
	if mediaType != gr.MediaType {
		return domain.EntryView{}, ErrBadGrant
	}
	var req WriteRequest
	if len(g.cfg.matchingGates(p)) > 0 {
		if gr.BoundEpoch == nil {
			return domain.EntryView{}, ErrStaleGateCredential
		}
		fence, _ := gateFenceFromContext(ctx)
		fence.BoundEpoch = gr.BoundEpoch
		ctx = WithGateFence(ctx, fence)
		req.HasBoundEpoch = true
		req.BoundEpoch = *gr.BoundEpoch
	}
	limit := g.cfg.limits.MaxSize(domain.UseEntry)
	stream, err := spoolBounded(body, limit)
	if err != nil {
		return domain.EntryView{}, err
	}
	defer stream.Close()
	rd, err := stream.Reader()
	if err != nil {
		return domain.EntryView{}, err
	}
	req.Actor = domain.Actor{Owner: gr.Owner}
	req.Path = p
	req.Body = rd
	req.MediaType = gr.MediaType
	return g.put.Do(ctx, req)
}

// ServerPlan is the decision for one item of a server upload plan. When the
// verdict is domain.Upload, either Upload is set (direct presigned PUT when
// external object storage is reachable and SHA-256 was declared) or Grant is
// set (legacy server-relayed PUT grant).
type ServerPlan struct {
	Item   domain.PlanItem
	Grant  string
	Upload *Upload
}

// ErrPlanSize: a plan holds no items or more than domain.MaxPlanItems.
var ErrPlanSize = fmt.Errorf("files: a plan holds 1 to %d items", domain.MaxPlanItems)

// PlanServerUpload decides an MD5/SHA-256 manifest against the present entries
// (domain.PlanServerUpload). When direct object storage uploads are supported
// and an item declares SHA-256, it batch-creates pending UseEntry rows in one
// transaction and signs direct PUT URLs; otherwise it mints legacy put grants.
func (g *PutGrants) PlanServerUpload(ctx context.Context, a domain.Actor, items []domain.ManifestItem) ([]ServerPlan, error) {
	if len(items) == 0 || len(items) > domain.MaxPlanItems {
		return nil, ErrPlanSize
	}
	var paths []domain.Path
	for _, it := range items {
		if p, err := domain.ParsePath(it.Path); err == nil {
			paths = append(paths, p)
		}
	}
	current := map[domain.Path]domain.EntryView{}
	var boundEpoch *int64
	gates := g.cfg.matchingGates(paths...)
	if len(paths) > 0 || len(gates) > 0 {
		var (
			snapEp   int64
			snapBusy bool
		)
		err := g.tx.readSnapshot(ctx, func(rCtx context.Context, sn store.Snapshot, s Store) error {
			current = nil
			if len(gates) > 0 {
				var gerr error
				snapEp, snapBusy, gerr = snapshotGateEpoch(rCtx, sn, a.Owner, gates)
				if gerr != nil {
					return gerr
				}
			}
			var rerr error
			current, rerr = s.Entries(a.Owner, paths)
			return rerr
		})
		if err != nil {
			return nil, err
		}
		if len(gates) > 0 {
			if snapBusy {
				return nil, fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
			}
			boundEpoch = &snapEp
			fence, _ := gateFenceFromContext(ctx)
			fence.BoundEpoch = boundEpoch
			ctx = WithGateFence(ctx, fence)
		}
	}
	now := g.clock.Now()
	direct := g.blobs.Capabilities().PublicURLReachable
	out := make([]ServerPlan, len(items))
	var pending []domain.Object
	var idx []int
	for i, pi := range domain.PlanServerUpload(a, items, current, g.cfg.grants, g.cfg.limits) {
		out[i].Item = pi
		if pi.Verdict != domain.Upload {
			continue
		}
		var itemEpoch *int64
		if len(g.cfg.matchingGates(pi.Target)) > 0 {
			itemEpoch = boundEpoch
		}
		if direct && !pi.Declared.Hash.IsZero() {
			o, err := domain.NewPending(a.Owner, domain.UseEntry, pi.Declared, pi.Target, now, g.cfg.limits)
			if err != nil {
				return nil, err
			}
			if itemEpoch != nil {
				o = o.WithBoundEpoch(*itemEpoch)
			}
			pending = append(pending, o)
			idx = append(idx, i)
			continue
		}
		tok, err := g.MintWithEpoch(a.Owner, pi.Target, pi.Declared.MediaType, itemEpoch)
		if err != nil {
			return nil, err
		}
		out[i].Grant = tok
	}
	uploads, err := stagePendingUploads(ctx, g.tx, g.blobs, g.cfg, a.Owner, now, pending)
	if err != nil {
		return nil, err
	}
	for j, up := range uploads {
		uCopy := up
		out[idx[j]].Upload = &uCopy
	}
	return out, nil
}
