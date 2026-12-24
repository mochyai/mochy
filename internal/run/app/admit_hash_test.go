package app

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/run/domain"
)

// The request hash covers the inline spec and the system prompt.
func TestRequestHashCoversInlineSelection(t *testing.T) {
	t.Parallel()
	p1 := kernel.Principal{Owner: "o1"}
	hi := &msg.Message{Role: "user", Content: "hi"}
	sel := &AgentSelection{Inline: &InlineAgent{Tools: []string{}}, SystemPrompt: "be brief"}
	h1, _, _ := requestHashes(sendAdmission(p1, SendInput{Branch: "b1", Key: "k", Message: hi, Agent: sel}))
	other := &AgentSelection{Inline: &InlineAgent{Tools: []string{"web"}}, SystemPrompt: "be brief"}
	h2, _, _ := requestHashes(sendAdmission(p1, SendInput{Branch: "b1", Key: "k", Message: hi, Agent: other}))
	h3, _, _ := requestHashes(sendAdmission(p1, SendInput{Branch: "b1", Key: "k", Message: hi,
		Agent: &AgentSelection{Inline: &InlineAgent{Tools: []string{}}}}))
	if bytes.Equal(h1, h2) || bytes.Equal(h1, h3) {
		t.Fatal("request hash ignores the inline spec or the system prompt")
	}
}

