package protocol_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/domain"
)

// 只比较回环服务收到的消息数组原文，排除请求标识等外层字段。
// 这能定位历史从哪里开始变化，无法测量上游的缓存命中。
func TestWirePrefixMediaProjection(t *testing.T) {
	t.Parallel()
	fixtures := formatFixtures()
	for _, ff := range fixtures {
		if ff.format == domain.FormatOpenAI {
			ff.format = domain.FormatNewAPI
			fixtures = append(fixtures, ff)
		}
	}
	for _, ff := range fixtures {
		if !domain.TraitsOf(ff.format).ImageURL {
			continue
		}
		t.Run(string(ff.format), func(t *testing.T) {
			n := newNative(t, ff.reply)
			field := "messages"
			if ff.format == domain.FormatOpenAIResponses {
				field = "input"
			}
			send := func(image ...schema.MessageInputPart) string {
				t.Helper()
				parts := []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "describe"}}
				raw := sendWithTools(t, n, ff.format, ff.cfg, nil, []*schema.Message{
					schema.UserMessage("start"), schema.AssistantMessage("ready", nil),
					{Role: schema.User, UserInputMultiContent: append(parts, image...)},
					schema.AssistantMessage("done", nil), schema.UserMessage("continue"),
				})
				var body map[string]json.RawMessage
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Fatal(err)
				}
				return string(body[field])
			}
			remote := func(url string) schema.MessageInputPart {
				return schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{URL: &url}}}
			}
			const url = "https://example.invalid/chart.png?v=1"
			const renewed = "https://example.invalid/chart.png?v=2"
			data := base64.StdEncoding.EncodeToString(samplePNGBytes)
			text := send()
			linked := send(remote(url))
			changed := send(remote(renewed))
			inline := send(b64Image(data))
			if text != send() || inline != send(b64Image(data)) || linked != send(remote(url)) {
				t.Fatal("identical history changed on replay")
			}
			if changed == linked || changed != strings.Replace(linked, url, renewed, 1) {
				t.Fatalf("query change: %s -> %s", linked, changed)
			}

			urlBlock, inlineBlock := historyImageBlock(t, linked), historyImageBlock(t, inline)
			dataURL := "data:image/png;base64," + data
			var wantURL, wantInline string
			switch ff.format {
			case domain.FormatAnthropic:
				wantURL = `{"type":"image","source":{"type":"url","url":"` + url + `"}}`
				wantInline = `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}}`
			case domain.FormatOpenAIResponses:
				wantURL = `{"type":"input_image","detail":"auto","image_url":"` + url + `"}`
				wantInline = strings.Replace(wantURL, url, dataURL, 1)
			default:
				wantURL = `{"type":"image_url","image_url":{"url":"` + url + `"}}`
				wantInline = strings.Replace(wantURL, url, dataURL, 1)
			}
			if !sameJSON(t, urlBlock, wantURL) || !sameJSON(t, inlineBlock, wantInline) {
				t.Fatalf("unexpected image blocks: %s -> %s", urlBlock, inlineBlock)
			}
			if strings.Replace(linked, ","+string(urlBlock), "", 1) != text ||
				strings.Replace(linked, string(urlBlock), string(inlineBlock), 1) != inline {
				t.Fatalf("history outside the image changed: %s / %s / %s", text, linked, inline)
			}
			t.Logf("%s[2].content[1]: %s -> %s", field, urlBlock, inlineBlock)
			for name, other := range map[string]string{"query": changed, "inline": inline} {
				i := 0
				for i < len(linked) && i < len(other) && linked[i] == other[i] {
					i++
				}
				t.Logf("URL -> %s: %d shared prefix bytes in %s", name, i, field)
			}
		})
	}
}

func historyImageBlock(t *testing.T, raw string) json.RawMessage {
	t.Helper()
	var history []wireMessage
	if err := json.Unmarshal([]byte(raw), &history); err != nil || len(history) != 5 || history[2].Role != "user" {
		t.Fatalf("unexpected history: %s (%v)", raw, err)
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(history[2].Content, &blocks); err != nil || len(blocks) != 2 {
		t.Fatalf("unexpected content: %s (%v)", history[2].Content, err)
	}
	return blocks[1]
}
