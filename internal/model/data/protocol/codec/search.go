package codec

import (
	"context"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// NewSearchModel wraps inner so every reply reports structured search hits
// under app.SearchFoundExtra.
func NewSearchModel(inner einomodel.ToolCallingChatModel, found func(*schema.Message) app.SearchFound) einomodel.ToolCallingChatModel {
	return &searchModel{inner: inner, found: found}
}

// searchModel is the client of a search request (app.ModelConfig.Search):
// the format's client attaches its search to every request, and each reply
// reports under app.SearchFoundExtra what found reads from its structured
// results, never from its text. A page found twice is one hit.
type searchModel struct {
	inner einomodel.ToolCallingChatModel
	found func(*schema.Message) app.SearchFound
}

func (m *searchModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	out, err := m.inner.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	found := m.found(out)
	found.Hits = distinctHits(found.Hits)
	if out.Extra == nil {
		out.Extra = map[string]any{}
	}
	out.Extra[app.SearchFoundExtra] = found
	return out, nil
}

// Stream is the whole reply in one frame: what a search found is known
// only once its reply has ended, and nobody reads a search reply as it
// arrives.
func (m *searchModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	out, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{out}), nil
}

func (m *searchModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	inner, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &searchModel{inner: inner, found: m.found}, nil
}

// distinctHits keeps the first hit of each URL, in order.
func distinctHits(hits []domain.SearchHit) []domain.SearchHit {
	seen := make(map[string]bool, len(hits))
	out := hits[:0:0]
	for _, h := range hits {
		if !seen[h.URL] {
			seen[h.URL] = true
			out = append(out, h)
		}
	}
	return out
}
