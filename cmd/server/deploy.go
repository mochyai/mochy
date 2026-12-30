package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
)

// errThinking reports a deploy config thinking value that is not null, a bool, or a level.
var errThinking = errors.New("thinking must be null, auto or a level: lowercase letters, digits, - or _, at most 20")

// parseThinkingLevel reads a deploy config thinking value: null and "" are
// unset; bool true maps to high and false to off; a string must be a valid
// thinking level word.
func parseThinkingLevel(v any) (kernel.ThinkingLevel, error) {
	switch v := v.(type) {
	case nil:
		return "", nil
	case bool:
		if v {
			return kernel.ThinkingHigh, nil
		}
		return kernel.ThinkingOff, nil
	case string:
		if v == "" {
			return "", nil
		}
		l, err := kernel.ParseThinkingLevel(v)
		if err != nil {
			return "", errThinking
		}
		return l, nil
	}
	return "", errThinking
}

// deployFile is the old config file (internal/conf Config), which the
// server accepts as it is: -conf or --deploy-config, YAML or JSON. Its
// eino and skills blocks feed the catalog, the server, database and
// ask_user blocks the settings table (config.go), and the blocks of parts
// this server does not link are validated and reported off (oldconf.go).
type deployFile struct {
	raw []byte
	// Env fills the variables the process left unset (old conf.go: the
	// existing environment wins).
	Env      map[string]string `yaml:"env"`
	Server   serverSection     `yaml:"server"`
	Database databaseSection   `yaml:"database"`
	Skills   struct {
		Dirs []string `yaml:"dirs"`
	} `yaml:"skills"`
	Eino struct {
		AgentDefaults struct {
			SystemPrompt string    `yaml:"system_prompt"`
			Thinking     any       `yaml:"thinking"`
			Tools        *[]string `yaml:"tools"`
			Skills       []string  `yaml:"skills"`
		} `yaml:"agent_defaults"`
		DefaultModel    string        `yaml:"default_model"`
		ModelCatalogURL string        `yaml:"model_catalog_url"`
		Retry           *policyFile   `yaml:"retry"`
		Channels        []channelFile `yaml:"channels"`
		DefaultModels   []struct {
			ID            string `yaml:"id"`
			Name          string `yaml:"name"`
			Description   string `yaml:"description"`
			ContextWindow int    `yaml:"context_window"`
		} `yaml:"default_models"`
		DefaultProviders []struct {
			ID               string   `yaml:"id"`
			Name             string   `yaml:"name"`
			BaseURL          string   `yaml:"base_url"`
			SupportedFormats []string `yaml:"supported_formats"`
		} `yaml:"default_providers"`
	} `yaml:"eino"`
	AskUser struct {
		TimeoutSeconds        int `yaml:"timeout_seconds"`
		EngagedTimeoutSeconds int `yaml:"engaged_timeout_seconds"`
	} `yaml:"ask_user"`
	Auth               authSection           `yaml:"auth"`
	Storage            storageSection        `yaml:"storage"`
	Runner             runnerSection         `yaml:"runner"`
	E2B                e2bSection            `yaml:"e2b"`
	Web                webSection            `yaml:"web"`
	ClientExecutor     clientExecutorSection `yaml:"client_executor"`
	ConversationImport importSection         `yaml:"conversation_import"`
	Machines           machinesSection       `yaml:"machines"`
	Executions         executionsSection     `yaml:"executions"`
	Memories           memoriesSection       `yaml:"memories"`
	Titles             titlesSection         `yaml:"titles"`
}

type priceTierFile struct {
	AboveTokens     int64   `yaml:"above_tokens"`
	InputPrice      float64 `yaml:"input_price"`
	CachedPrice     float64 `yaml:"cached_price"`
	CacheWritePrice float64 `yaml:"cache_write_price"`
	OutputPrice     float64 `yaml:"output_price"`
}

