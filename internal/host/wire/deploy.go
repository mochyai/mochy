package wire

import (
	"fmt"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// DeployConfig is the eino block of the old deployment config file (old
// internal/conf/conf.go Eino): the deployment's own channels, the default
// model of a request that names none, and the catalog every owner starts
// with. A nil *DeployConfig in Options configures no defaults.
type DeployConfig struct {
	Retry            *domain.RetryPolicy
	DefaultModel     string
	Channels         []DeployChannel
	DefaultModels    []DeployModel
	DefaultProviders []DeployProvider
	Agent            DeployAgent
}

// DeployAgent is eino.agent_defaults: a nil ToolGroups enables every tool
// group this process registered, an empty one none; an empty Thinking is
// automatic.
type DeployAgent struct {
	ToolGroups   *[]string
	Instructions string
	Thinking     kernel.ThinkingLevel
	Skills       []string
}

// defaults is a as agent's AgentDefaults.
func (a DeployAgent) defaults() agentdomain.AgentDefaults {
	d := agentdomain.AgentDefaults{ToolGroups: a.ToolGroups, Instructions: a.Instructions, Thinking: a.Thinking}
	for _, s := range a.Skills {
		d.Skills = append(d.Skills, agentdomain.SkillName(s))
	}
	return d
}

// DeployChannel is a channel served with the deployment's key to every
// owner (old eino.channels); Label is a short tag beside its name. Grant,
// when set, is each owner's balance on it in credits (credits.grant);
// UserIDField the body field each request carries the owner's hash in.
type DeployChannel struct {
	Formats                                    []domain.Format
	Endpoints                                  domain.Endpoints
	Params                                     domain.DialectParams
	Disabled, InlineImages                     bool
	Sources                                    []DeployChannel
	Retry                                      *domain.RetryPolicy
	ID, Name, Label, Currency, Format, BaseURL string
	Key                                        kernel.Secret
	Models                                     []DeployBinding
	Grant                                      *float64
	CreditPool                                 string
	UserIDField                                string
}

// DeployPriceTier is a context-length rate tier in credits per million tokens.
type DeployPriceTier struct {
	AboveTokens                       int64
	Input, Cached, CacheWrite, Output float64
}

// DeployBinding serves catalog model ID as APIModelID ("" is ID) at the
// prices, in credits per million tokens.
type DeployBinding struct {
	SourceOrder                       []domain.BindingRef
	Formats                           []domain.Format
	ID, APIModelID                    string
	Input, Cached, CacheWrite, Output float64
	Search                            float64
	Tiers                             []DeployPriceTier
}

type DeployModel struct {
	ID, Name      string
	ContextWindow int
	Description   string
}

// DeployProvider is eino.default_providers: a provider every owner starts
// with, disabled and without a key.
type DeployProvider struct {
	ID, Name, BaseURL string
	SupportedFormats  []string
}

// deployment is the configuration in model's terms; model applies the
// catalog rules.
func (c *DeployConfig) deployment() (modelapp.Deployment, error) {
	var models []modelapp.DefaultModel
	for _, m := range c.DefaultModels {
		models = append(models, modelapp.DefaultModel{ID: m.ID, Name: m.Name, Description: m.Description,
			ContextWindow: m.ContextWindow})
	}
	var providers []modelapp.DefaultProvider
	for _, p := range c.DefaultProviders {
		dp := modelapp.DefaultProvider{ID: p.ID, Name: p.Name, BaseURL: p.BaseURL}
		for _, f := range p.SupportedFormats {
			sf, err := modelapp.ParseConfigFormat(f)
			if err != nil {
				return modelapp.Deployment{}, fmt.Errorf("wire: default provider %q: %w", p.ID, err)
			}
			dp.Formats = append(dp.Formats, sf)
		}
		providers = append(providers, dp)
	}
	channels, err := systemChannels(c.Channels)
	if err != nil {
		return modelapp.Deployment{}, err
	}
	return modelapp.NewDeployment(c.DefaultModel, models, providers, channels), nil
}

// ValidateChannels checks the decoded file before the server opens any resources.
func (c *DeployConfig) ValidateChannels() error {
	channels, err := systemChannels(c.Channels)
	if err != nil {
		return err
	}
	_, err = modelapp.NewSystemChannels(channels, nil)
	return err
}

func systemChannels(cs []DeployChannel) ([]modelapp.SystemChannel, error) {
	if cs == nil {
		return nil, nil
	}
	channels := make([]modelapp.SystemChannel, 0, len(cs))
	for _, ch := range cs {
		var f domain.Format
		var err error
		if ch.Format != "" || ch.Sources == nil {
			f, err = domain.ParseFormat(ch.Format)
		}
		if err != nil {
			return nil, fmt.Errorf("wire: deploy channel %q: %w", ch.ID, err)
		}
		sc := modelapp.SystemChannel{Formats: ch.Formats, Endpoints: ch.Endpoints, Params: ch.Params, Disabled: ch.Disabled, InlineImages: ch.InlineImages, ID: ch.ID, Name: ch.Name, Label: ch.Label, Currency: ch.Currency, Format: f, BaseURL: ch.BaseURL, Key: ch.Key,
			Grant: ch.Grant, CreditPool: ch.CreditPool, UserIDField: ch.UserIDField}
		for _, b := range ch.Models {
			sc.Models = append(sc.Models, modelapp.SystemListing{SourceOrder: b.SourceOrder, Formats: b.Formats, Model: b.ID, Upstream: b.APIModelID,
				Price: modelapp.Price{
					Input:      b.Input,
					Cached:     b.Cached,
					CacheWrite: b.CacheWrite,
					Output:     b.Output,
					Search:     b.Search,
					Tiers:      deployTiers(b.Tiers),
				}})
		}
		sc.Retry = ch.Retry
		sc.Sources, err = systemChannels(ch.Sources)
		if err != nil {
			return nil, err
		}
		channels = append(channels, sc)
	}
	return channels, nil
}

func deployTiers(tiers []DeployPriceTier) []modelapp.PriceTier {
	if len(tiers) == 0 {
		return nil
	}
	out := make([]modelapp.PriceTier, len(tiers))
	for i, t := range tiers {
		out[i] = modelapp.PriceTier{
			AboveTokens: t.AboveTokens,
			Input:       t.Input,
			Cached:      t.Cached,
			CacheWrite:  t.CacheWrite,
			Output:      t.Output,
		}
	}
	return out
}
