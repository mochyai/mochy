package wiretest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func tinyPNGBase64(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			img.Set(x, y, color.RGBA{R: 30, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

type fakeImageUpstream struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []map[string]any
}

func newFakeImageUpstream(t *testing.T, revised string) *fakeImageUpstream {
	t.Helper()
	b64 := tinyPNGBase64(t)
	f := &fakeImageUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			f.mu.Lock()
			f.requests = append(f.requests, body)
			f.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"created": 1700000000,
			"data": []map[string]any{
				{"b64_json": b64, "revised_prompt": revised},
			},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Errorf("encode fake image reply: %v", err)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeImageUpstream) URL() string { return f.srv.URL + "/v1" }

func (f *fakeImageUpstream) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func imageDeploy(chatURL, imageURL string) *wire.DeployConfig {
	return &wire.DeployConfig{
		DefaultModel: "up-model",
		Channels: []wire.DeployChannel{
			{
				ID: "chat-up", Name: "chat-up", Format: "openai", BaseURL: chatURL,
				Key:    kernel.NewSecret("sk-chat"),
				Models: []wire.DeployBinding{{ID: "up-model"}},
			},
			{
				ID: "img-up", Name: "img-up", Format: "openai", BaseURL: imageURL,
				Key: kernel.NewSecret("sk-img"),
				Models: []wire.DeployBinding{
					{ID: "gpt-image-2.6-sunburst"},
					{ID: "glm-image"},
				},
			},
		},
	}
}

func TestWiredPureImageEndToEndConsistency(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		chatUp := fakeoai.New(t, fakeoai.Text("unused"))
		imgUp := newFakeImageUpstream(t, "sunlit lighthouse on rocky coast")
		p := newWireProcWith(t, db, wire.Options{Deploy: imageDeploy(chatUp.URL(), imgUp.URL())})
		p.start()

		// 1. Catalog exposes image metadata & official_thinking_levels: null for pure-image models.
		var catalog []struct {
			ID                        string         `json:"id"`
			Key                       string         `json:"key"`
			OfficialThinkingLevels    any            `json:"official_thinking_levels"`
			SupportsTools             bool           `json:"supports_tools"`
			Modalities                map[string]any `json:"modalities"`
			OfficialImageCapabilities map[string]any `json:"official_image_capabilities"`
		}
		p.call(http.MethodGet, "/api/models", nil, http.StatusOK, &catalog)
		foundT2I := false
		for _, m := range catalog {
			if m.Key == "glm-image" {
				foundT2I = true
				if m.OfficialThinkingLevels != nil || m.SupportsTools || m.OfficialImageCapabilities == nil {
					t.Fatalf("pure-image catalog entry = %+v", m)
				}
			}
		}
		if !foundT2I {
			t.Fatalf("catalog missing glm-image: %+v", catalog)
		}

		// 2. Admission guards reject agent mode & invalid image_params with 400 JSON codes.
		var errBody map[string]string
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":     "bad-agent-mode",
			"message": map[string]any{"content": "draw"},
			"agent": map[string]any{
				"preset_id": "builtin:agent",
				"model":     "gpt-image-2.6-sunburst",
			},
		}, http.StatusBadRequest, &errBody)
		if errBody["error"] != "model_agent_unsupported" || errBody["message"] == "" {
			t.Fatalf("agent mode refusal = %v, want model_agent_unsupported", errBody)
		}

		errBody = nil
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":     "bad-params",
			"message": map[string]any{"content": "draw"},
			"agent": map[string]any{
				"chat":         true,
				"model":        "gpt-image-2.6-sunburst",
				"image_params": map[string]any{"aspect_ratio": "99:1"},
			},
		}, http.StatusBadRequest, &errBody)
		if errBody["error"] != "invalid_image_params" || errBody["message"] == "" {
			t.Fatalf("bad image_params refusal = %v, want invalid_image_params", errBody)
		}

		// 3. Valid pure-image chat succeeds end-to-end.
		r := p.send("", map[string]any{
			"key":     "pure-img-1",
			"message": map[string]any{"content": "paint a lighthouse"},
			"agent": map[string]any{
				"chat":         true,
				"model":        "gpt-image-2.6-sunburst",
				"image_params": map[string]any{"aspect_ratio": "16:9", "n": 1},
			},
		})
		if imgUp.count() != 1 {
			t.Fatalf("image upstream calls = %d, want 1", imgUp.count())
		}

		// Verify RUN_STARTED.imageParams, CUSTOM image_content, CUSTOM message_display, and CUSTOM message_usage.
		ipRaw, err := json.Marshal(r.frames[0].ev["imageParams"])
		if err != nil || string(ipRaw) != `{"aspectRatio":"16:9","n":1}` {
			t.Fatalf("RUN_STARTED.imageParams = %s, err=%v", ipRaw, err)
		}
		var streamRef, streamKey, streamDispMsgID string
		var streamImageGen map[string]any
		var streamGenImages float64
		for _, f := range r.frames {
			if f.typ() != "CUSTOM" {
				continue
			}
			val, _ := f.ev["value"].(map[string]any)
			switch f.ev["name"] {
			case "image_content":
				streamRef, _ = val["ref"].(string)
				streamKey, _ = val["s3_key"].(string)
			case "message_display":
				streamDispMsgID, _ = val["messageId"].(string)
				streamImageGen, _ = val["image_gen"].(map[string]any)
			case "message_usage":
				if u, ok := val["usage"].(map[string]any); ok {
					streamGenImages, _ = u["generated_images"].(float64)
				}
			}
		}
		if streamRef == "" || streamKey == "" || !strings.HasPrefix(streamRef, "attachment:/") || !strings.HasSuffix(streamRef, "/0") {
			t.Fatalf("stream image_content ref=%q key=%q", streamRef, streamKey)
		}
		if streamGenImages != 1 {
			t.Fatalf("stream generated_images = %v, want 1", streamGenImages)
		}
		assertImageGenFields := func(where string, got map[string]any) {
			t.Helper()
			if got == nil {
				t.Fatalf("%s: missing image_gen", where)
			}
			if got["model"] != "gpt-image-2.6-sunburst" || got["prompt"] != "paint a lighthouse" ||
				got["revised_prompt"] != "sunlit lighthouse on rocky coast" || got["pure_image"] != true {
				t.Fatalf("%s: image_gen = %v", where, got)
			}
			params, _ := got["params"].(map[string]any)
			if params["aspect_ratio"] != "16:9" || params["n"] != float64(1) {
				t.Fatalf("%s: image_gen.params = %v", where, params)
			}
		}
		assertImageGenFields("live SSE message_display", streamImageGen)
		if streamDispMsgID == "" || !strings.HasPrefix(streamRef, "attachment:/"+streamDispMsgID+"/") {
			t.Fatalf("message_display messageId=%q does not match ref=%q", streamDispMsgID, streamRef)
		}

		// 4. Consistency across all native paths:
		//    (a) live SSE stream,
		//    (b) native SSE ResumeRound (?from=round),
		//    (c) native branch messages (/api/branches/{id}/messages),
		//    (d) native tree messages (/api/trees/{id}/messages).
		resumedFrames := p.open(p.request(http.MethodGet, "/api/branches/"+r.branch+"/events?run="+r.run+"&from=round", nil)).rest()
		var resRef, resKey string
		var resIG map[string]any
		var resGenImages float64
		for _, f := range resumedFrames {
			if f.typ() != "CUSTOM" {
				continue
			}
			val, _ := f.ev["value"].(map[string]any)
			switch f.ev["name"] {
			case "image_content":
				resRef, _ = val["ref"].(string)
				resKey, _ = val["s3_key"].(string)
			case "message_display":
				resIG, _ = val["image_gen"].(map[string]any)
			case "message_usage":
				if u, ok := val["usage"].(map[string]any); ok {
					resGenImages, _ = u["generated_images"].(float64)
				}
			}
		}
		if resRef != streamRef || resKey != streamKey || resGenImages != 1 {
			t.Fatalf("ResumeRound frames: ref=%q key=%q genImages=%v; want ref=%q key=%q genImages=1",
				resRef, resKey, resGenImages, streamRef, streamKey)
		}
		assertImageGenFields("ResumeRound SSE", resIG)

		var nativeBranch struct {
			Messages []struct {
				Node struct {
					Role    string         `json:"role"`
					Display map[string]any `json:"display"`
					Usage   *struct {
						GeneratedImages int `json:"generated_images"`
					} `json:"usage"`
					Parts []struct {
						T   string `json:"t"`
						Key string `json:"key"`
						Ref string `json:"ref"`
					} `json:"parts"`
				} `json:"node"`
			} `json:"messages"`
		}
		p.call(http.MethodGet, "/api/branches/"+r.branch+"/messages", nil, http.StatusOK, &nativeBranch)
		if len(nativeBranch.Messages) != 2 || len(nativeBranch.Messages[1].Node.Parts) != 1 {
			t.Fatalf("native branch messages = %+v", nativeBranch)
		}
		nb := nativeBranch.Messages[1].Node
		if nb.Parts[0].Ref != streamRef || nb.Parts[0].Key != streamKey || nb.Usage == nil || nb.Usage.GeneratedImages != 1 {
			t.Fatalf("native branch assistant = %+v, want ref=%q key=%q", nb, streamRef, streamKey)
		}
		nbIG, _ := nb.Display["image_gen"].(map[string]any)
		assertImageGenFields("native branch messages", nbIG)

		var nativeTree struct {
			Branches []struct {
				Messages []struct {
					Node struct {
						Role    string         `json:"role"`
						Display map[string]any `json:"display"`
						Usage   *struct {
							GeneratedImages int `json:"generated_images"`
						} `json:"usage"`
						Parts []struct {
							Key string `json:"key"`
							Ref string `json:"ref"`
						} `json:"parts"`
					} `json:"node"`
				} `json:"messages"`
			} `json:"branches"`
		}
		p.call(http.MethodGet, "/api/trees/"+r.tree+"/messages", nil, http.StatusOK, &nativeTree)
		foundTreeRef := false
		for _, br := range nativeTree.Branches {
			for _, m := range br.Messages {
				for _, pt := range m.Node.Parts {
					if pt.Ref == streamRef && pt.Key == streamKey {
						foundTreeRef = true
						if m.Node.Usage == nil || m.Node.Usage.GeneratedImages != 1 {
							t.Fatalf("native tree usage = %+v, want generated_images=1", m.Node.Usage)
						}
						treeIG, _ := m.Node.Display["image_gen"].(map[string]any)
						assertImageGenFields("native tree messages", treeIG)
					}
				}
			}
		}
		if !foundTreeRef {
			t.Fatalf("native tree messages missing ref=%q key=%q: %+v", streamRef, streamKey, nativeTree)
		}

		// 5. Re-referencing the generated image by its key in Vision Chat must
		//    deduplicate against the historical generated image (sending 1 image, not 2).
		p.send(r.branch, map[string]any{
			"key": "vision-reref-1",
			"message": map[string]any{
				"parts": []any{
					map[string]any{"t": "text", "text": "describe this lighthouse again"},
					map[string]any{"t": "image", "key": streamKey, "mime": "image/png"},
				},
			},
			"agent": map[string]any{
				"chat":  true,
				"model": "up-model",
			},
		})
		reqs := chatUp.ChatRequests()
		if len(reqs) == 0 {
			t.Fatal("expected Vision Chat upstream request")
		}
		var lastReq map[string]any
		if err := json.Unmarshal(reqs[len(reqs)-1].Body, &lastReq); err != nil {
			t.Fatal(err)
		}
		if got := countRequestImageURLs(lastReq); got != 1 {
			t.Fatalf("Vision Chat key re-reference sent %d image_url(s), want 1 (deduplicated)", got)
		}
	})
}