type channelFile struct {
	Formats      []modeldomain.Format      `yaml:"formats"`
	Endpoints    modeldomain.Endpoints     `yaml:"endpoints"`
	Params       modeldomain.DialectParams `yaml:"params"`
	Disabled     bool                      `yaml:"disabled"`
	InlineImages bool                      `yaml:"inline_images"`

	ID   string `yaml:"id"`
	Name string `yaml:"name"`
	// Label is a short tag shown beside the name; empty for none.
	Label    string `yaml:"label"`
	Currency string `yaml:"currency"`
	Format   string `yaml:"format"`
	BaseURL  string `yaml:"base_url"`
	APIKey   string `yaml:"api_key"`
	// APIKeyEnv names the variable holding the key; when set, its
	// value replaces api_key (old conf.go).
	APIKeyEnv string `yaml:"api_key_env"`
	// UserIDField names the request body field that carries a
	// stable hash of the user; empty sends none.
	UserIDField string `yaml:"user_id_field"`
	// Models' prices are credits per million tokens.
	Models []struct {
		ID              string               `yaml:"id"`
		APIModelID      string               `yaml:"api_model_id"`
		SourceOrder     sourceOrderFile      `yaml:"source_order"`
		Formats         []modeldomain.Format `yaml:"formats"`
		InputPrice      float64              `yaml:"input_price"`
		CachedPrice     float64              `yaml:"cached_price"`
		CacheWritePrice float64              `yaml:"cache_write_price"`
		OutputPrice     float64              `yaml:"output_price"`
		SearchPrice     float64              `yaml:"search_price"`
		Tiers           []priceTierFile      `yaml:"tiers"`
	} `yaml:"models"`
	// Credits gives each user a balance on the channel; none
	// without it.
	Credits *struct {
		Grant float64 `yaml:"grant"`
		Pool  string  `yaml:"pool"`
	} `yaml:"credits"`

	Sources []channelFile `yaml:"sources"`
	Retry   *policyFile   `yaml:"retry"`
}

type sourceOrderFile []modeldomain.BindingRef

func (o *sourceOrderFile) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("source_order must be a list")
	}
	for _, item := range node.Content {
		var ref struct {
			ID       modeldomain.ChannelID `yaml:"source"`
			Upstream string                `yaml:"api_model_id"`
		}
		if item.Kind == yaml.ScalarNode {
			if err := item.Decode(&ref.ID); err != nil {
				return err
			}
		} else if err := item.Decode(&ref); err != nil {
			return err
		}
		*o = append(*o, modeldomain.BindingRef{Channel: ref.ID, Upstream: ref.Upstream})
	}
	return nil
}

type policyFile struct {
	policy        modeldomain.RetryPolicy
	hadMaxElapsed bool
}

func (p *policyFile) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		modeldomain.RetryPolicy `yaml:",inline"`
		// max_elapsed was removed so healthy long streams are never cut by a
		// whole-call budget; keep accepting old files and warn at startup.
		MaxElapsed yaml.Node `yaml:"max_elapsed"`
	}
	raw.RetryPolicy = modeldomain.DefaultRetryPolicy()
	if err := n.Decode(&raw); err != nil {
		return err
	}
	if err := raw.RetryPolicy.Validate(); err != nil {
		return err
	}
	p.policy = raw.RetryPolicy
	p.hadMaxElapsed = raw.MaxElapsed.Kind != 0 && raw.MaxElapsed.Tag != "!!null"
	return nil
}

func (p *policyFile) value() *modeldomain.RetryPolicy {
	if p == nil {
		return nil
	}
	v := p.policy
	return &v
}

func retryWarnings(f *deployFile) []string {
	var out []string
	if f.Eino.Retry != nil && f.Eino.Retry.hadMaxElapsed {
		out = append(out, "eino.retry.max_elapsed is removed and ignored; use first_frame_timeout and idle_timeout")
	}
	for _, c := range f.Eino.Channels {
		if c.Retry != nil && c.Retry.hadMaxElapsed {
			out = append(out, fmt.Sprintf("eino.channels[%s].retry.max_elapsed is removed and ignored; use first_frame_timeout and idle_timeout", c.ID))
		}
	}
	return out
}

// layered is getenv with the file's env section below it.
func layered(getenv func(string) string, section map[string]string) func(string) string {
	return func(k string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return section[k]
	}
}

// readDeploy decodes the deployment config at path into out.
func readDeploy(path string, out *deployFile) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("server: deploy config: %w", err)
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("server: deploy config %s: %w", path, err)
	}
	out.raw = raw
	return nil
}

// DefaultSkillsDir is the old skills.dirs default, relative to the
// working directory.
const DefaultSkillsDir = ".agents/skills"

