package wire

import (
	"errors"
	"fmt"

	userskills "github.com/mochyai/mochy/internal/agent/data/userskills"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// filesStack is the files context of one process: its store, its blob
// provider and the use cases the ports call.
type filesStack struct {
	Blob    app.BlobProvider
	DB      store.DB
	Bind    filesapp.Binder
	Config  filesapp.Config
	Clock   kernel.Clock
	Keys    *filesapp.Keys
	Space   *filesapp.Space
	reclaim *filesapp.ReclaimObject
}

// buildFiles opens the plan's blob provider and builds files over db;
// reclaim items go to work.
func buildFiles(db store.DB, plan hostdomain.DeploymentPlan, cat app.ProviderCatalog, work *workapp.Queue,
	clk kernel.Clock, putKey []byte, opt Options) (*filesStack, error) {
	open, ok := cat.Blob[plan.Blob]
	if !ok {
		return nil, fmt.Errorf("%w: blob %s", app.ErrProviderNotLinked, plan.Blob)
	}
	cfg, err := filesapp.DeploymentConfig(plan.Cfg.MaxFileSize, plan.Cfg.PresignExpiry)
	if err != nil {
		return nil, err
	}
	cfg, err = cfg.WithModelURLs(opt.BaseURL, opt.ModelAttachmentKey)
	if err != nil {
		return nil, err
	}
	bp, err := open(plan.Cfg)
	if err != nil {
		return nil, err
	}
	closeOnErr := func(cause error) (*filesStack, error) {
		if bp.Closer != nil {
			cause = errors.Join(cause, bp.Closer.Close())
		}
		return nil, cause
	}
	edge := opt.ModelEdge
	if edge.Mode != filesapp.ModelEdgeOff {
		if plan.Blob != hostdomain.BlobS3 {
			return closeOnErr(fmt.Errorf("%w: model edge delivery requires an s3:// blob store", hostdomain.ErrInvalidConfig))
		}
		if edge.Bucket == "" {
			edge.Bucket = bp.Bucket
		}
		if edge.KeyPrefix == "" {
			edge.KeyPrefix = bp.KeyPrefix
		}
	}
	cfg, err = cfg.WithModelEdge(edge)
	if err != nil {
		return closeOnErr(err)
	}
	if opt.Memory.Enabled && !opt.DisableCloudSpace {
		cfg = cfg.WithNamespaceGates(memoryapp.NewNamespaceGate(memorydata.Binder(db), memorydata.ReadBinder(db), work, clk))
	}
	bind := filesapp.Binder{Rows: filesdata.Binder(db), Work: work}
	b := bp.Store
	return &filesStack{Blob: bp, DB: db, Bind: bind, Config: cfg, Clock: clk, Keys: filesapp.NewKeys(db, bind, b, b.Capabilities().PublicURLReachable, clk, cfg),
		Space:   filesapp.NewSpace(db, bind, b, clk, cfg, putKey, plan.Cfg.PresignExpiry),
		reclaim: filesapp.NewReclaimObject(db, bind, b, clk, cfg)}, nil
}

// userSkills is agent's UserSkills on the owner's cloud space.
func (f *filesStack) userSkills() *userskills.Skills {
	return userskills.New(filesapp.NewListSpace(f.DB, f.Bind, f.Config),
		filesapp.NewReadEntry(f.DB, f.Bind, f.Blob.Store, f.Config))
}