func TestWiredAgentImageGenReadDedupAndSecurity(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		imgRefRe := regexp.MustCompile(`attachment:/[A-Za-z0-9_-]+/0`)
		var mu sync.Mutex
		var chatBodies []map[string]any
		round := 0
		chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			chatBodies = append(chatBodies, req)
			cur := round
			round++
			mu.Unlock()

			var reply map[string]any
			switch cur {
			case 0:
				// Round 1: call generate_image with unauthorized files:// ref AND valid prompt.
				reply = chatToolCallsReply(
					map[string]any{"id": "tc_bad_ref", "type": "function", "function": map[string]any{"name": "generate_image", "arguments": `{"prompt":"edit","reference_images":["files://secret.png"]}`}},
					map[string]any{"id": "tc_gen_ok", "type": "function", "function": map[string]any{"name": "generate_image", "arguments": `{"prompt":"blue bird"}`}},
				)
			case 1:
				// Round 2: extract canonical attachment:/<node_id>/0 from tool receipt and Read it + a cross-branch ref,
				// with no file tools selected.
				rawBytes, _ := json.Marshal(req["messages"])
				ref := imgRefRe.FindString(string(rawBytes))
				if ref == "" {
					t.Errorf("round 2 missing canonical attachment:/ ref in %s", rawBytes)
					ref = "attachment:/missing/0"
				}
				reply = chatToolCallsReply(
					map[string]any{"id": "tc_insp_ok", "type": "function", "function": map[string]any{"name": "Read", "arguments": fmt.Sprintf(`{"file_path":%q}`, ref)}},
					map[string]any{"id": "tc_insp_bad", "type": "function", "function": map[string]any{"name": "Read", "arguments": `{"file_path":"attachment:/foreign_branch_node/0"}`}},
				)
			case 2:
				// Round 3: finish Agent turn.
				reply = chatTextReply("looks like a blue bird")
			default:
				// Turn 2 (Vision Chat): finish chat turn.
				reply = chatTextReply("yes, the same blue bird")
			}
			w.Header().Set("Content-Type", "application/json")
			writeStreamReply(w, reply)
		}))
		t.Cleanup(chatSrv.Close)

		imgUp := newFakeImageUpstream(t, "vivid blue bird")
		p := newWireProcWith(t, db, wire.Options{Deploy: imageDeploy(chatSrv.URL+"/v1", imgUp.URL())})
		p.start()

		// Turn 1: Agent mode with ONLY "image" group (NO "fs"/"runner" -> files:// reference must be denied!).
		r1 := p.send("", map[string]any{
			"key":     "agent-img-1",
			"message": map[string]any{"content": "create and inspect a blue bird"},
			"agent": map[string]any{
				"model":       "up-model",
				"image_model": "gpt-image-2.6-sunburst",
				"inline": map[string]any{
					"instructions": "helpful artist",
					"tools":        []string{"image"},
					"skills":       []string{},
				},
			},
		})
		if imgUp.count() != 1 {
			t.Fatalf("image upstream calls = %d, want 1 (files:// ref must be rejected before calling upstream)", imgUp.count())
		}

		// Verify tool_result_metadata carried image_gen + images[0].ref for tc_gen_ok, and source_ref for tc_insp_ok.
		var genRef, inspSourceRef string
		var sawDeniedFilesRef, sawCrossBranchDenied bool
		for _, f := range r1.frames {
			switch f.typ() {
			case "TOOL_CALL_RESULT":
				cid, _ := f.ev["toolCallId"].(string)
				txt, _ := f.ev["content"].(string)
				if cid == "tc_bad_ref" && strings.Contains(strings.ToLower(txt), "file") {
					sawDeniedFilesRef = true
				}
				if cid == "tc_insp_bad" && (strings.Contains(strings.ToLower(txt), "not found") || strings.Contains(strings.ToLower(txt), "error") || strings.Contains(strings.ToLower(txt), "cannot")) {
					sawCrossBranchDenied = true
				}
			case "CUSTOM":
				if f.ev["name"] != "tool_result_metadata" {
					continue
				}
				val, _ := f.ev["value"].(map[string]any)
				cid, _ := val["tool_call_id"].(string)
				imgs, _ := val["images"].([]any)
				if cid == "tc_gen_ok" && val["image_gen"] != nil && len(imgs) == 1 {
					genRef, _ = imgs[0].(map[string]any)["ref"].(string)
				}
				if cid == "tc_insp_ok" && len(imgs) == 1 {
					inspSourceRef, _ = imgs[0].(map[string]any)["source_ref"].(string)
				}
			}
		}
		if !sawDeniedFilesRef {
			t.Fatal("expected generate_image to deny files:// reference when fs group is disabled")
		}
		if !sawCrossBranchDenied {
			t.Fatal("expected Read to deny unknown/cross-branch attachment:/ ref")
		}
		if genRef == "" || inspSourceRef != genRef {
			t.Fatalf("genRef=%q inspSourceRef=%q; want matching non-empty canonical ref", genRef, inspSourceRef)
		}

		// Round 2 (after generate_image, before Read) must carry 0 image_url parts (Agent Lazy-Read).
		mu.Lock()
		r2Images := countRequestImageURLs(chatBodies[1])
		r3Images := countRequestImageURLs(chatBodies[2])
		mu.Unlock()
		if r2Images != 0 {
			t.Fatalf("Agent lazy-read violated in round 2: sent %d image_url(s), want 0", r2Images)
		}
		if r3Images != 1 {
			t.Fatalf("Round 3 after Read: sent %d image_url(s), want 1", r3Images)
		}

		// Turn 2: Switch same branch to Vision Chat (chat mode, no Read).
		// Vision Chat Real-Read MUST deduplicate generate_image + Read via source_ref -> 1 image (NOT 2)!
		p.send(r1.branch, map[string]any{
			"key":     "vision-chat-2",
			"message": map[string]any{"content": "what bird is in the image?"},
			"agent": map[string]any{
				"chat":  true,
				"model": "up-model",
			},
		})
		mu.Lock()
		visionImages := countRequestImageURLs(chatBodies[len(chatBodies)-1])
		mu.Unlock()
		if visionImages != 1 {
			t.Fatalf("Vision Chat source_ref dedup failed: sent %d image_url(s), want 1", visionImages)
		}
	})
}