// deployOf is the deployment the config f, read from path, describes; nil
// is the built-in catalog with no deployment channel. skills is its
// skills.dirs, comma separated, DefaultSkillsDir when it names none. A key
// leaves the file only as a kernel.Secret, so neither an error nor a log
// line can carry it.
func deployOf(f *deployFile, path string, getenv func(string) string) (cfg *wire.DeployConfig, skills string, err error) {
	out := &wire.DeployConfig{}
	if f == nil {
		return out, DefaultSkillsDir, nil
	}
	e := f.Eino
	out.DefaultModel = e.DefaultModel
	skills = strings.Join(f.Skills.Dirs, ",")
	if skills == "" {
		skills = DefaultSkillsDir
	}
	ad := e.AgentDefaults
	level, err := parseThinkingLevel(ad.Thinking)
	if err != nil {
		return nil, "", fmt.Errorf("server: deploy config %s: eino.agent_defaults.thinking: %w", path, err)
	}
	out.Agent = wire.DeployAgent{ToolGroups: ad.Tools, Instructions: ad.SystemPrompt, Thinking: level, Skills: ad.Skills}
	out.Channels, err = deployChannels(e.Channels, getenv)
	if err != nil {
		return nil, "", err
	}
	if err := out.ValidateChannels(); err != nil {
		return nil, "", fmt.Errorf("server: deploy config %s: eino.channels: %w", path, err)
	}
	out.Retry = e.Retry.value()
	for _, m := range e.DefaultModels {
		out.DefaultModels = append(out.DefaultModels,
			wire.DeployModel{ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow, Description: m.Description})
	}
	for _, p := range e.DefaultProviders {
		out.DefaultProviders = append(out.DefaultProviders,
			wire.DeployProvider{ID: p.ID, Name: p.Name, BaseURL: p.BaseURL, SupportedFormats: p.SupportedFormats})
	}
	return out, skills, nil
}

func deployChannels(cs []channelFile, getenv func(string) string) ([]wire.DeployChannel, error) {
	if cs == nil {
		return nil, nil
	}
	out := make([]wire.DeployChannel, 0, len(cs))
	for _, c := range cs {
		if c.Sources == nil && c.BaseURL == "" {
			return nil, fmt.Errorf("eino.channels: base_url is required for %q", c.ID)
		}
		if c.APIKeyEnv != "" {
			c.APIKey = getenv(c.APIKeyEnv)
		}
		ch := wire.DeployChannel{Formats: c.Formats, Endpoints: c.Endpoints, Params: c.Params, Disabled: c.Disabled, InlineImages: c.InlineImages, ID: c.ID, Name: c.Name, Label: c.Label, Currency: c.Currency, Format: c.Format, BaseURL: c.BaseURL,
			Key: kernel.NewSecret(c.APIKey), UserIDField: c.UserIDField}
		for _, m := range c.Models {
			ch.Models = append(ch.Models, wire.DeployBinding{
				SourceOrder: m.SourceOrder,
				Formats:     m.Formats,
				ID:          m.ID,
				APIModelID:  m.APIModelID,
				Input:       m.InputPrice,
				Cached:      m.CachedPrice,
				CacheWrite:  m.CacheWritePrice,
				Output:      m.OutputPrice,
				Search:      m.SearchPrice,
				Tiers:       deployPriceTiers(m.Tiers),
			})
		}
		if c.Credits != nil {
			ch.Grant = &c.Credits.Grant
			ch.CreditPool = c.Credits.Pool
		}
		if c.Sources != nil {
			if c.APIKeyEnv != "" {
				return nil, fmt.Errorf("eino.channels: api_key_env belongs on a source of %q", c.ID)
			}
			var err error
			ch.Sources, err = deployChannels(c.Sources, getenv)
			if err != nil {
				return nil, err
			}
		}
		ch.Retry = c.Retry.value()
		out = append(out, ch)
	}
	return out, nil
}

func deployPriceTiers(tiers []priceTierFile) []wire.DeployPriceTier {
	if len(tiers) == 0 {
		return nil
	}
	out := make([]wire.DeployPriceTier, len(tiers))
	for i, t := range tiers {
		out[i] = wire.DeployPriceTier{
			AboveTokens: t.AboveTokens,
			Input:       t.InputPrice,
			Cached:      t.CachedPrice,
			CacheWrite:  t.CacheWritePrice,
			Output:      t.OutputPrice,
		}
	}
	return out
}
