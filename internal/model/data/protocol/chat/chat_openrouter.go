package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// OpenRouter's dialect of the Chat Completions row: its reasoning object,
// the reasoning details it sends back, its generated images and what its
// web search found.

// openRouterReasoning is the reasoning field for cfg (old openRouterAdapter):
// OpenRouter maps an effort a model lacks to its nearest itself, so a level
// goes onto the family's official ladder only; off is enabled false; a
// family without effort words, or none, says only enabled; unset sends
// nothing. On the user's ladder every word but off is the effort. A call's
// own effort is the effort alone.
func openRouterReasoning(cfg app.ModelConfig) map[string]any {
	if cfg.Effort != "" {
		return map[string]any{"effort": cfg.Effort}
	}
	level := codec.FamilyLevel(cfg)
	switch {
	case level == "":
		return nil
	case level == kernel.ThinkingOff:
		return map[string]any{"enabled": false}
	}
	r := map[string]any{"summary": "detailed"}
	if cfg.CustomThinking || codec.FamilyEffort(cfg.Family.Name) {
		r["effort"] = string(level)
	} else {
		r["enabled"] = true
	}
	return r
}

// chatSearchKey is the reply Extra under which the row keeps a search
// reply's annotations, for openRouterFound; only a search reads it, so
// originModel drops it (redundantExtras).
const chatSearchKey = "openrouter-search"

// detailItems are a piece's reasoning details, each item as the upstream
// sent it, in order: OpenRouter's reasoning sequence is its chunks joined
// in order, sent back whole. An item that is not an object is no detail;
// nul reports NUL inside one, which history cannot store.
func detailItems(raw string) (items []json.RawMessage, nul bool) {
	if raw == "" || raw == "null" {
		return nil, false
	}
	var all []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		slog.Warn("protocol: openrouter reasoning details are not a list", "err", err)
		return nil, false
	}
	for _, it := range all {
		if t := bytes.TrimSpace(it); len(t) == 0 || t[0] != '{' {
			slog.Warn("protocol: openrouter reasoning detail is not an object")
			continue
		}
		nul = nul || !bytes.Equal(kernel.SanitizeJSON(it), it)
		items = append(items, it)
	}
	return items, nul
}

func joinDetails(items []json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('[')
	for i, it := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(it)
	}
	b.WriteByte(']')
	return b.Bytes()
}

// chatImages are OpenRouter's generated images as output parts, a data URL
// as base64 data of its type; history stores them by their part type.
func chatImages(raw string) ([]llm.MessageOutputPart, error) {
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var images []struct {
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal([]byte(raw), &images); err != nil {
		return nil, fmt.Errorf("protocol: openrouter images do not decode: %w", err)
	}
	var out []llm.MessageOutputPart
	for _, im := range images {
		if im.ImageURL.URL == "" {
			continue
		}
		var c llm.MessagePartCommon
		if mime, data, ok := parseDataURL(im.ImageURL.URL); ok {
			c.MIMEType, c.Base64Data = mime, &data
		} else {
			url := im.ImageURL.URL
			c.URL = &url
		}
		out = append(out, llm.MessageOutputPart{Type: llm.ChatMessagePartTypeImageURL,
			Image: &llm.MessageOutputImage{MessagePartCommon: c}})
	}
	return out, nil
}

// parseDataURL splits a base64 data URL into its type, without parameters,
// and data; one without either is no data URL here.
func parseDataURL(u string) (mime, data string, ok bool) {
	rest, ok := strings.CutPrefix(u, "data:")
	if !ok {
		return "", "", false
	}
	head, data, ok := strings.Cut(rest, ",")
	if !ok {
		return "", "", false
	}
	head, ok = strings.CutSuffix(head, ";base64")
	mime, _, _ = strings.Cut(head, ";")
	if !ok || mime == "" || data == "" {
		return "", "", false
	}
	return mime, data, true
}

// openRouterFound is what a reply's web search found: the pages its
// url_citation annotations cite, the cited text as the snippet. OpenRouter's
// web plugin executes one search per call whenever it is enabled. Annotations
// of another shape are ignored, and the reply stays.
func openRouterFound(m *llm.Message) app.SearchFound {
	found := app.SearchFound{Queries: 1}
	raw, ok := m.Extra[chatSearchKey].(string)
	if !ok || raw == "" || raw == "null" {
		return found
	}
	var annotations []struct {
		Type        string `json:"type"`
		URLCitation *struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"url_citation"`
	}
	if err := json.Unmarshal([]byte(raw), &annotations); err != nil {
		slog.Warn("protocol: openrouter annotations do not decode", "err", err)
		return found
	}
	for _, a := range annotations {
		if c := a.URLCitation; a.Type == "url_citation" && c != nil && c.URL != "" {
			found.Hits = append(found.Hits, domain.SearchHit{Title: c.Title, URL: c.URL, Snippet: c.Content})
		}
	}
	return found
}
