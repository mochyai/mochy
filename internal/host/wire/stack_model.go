package wire

import (
	"time"

	"github.com/mochyai/mochy/internal/egress"
	egressapp "github.com/mochyai/mochy/internal/egress/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/catalogsync"
	"github.com/mochyai/mochy/internal/model/data/credenv"
	"github.com/mochyai/mochy/internal/model/data/credsealed"
	"github.com/mochyai/mochy/internal/model/data/probe"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
)

// CredEnvPrefix is the only env-variable prefix operator channel keys
// may name.
const CredEnvPrefix = "MOCHY_CHANNEL_KEY_"

// ledger groups the balance use cases shared by API and deployment entry points.
type ledger struct {
	Balance *usageapp.Balance
	Credit  *usageapp.Credit
	Debit   *usageapp.Debit
}

func newLedger(db store.DB, clk kernel.Clock) ledger {
	return ledger{
		Balance: usageapp.NewBalance(db, usagedata.Bind),
		Credit:  usageapp.NewCredit(usagedata.Bind, clk),
		Debit:   usageapp.NewDebit(usagedata.Bind),
	}
}

// modelStack is model and usage: the repos, the credentials and the Router.
type modelStack struct {
	System   *modelapp.SystemChannels
	Metered  modelapp.MeteredChannels
	Ledger   ledger
	Channels *modelsql.Channels
	Catalog  *modelsql.Catalog
	Routes   *modelsql.Routes
	// Models is the catalog use cases over Catalog, Channels and Routes.
	Models *modelapp.Catalog
	// ChannelOps and Settings are the channel and owner-setting use cases;
	// OfficialModels are the catalog keys only the deployment's channels
	// serve.
	ChannelOps     *modelapp.Channels
	Settings       *modelapp.Settings
	OfficialModels []string
	// Defaults are the deployment's per-owner defaults; nil without a
	// deployment config.
	Defaults *modelapp.Defaults
	Creds    *modelapp.Credentials
	// Sealer seals the keys the channel routes accept.
	Sealer *credsealed.Sealed
	// Keyring is the startup check of the sealed refs.
	Keyring *modelapp.KeyringCheck
	Router  *modelapp.Router
	// Probe reads a channel's model list, key and balance (main #161).
	Probe       *modelapp.Probe
	CatalogSync *catalogsync.Syncer
	Usage       *usagedata.Store
}

// buildModel builds the model stack; deploy, when set, gives every owner
// its defaults and serves its channels, machines checks machine channels
// on create and update, and fromMachine sends them.
func buildModel(db store.DB, keys Keys, server egress.Sender, clk kernel.Clock, deploy *DeployConfig,
	siteURL, modelCatalogURL string, machines modelapp.Machines, fromMachine, fromBrowser egress.Sender, images modelapp.Images, publicURLs bool,
	retryBackoff func(int) time.Duration, metrics *obs.Metrics, tracer *obs.Tracer) (*modelStack, error) {
	sealed, err := credsealed.New(keys.KeyID, map[string][]byte{keys.KeyID: keys.ChannelCred})
	if err != nil {
		return nil, err
	}
	m := &modelStack{Channels: modelsql.NewChannels(db), Catalog: modelsql.NewCatalog(db),
		Routes: modelsql.NewRoutes(db),
		Sealer: sealed, Usage: usagedata.New(db)}
	settings := modelsql.NewSettings(db)
	var dep modelapp.Deployment
	if deploy != nil {
		if dep, err = deploy.deployment(); err != nil {
			return nil, err
		}
	}
	system, err := modelapp.NewSystemChannels(dep.Channels, keys.UserHash)
	if err != nil {
		return nil, err
	}
	m.System = system
	m.Metered = system.Metered
	m.Ledger = newLedger(db, clk)
	senders := map[egress.Location]egress.Sender{
		egress.LocationServer:  server,
		egress.LocationMachine: fromMachine,
	}
	if fromBrowser != nil {
		senders[egress.LocationBrowser] = fromBrowser
	}
	sender := egressapp.ByLocation(senders)
	bundles := modeldomain.NewBundleStore()
	opts := []modelapp.Option{modelapp.WithSystem(system), modelapp.WithBundleStore(bundles)}
	if deploy != nil {
		m.Defaults = modelapp.NewDefaults(dep.Defaults, settings, modelapp.WithBundleStore(bundles))
		opts, m.OfficialModels = append(opts, modelapp.WithDefaults(m.Defaults)), dep.OfficialModels
		system.SetOfficialOnly(dep.OfficialModels)
	}
	if modelCatalogURL != "" {
		m.CatalogSync = catalogsync.New(modelCatalogURL, server, clk).WithStore(bundles)
		opts = append(opts, modelapp.WithBundleRefresher(m.CatalogSync))
	}
	creds := modelapp.NewCredentials(sealed, credenv.New(credenv.Allow{Prefixes: []string{CredEnvPrefix}}), system, sealed)
	m.Creds = creds
	m.Models = modelapp.NewCatalog(m.Catalog, m.Channels, m.Routes, opts...)
	m.Settings = modelapp.NewSettings(settings, append(opts, modelapp.WithCatalog(m.Models), modelapp.WithClock(clk))...)
	m.ChannelOps = modelapp.NewChannels(m.Channels, sealed, machines, opts...)
	m.Keyring = modelapp.NewKeyringCheck(m.Channels, creds)
	usage := modelapp.UsageLog{Begin: usageapp.NewBegin(db, usagedata.Bind, clk), Finish: usageapp.NewFinish(db, usagedata.Bind, clk)}
	site := modelapp.WithSiteURL(siteURL)
	ropts := append(opts, site, modelapp.WithClock(clk))
	if metrics != nil {
		ropts = append(ropts, modelapp.WithMetrics(metrics))
	}
	if tracer != nil {
		ropts = append(ropts, modelapp.WithTracer(tracer))
	}
	if deploy != nil && deploy.Retry != nil {
		ropts = append(ropts, modelapp.WithRetryPolicy(*deploy.Retry))
	}
	if retryBackoff != nil {
		ropts = append(ropts, modelapp.WithBackoff(retryBackoff))
	}
	m.Router = modelapp.NewRouter(m.Routes, m.Routes, sender, protocol.Models{}, creds, images, usage,
		publicURLs, ropts...)
	m.Probe = modelapp.NewProbe(m.Channels, creds, probe.NewReader(sender, clk), machines, site)
	return m, nil
}