// Sparse overrides distinguish omitted (nil, inherit) from explicit empty
// (&[] / &"", clear) under the same idempotency key.
func TestRequestHashDistinguishesSparseOverrides(t *testing.T) {
	t.Parallel()
	p1 := kernel.Principal{Owner: "o1"}
	hi := &msg.Message{Role: "user", Content: "hi"}
	hashOf := func(sel *AgentSelection) []byte {
		h, _, err := requestHashes(sendAdmission(p1, SendInput{Branch: "b1", Key: "k", Message: hi, Agent: sel}))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	emptySlice := []string{}
	emptyStr := ""

	base := hashOf(&AgentSelection{PresetID: "p1"})
	clearTools := hashOf(&AgentSelection{PresetID: "p1", Tools: &emptySlice})
	clearSkills := hashOf(&AgentSelection{PresetID: "p1", Skills: &emptySlice})
	clearImageModel := hashOf(&AgentSelection{PresetID: "p1", ImageModel: &emptyStr})
	if bytes.Equal(base, clearTools) {
		t.Fatal("omitted tools and explicit tools:[] hashed identically")
	}
	if bytes.Equal(base, clearSkills) {
		t.Fatal("omitted skills and explicit skills:[] hashed identically")
	}
	if bytes.Equal(base, clearImageModel) {
		t.Fatal("omitted image_model and explicit image_model:\"\" hashed identically")
	}
}

// TestRequestHashGoldenSparseOverrides locks the exact request hash when
// explicit empty sparse overrides (tools: [], image_model: "") are present,
// ensuring the wire/hash distinction from omitted overrides remains stable.
func TestRequestHashGoldenSparseOverrides(t *testing.T) {
	t.Parallel()
	emptyTools := []string{}
	emptyImageModel := ""
	in := sendAdmission(kernel.Principal{Owner: "o1"}, SendInput{
		Branch:  "b1",
		Key:     "k",
		Message: &msg.Message{Role: "user", Content: "hi"},
		Agent: &AgentSelection{
			PresetID:   "p1",
			Tools:      &emptyTools,
			ImageModel: &emptyImageModel,
		},
	})
	got, sent, err := requestHashes(in)
	if err != nil {
		t.Fatal(err)
	}
	const want = "43c1de223675fdf9b31439a147936784f16860689ddcdb0c0c87ece449151a37"
	if hex.EncodeToString(got) != want || sent != nil {
		t.Fatalf("sparse override request hash %x (sent %x), want %s (nil)", got, sent, want)
	}
	omitted, _, err := requestHashes(sendAdmission(kernel.Principal{Owner: "o1"}, SendInput{
		Branch:  "b1",
		Key:     "k",
		Message: &msg.Message{Role: "user", Content: "hi"},
		Agent:   &AgentSelection{PresetID: "p1"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, omitted) {
		t.Fatalf("sparse override hash %x matched omitted override hash", got)
	}
}

// Ports TestRequestHashGolden: a run's request hash is stored with its key,
// so a retransmission after a release must hash to the same bytes; every
// field the hash covers is set here and the value is fixed.
func TestRequestHashGolden(t *testing.T) {
	t.Parallel()
	level := kernel.ThinkingXhigh
	in := admission{owner: "o1", kind: domain.KindRegenerate, key: "k",
		target:   domain.AdmitTarget{Kind: domain.TargetFork, Branch: "b1", Tree: "t1", FromNode: "n1", AtNo: 4, FromRoot: true},
		message:  &msg.Message{Role: "user", Content: "hi", Name: "n", UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "hi"}}},
		clientID: "inst",
		agent: &AgentSelection{PresetID: "a", UseDraft: "t0", Model: "m", Thinking: &level,
			Inline: &InlineAgent{Instructions: "p", Tools: []string{"Bash"}, Skills: []string{"k"}}, SystemPrompt: "sys"}}
	got, sent, err := requestHashes(in)
	if err != nil {
		t.Fatal(err)
	}
	const want = "aa97c3fcf57ad94c989efaaa643090b6ea6db97d48835003dea9fe4b2bfa3db8"
	if hex.EncodeToString(got) != want || sent != nil {
		t.Fatalf("request hash %x (sent %x), want %s (nil)", got, sent, want)
	}
	// What is not asked for (owner, key, queueing) is not hashed.
	in.owner, in.key, in.queueIfBusy, in.wokenFor = "o2", "k2", true, 9
	if again, _, _ := requestHashes(in); hex.EncodeToString(again) != want {
		t.Fatalf("hash changed with fields outside the request: %x", again)
	}
}

// The stored request hash covers Message as stored (its images by blob
// key), while SentHash covers Sent when storing images rewrote it so
// retries match whether or not either attempt stored the image.
func TestRequestHashCoversStoredAndSentMessage(t *testing.T) {
	t.Parallel()
	inlineImage := func(data string) *msg.Message {
		return &msg.Message{Role: "user", UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
				MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"}}}}}
	}
	storedImage := func(key string) *msg.Message {
		part := schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}}}
		msg.SetInputBlobKey(&part, key)
		return &msg.Message{Role: "user", UserInputMultiContent: []schema.MessageInputPart{part}}
	}
	sent := inlineImage("aGk=")
	stored := storedImage("u/o1/images/x.png")
	otherSent := inlineImage("b3RoZXI=")
	otherStored := storedImage("u/o1/images/y.png")
	hashes := func(m, s *msg.Message) ([]byte, []byte) {
		h, sh, err := requestHashes(sendAdmission(kernel.Principal{Owner: "o1"}, SendInput{Branch: "b1", Key: "k", Message: m, Sent: s}))
		if err != nil {
			t.Fatal(err)
		}
		return h, sh
	}
	storedH, storedSH := hashes(stored, sent)
	keyOnlyH, keyOnlySH := hashes(stored, nil)
	inlineH, inlineSH := hashes(sent, sent)
	if !bytes.Equal(storedH, keyOnlyH) || keyOnlySH != nil {
		t.Fatalf("stored hash must match the key-only hash: got (%x, %x), key-only (%x, %x)", storedH, storedSH, keyOnlyH, keyOnlySH)
	}
	if !bytes.Equal(storedSH, inlineH) || inlineSH != nil {
		t.Fatalf("sent hash must match inline message hash and stay nil when identical: storedSH=%x inline=(%x, %x)", storedSH, inlineH, inlineSH)
	}
	// Both hashes are stored with the key and outlive a release. The inline
	// hash is the previous release's, so an inline retry across the release
	// still matches through it; the stored-key hash changed with this
	// release, which no longer writes the key into the image URL, so a
	// key-only retry across it may conflict.
	const wantStored, wantInline = "8dc2179ed778c97c7d2c962d4c6cb5823fada6924645f53a1168f5ec8dc3bebf", "25c098d14eefeade180a4407711b173ea170906b7a130da80c3b6b394b1920e3"
	if hex.EncodeToString(storedH) != wantStored || hex.EncodeToString(inlineH) != wantInline {
		t.Fatalf("stored hash %x, inline hash %x; want %s, %s", storedH, inlineH, wantStored, wantInline)
	}
	// Stored dual-hash matches retries when image storage fails or succeeds.
	rec := &domain.Record{ID: "r1", RequestHash: storedH, SentHash: storedSH}
	if _, err := domain.MatchAdmitKey(rec, domain.AdmitRequest{RequestHash: inlineH, SentHash: inlineSH}); err != nil {
		t.Fatalf("succeed->fail retry conflicted: %v", err)
	}
	if _, err := domain.MatchAdmitKey(rec, domain.AdmitRequest{RequestHash: keyOnlyH}); err != nil {
		t.Fatalf("key-only retry conflicted: %v", err)
	}
	// A key-only row matches a dual-hash retry.
	keyOnlyRec := &domain.Record{ID: "r0", RequestHash: keyOnlyH}
	if _, err := domain.MatchAdmitKey(keyOnlyRec, domain.AdmitRequest{RequestHash: storedH, SentHash: storedSH}); err != nil {
		t.Fatalf("dual-hash retry of a key-only row conflicted: %v", err)
	}
	// A different image under the same key still conflicts.
	otherH, otherSH := hashes(otherStored, otherSent)
	if _, err := domain.MatchAdmitKey(rec, domain.AdmitRequest{RequestHash: otherH, SentHash: otherSH}); err == nil {
		t.Fatal("different image under same key did not conflict")
	}
}
