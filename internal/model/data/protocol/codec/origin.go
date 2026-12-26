package codec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
)

// OriginKey is the Extra key naming the endpoint that produced a message.
// It must equal msg.OriginKey, which history conversion reads; protocol may
// not import msg (05-layout), so the value is repeated here.
const OriginKey = "mochy.origin"

// RoleDeveloper is the vendor-neutral role for harness-authored context and
// reminder messages; it must equal msg.RoleDeveloper (protocol may not import
// msg, 05-layout).
const RoleDeveloper schema.RoleType = "developer"

// EndpointKey is the Extra key holding the endpoint print of the address a
// reply came from (EndpointPrint). Origin names the channel and model, not
// the address, so a channel edited in place to another address would
// otherwise send its signatures and encrypted reasoning there.
const EndpointKey = "protocol_endpoint"

// EndpointPrint fingerprints the address cfg sends to on format f: the full
// endpoint template when one is set, else the base URL. It depends only on
// configuration, so a Stream and a Generate of the same channel agree, and
// it is a digest: history keeps no address.
func EndpointPrint(f string, base, endpoint string) string {
	target := base
	if endpoint != "" {
		target = endpoint
	}
	sum := sha256.Sum256([]byte(f + "\n" + target))
	return hex.EncodeToString(sum[:12])
}

// NewOriginModel wraps inner so provider Extras stay with the endpoint that
// produced them. scrubbers extract public skeletons from foreign Extras;
// redundant lists Extra keys dropped from every reply.
func NewOriginModel(inner einomodel.ToolCallingChatModel, origin, endpoint string,
	scrubbers []ExtraScrubber, redundant []string) einomodel.ToolCallingChatModel {
	return &originModel{
		inner:     inner,
		origin:    origin,
		endpoint:  endpoint,
		scrubbers: scrubbers,
		redundant: redundant,
	}
}

// originModel keeps provider Extras with the endpoint that produced them:
// input messages from another origin, or that record another endpoint
// print, lose their Extra; outputs record origin and the endpoint print and
// lose the Extras that only repeat a field (redundant). A message without a
// print (written before prints existed) is judged by origin alone.
type originModel struct {
	inner     einomodel.ToolCallingChatModel
	origin    string
	endpoint  string
	scrubbers []ExtraScrubber
	redundant []string
}

func (m *originModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	out, err := m.inner.Generate(ctx, m.strip(input), opts...)
	if err != nil {
		return nil, err
	}
	m.mark(out)
	m.markSplit(out)
	m.dropRedundant(out)
	return out, nil
}

// Stream records origin on the first chunk only: concatenating chunks
// joins string Extras, so marking every chunk would repeat the value.
func (m *originModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	in, err := m.inner.Stream(ctx, m.strip(input), opts...)
	if err != nil {
		return nil, err
	}
	first := true
	return schema.StreamReaderWithConvert(in, func(c *schema.Message) (*schema.Message, error) {
		if c != nil {
			m.markSplit(c)
			if first {
				first = false
				m.mark(c)
			}
		}
		m.dropRedundant(c)
		return c, nil
	}), nil
}

func (m *originModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	inner, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &originModel{
		inner:     inner,
		origin:    m.origin,
		endpoint:  m.endpoint,
		scrubbers: m.scrubbers,
		redundant: m.redundant,
	}, nil
}

func (m *originModel) mark(out *schema.Message) {
	if out.Extra == nil {
		out.Extra = map[string]any{}
	}
	out.Extra[OriginKey] = m.origin
	out.Extra[EndpointKey] = m.endpoint
}

func (m *originModel) markSplit(out *schema.Message) {
	if out == nil || len(out.Extra) == 0 {
		return
	}
	sp, ok := out.Extra[app.StreamSplitKey].(*app.StreamSplit)
	if !ok || sp == nil {
		return
	}
	if sp.Keep != nil {
		m.mark(sp.Keep)
		m.dropRedundant(sp.Keep)
	}
	if sp.Remnant != nil {
		if sp.Remnant.Extra == nil {
			sp.Remnant.Extra = map[string]any{}
		}
		sp.Remnant.Extra[OriginKey] = m.origin
		m.dropRedundant(sp.Remnant)
	}
}

// strip returns input with foreign Extras removed, copying only the
// messages it changes; the caller's slice and messages are not modified.
// Public message/tool-call skeletons (stripped of upstream IDs, status,
// thinking signatures, and encrypted reasoning) survive cross-origin and
// cross-endpoint switches.
func (m *originModel) strip(input []*schema.Message) []*schema.Message {
	var out []*schema.Message
	for i, msg := range input {
		if msg == nil || len(msg.Extra) == 0 || m.own(msg.Extra) {
			continue
		}
		if out == nil {
			out = append([]*schema.Message(nil), input...)
		}
		c := *msg
		c.Extra = m.publicExtra(msg.Extra)
		out[i] = &c
	}
	if out == nil {
		return input
	}
	return out
}

func (m *originModel) publicExtra(extra map[string]any) map[string]any {
	if len(m.scrubbers) == 0 {
		return nil
	}
	dst := make(map[string]any, 2)
	for _, scrub := range m.scrubbers {
		scrub(extra, dst)
	}
	if len(dst) == 0 {
		return nil
	}
	return dst
}

// own reports whether Extras came from this origin and, when they record
// one, this endpoint.
func (m *originModel) own(extra map[string]any) bool {
	if extra[OriginKey] != m.origin {
		return false
	}
	print, ok := extra[EndpointKey]
	return !ok || print == m.endpoint
}

func (m *originModel) dropRedundant(msg *schema.Message) {
	if msg == nil || len(msg.Extra) == 0 {
		return
	}
	for _, k := range m.redundant {
		delete(msg.Extra, k)
	}
}