func countRequestImageURLs(req map[string]any) int {
	msgs, _ := req["messages"].([]any)
	total := 0
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		parts, ok := mm["content"].([]any)
		if !ok {
			continue
		}
		for _, p := range parts {
			pm, _ := p.(map[string]any)
			if pm["type"] == "image_url" {
				total++
			}
		}
	}
	return total
}

func chatToolCallsReply(calls ...map[string]any) map[string]any {
	for i := range calls {
		calls[i]["index"] = i
	}
	return map[string]any{
		"delta":         map[string]any{"role": "assistant", "tool_calls": calls},
		"finish_reason": "tool_calls",
	}
}

func chatTextReply(text string) map[string]any {
	return map[string]any{
		"delta":         map[string]any{"role": "assistant", "content": text},
		"finish_reason": "stop",
	}
}

func writeStreamReply(w http.ResponseWriter, choice map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	delta := choice["delta"]
	fr := choice["finish_reason"]
	chunk1, _ := json.Marshal(map[string]any{
		"id":      "cmpl-1",
		"object":  "chat.completion.chunk",
		"choices": []map[string]any{{"index": 0, "delta": delta}},
	})
	chunk2, _ := json.Marshal(map[string]any{
		"id":      "cmpl-1",
		"object":  "chat.completion.chunk",
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": fr}},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2) // test response writer
}

func TestWiredParallelGenerateImageAndSwitchNowIsolation(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		var chatACalls, chatBCalls atomic.Int32
		chatA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chatACalls.Add(1) == 1 {
				writeStreamReply(w, chatToolCallsReply(
					map[string]any{"id": "tc_p1", "type": "function", "function": map[string]any{"name": "generate_image", "arguments": `{"prompt":"sun"}`}},
					map[string]any{"id": "tc_p2", "type": "function", "function": map[string]any{"name": "generate_image", "arguments": `{"prompt":"moon"}`}},
				))
				return
			}
			writeStreamReply(w, chatTextReply("unexpectedly stayed on chat-a"))
		}))
		t.Cleanup(chatA.Close)

		chatB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			chatBCalls.Add(1)
			writeStreamReply(w, chatTextReply("switched to chat-b cleanly"))
		}))
		t.Cleanup(chatB.Close)

		b64 := tinyPNGBase64(t)
		var imgCalls atomic.Int32
		inFlight := make(chan struct{}, 2)
		release := make(chan struct{})
		var releaseOnce sync.Once
		ungate := func() { releaseOnce.Do(func() { close(release) }) }
		imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			imgCalls.Add(1)
			inFlight <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]any{
				"created": 1700000000,
				"data":    []map[string]any{{"b64_json": b64}},
			}); err != nil {
				t.Errorf("encode fake image reply: %v", err)
			}
		}))
		t.Cleanup(func() {
			ungate()
			imgSrv.Close()
		})

		deploy := &wire.DeployConfig{
			DefaultModel: "up-model",
			Channels: []wire.DeployChannel{
				{ID: "chat-a", Name: "chat-a", Format: "openai", BaseURL: chatA.URL + "/v1", Key: kernel.NewSecret("sk-a"), Models: []wire.DeployBinding{{ID: "up-model"}}},
				{ID: "chat-b", Name: "chat-b", Format: "openai", BaseURL: chatB.URL + "/v1", Key: kernel.NewSecret("sk-b"), Models: []wire.DeployBinding{{ID: "up-model"}}},
				{ID: "img-up", Name: "img-up", Format: "openai", BaseURL: imgSrv.URL + "/v1", Key: kernel.NewSecret("sk-i"), Models: []wire.DeployBinding{{ID: "gpt-image-2.6-sunburst"}}},
			},
		}
		p := newWireProcWith(t, db, wire.Options{Deploy: deploy})
		p.start()

		adm, st := p.startRun("", map[string]any{
			"key":     "parallel-img-switch",
			"message": map[string]any{"content": "generate two images in parallel"},
			"agent": map[string]any{
				"model":       "up-model",
				"image_model": "gpt-image-2.6-sunburst",
				"inline": map[string]any{
					"instructions": "artist",
					"tools":        []string{"image"},
					"skills":       []string{},
				},
			},
		})
		// Read RUN_STARTED to confirm stream started.
		first, ok := st.next()
		if !ok || first.typ() != "RUN_STARTED" {
			t.Fatalf("first frame = %v (%v), want RUN_STARTED", first, ok)
		}

		// Wait until BOTH parallel generate_image calls are in-flight on imgSrv.
		for range 2 {
			select {
			case <-inFlight:
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for parallel generate_image calls")
			}
		}

		// Issue SwitchNow on the branch while both generate_image calls are in-flight.
		// Because generate_image runs with Branch == "", it is unaffected AND does NOT clobber the main switch.
		p.call(http.MethodPost, "/api/branches/"+adm.Branch+"/switch-channel", map[string]any{"to": "managed:chat-b"}, http.StatusOK, nil)

		ungate()
		rest := st.rest()
		if len(rest) == 0 || rest[len(rest)-1].typ() != "RUN_FINISHED" {
			t.Fatalf("stream ended %v, want RUN_FINISHED", types(rest))
		}
		if imgCalls.Load() != 2 {
			t.Fatalf("parallel generate_image calls = %d, want 2", imgCalls.Load())
		}
		if chatACalls.Load() != 1 || chatBCalls.Load() != 1 {
			t.Fatalf("chat channels hit: chat-a=%d chat-b=%d; want chat-a=1 chat-b=1 (SwitchNow isolated from generate_image)", chatACalls.Load(), chatBCalls.Load())
		}
	})
}

