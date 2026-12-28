package protocol

import (
	"encoding/json"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/anthropic"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/data/protocol/gemini"
	"github.com/mochyai/mochy/internal/model/data/protocol/responses"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// RegisterExtras registers the codecs of the provider Extra keys history
// keeps, so they go back to the upstream that made them: the openai
// response id; Claude's thinking signature, joined whole from its stream
// pieces; Gemini's thought signatures, of a text reply, of its output parts
// and of its calls; OpenRouter's reasoning details; the endpoint print
// every reply carries (originModel); a Responses reply's output items, for
// its replay; a Claude reply's blocks and prefix, when its thinking needs
// them to go back; and what a reply's generated images were
// (app.ImageReplyExtra).
func RegisterExtras(r *wire.Registry) error {
	claudeExtras, err := anthropic.Extras()
	if err != nil {
		return err
	}
	var all []codec.ExtraCodec
	all = append(all,
		codec.ExtraCodec{Key: codec.ExtraRequestID, Codec: wire.JSONCodec[string]()},
		codec.ExtraCodec{Key: codec.OpenRouterDetails, Codec: wire.JSONCodec[json.RawMessage]()},
		codec.ExtraCodec{Key: codec.EndpointKey, Codec: wire.RuntimeOnly(wire.JSONCodec[string]())},
		codec.ExtraCodec{Key: app.ImageReplyExtra, Codec: wire.JSONCodec[app.ImageReplyMeta]()},
	)
	all = append(all, claudeExtras...)
	all = append(all, gemini.Extras()...)
	all = append(all, responses.Extras()...)
	for _, e := range all {
		if err := r.Register(e.Key, e.Codec); err != nil {
			return err
		}
	}
	return nil
}