func TestWiredNativeQueueFrozenMetadataAndRoundDiscard(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		b64 := tinyPNGBase64(t)
		inFlight := make(chan struct{}, 2)
		release := make(chan struct{})
		var releaseOnce sync.Once
		ungate := func() { releaseOnce.Do(func() { close(release) }) }
		var imgCallCount atomic.Int32
		imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if imgCallCount.Add(1) == 1 {
				inFlight <- struct{}{}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]any{
				"created": 1700000000,
				"data":    []map[string]any{{"b64_json": b64}},
			}); err != nil {
				t.Errorf("encode fake image reply: %v", err)
			}
		}))
		t.Cleanup(func() {
			ungate()
			imgSrv.Close()
		})

		// Chat server drops stream mid-reply on attempt 1 (triggering archive + round_discard),
		// then succeeds on attempt 2.
		var chatCalls atomic.Int32
		chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chatCalls.Add(1) == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				fl, _ := w.(http.Flusher)
				chunk, _ := json.Marshal(map[string]any{
					"id":     "cmpl-cut",
					"object": "chat.completion.chunk",
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{"role": "assistant", "content": "partial"},
					}},
				})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk) // test response writer
				if fl != nil {
					fl.Flush()
				}
				// Hijack and hard-close without [DONE] to force a mid-stream reset retry.
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close() // deliberate mid-stream cut
						return
					}
				}
				return
			}
			writeStreamReply(w, chatTextReply("recovered full answer"))
		}))
		t.Cleanup(chatSrv.Close)

		p := newWireProcWith(t, db, wire.Options{Deploy: imageDeploy(chatSrv.URL+"/v1", imgSrv.URL+"/v1")})
		p.start()

		// 1. Start an active pure-image run and hold it in flight.
		adm, st := p.startRun("", map[string]any{
			"key":     "busy-pure-1",
			"message": map[string]any{"content": "first drawing"},
			"agent": map[string]any{
				"chat":  true,
				"model": "gpt-image-2.6-sunburst",
			},
		})
		first, ok := st.next()
		if !ok || first.typ() != "RUN_STARTED" {
			t.Fatalf("first frame = %v (%v), want RUN_STARTED", first, ok)
		}
		select {
		case <-inFlight:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for active pure-image run")
		}

		// 2. Queue a second pure-image turn via POST /api/branches/{id}/messages -> 202 receipt MUST include model & image_params.
		var receipt struct {
			Deliver     string         `json:"deliver"`
			Model       string         `json:"model"`
			ImageParams map[string]any `json:"image_params"`
		}
		p.call(http.MethodPost, branchesPath+adm.Branch+"/messages", map[string]any{
			"key":     "queued-pure-2",
			"queue":   true,
			"deliver": "run_end",
			"message": map[string]any{"content": "second drawing"},
			"agent": map[string]any{
				"chat":         true,
				"model":        "glm-image",
				"image_params": map[string]any{"aspect_ratio": "16:9", "n": 1},
			},
		}, http.StatusAccepted, &receipt)
		if receipt.Deliver != "run_end" || receipt.Model != "glm-image" || receipt.ImageParams["aspect_ratio"] != "16:9" {
			t.Fatalf("202 queued receipt = %+v, want deliver=run_end model=glm-image aspect_ratio=16:9", receipt)
		}

		// 3. GET /api/branches/{id}/inbox MUST also return frozen model & image_params.
		var inboxResp struct {
			Items []struct {
				Model       string         `json:"model"`
				ImageParams map[string]any `json:"image_params"`
			} `json:"items"`
		}
		p.call(http.MethodGet, branchesPath+adm.Branch+"/inbox", nil, http.StatusOK, &inboxResp)
		if len(inboxResp.Items) != 1 || inboxResp.Items[0].Model != "glm-image" || inboxResp.Items[0].ImageParams["aspect_ratio"] != "16:9" {
			t.Fatalf("GET inbox = %+v, want 1 item with model=glm-image aspect_ratio=16:9", inboxResp)
		}

		ungate()
		rest := st.rest()
		if len(rest) == 0 || rest[len(rest)-1].typ() != "RUN_FINISHED" {
			t.Fatalf("busy pure-image stream ended %v, want RUN_FINISHED", types(rest))
		}

		// 4. Verify round_discard (preserved=true) path on a fresh chat run whose 1st attempt resets mid-stream.
		rDisc := p.send("", map[string]any{
			"key":     "discard-check-1",
			"message": map[string]any{"content": "say hello"},
			"agent": map[string]any{
				"chat":  true,
				"model": "up-model",
			},
		})
		sawRoundDiscard := false
		for _, f := range rDisc.frames {
			if f.typ() == "CUSTOM" && f.ev["name"] == "round_discard" {
				val, _ := f.ev["value"].(map[string]any)
				if val["preserved"] == true {
					sawRoundDiscard = true
				}
			}
		}
		if !sawRoundDiscard {
			t.Fatalf("expected CUSTOM round_discard (preserved=true) on mid-stream retry; frames=%v", types(rDisc.frames))
		}
	})
}
