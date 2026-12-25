package runevent

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/resourceuri"
)

// editImages hands each image a run shows to edit, and only those: the
// value of an image_content and each tool_result_metadata image. A tool's
// own fields keep their values, its large numbers exact; an event edit
// changed nothing in, or of another kind, comes back as it was.
func TestEditImagesFindsEachShownImage(t *testing.T) {
	ev := func(name, value string) Event {
		return Event{Type: Custom, Name: name, ContentAt: 7, Value: json.RawMessage(value)}
	}
	var seen []string
	edit := func(img map[string]any) (bool, error) {
		u, _ := img["url"].(string)
		seen = append(seen, u)
		img["url"] = "signed:" + u
		return true, nil
	}

	out, changed, err := editImages(ev(ImageContentName, `{"messageId":"m1","url":"a"}`), edit)
	if err != nil || !changed || out.ContentAt != 7 || !strings.Contains(string(out.Value), `"url":"signed:a"`) {
		t.Fatalf("image_content = %s, %v, %v", out.Value, changed, err)
	}
	meta := `{"raw":{"n":12345678901234567890,"url":"https://x"},"images":[{"url":"b"},{"url":"c"}]}`
	out, changed, err = editImages(ev(ToolResultMetadataName, meta), edit)
	if err != nil || !changed || !strings.Contains(string(out.Value), `"n":12345678901234567890`) ||
		!strings.Contains(string(out.Value), `"url":"https://x"`) {
		t.Fatalf("tool_result_metadata = %s, %v, %v", out.Value, changed, err)
	}
	if strings.Join(seen, ",") != "a,b,c" {
		t.Fatalf("edited %v, want the image_content and both metadata images", seen)
	}

	other := ev(MessageUsageName, `{"url":"d"}`)
	if out, changed, err := editImages(other, edit); err != nil || changed || string(out.Value) != `{"url":"d"}` {
		t.Fatalf("message_usage = %s, %v, %v, want it untouched", out.Value, changed, err)
	}
	none := ev(ToolResultMetadataName, `{"toolCallId":"c1"}`)
	if out, changed, err := editImages(none, edit); err != nil || changed || string(out.Value) != `{"toolCallId":"c1"}` {
		t.Fatalf("metadata without images = %s, %v, %v", out.Value, changed, err)
	}
	nullVal := ev(ImageContentName, `null`)
	if out, changed, err := editImages(nullVal, func(map[string]any) (bool, error) {
		t.Fatal("edit called on null value")
		return false, nil
	}); err != nil || changed || string(out.Value) != `null` {
		t.Fatalf("null value = %s, %v, %v", out.Value, changed, err)
	}
	if _, _, err := editImages(ev(ImageContentName, `{"url":`), edit); err == nil {
		t.Fatal("an undecodable value edited without error")
	}
	if _, _, err := editImages(ev(ImageContentName, `{"url":"a"} {}`), edit); err == nil {
		t.Fatal("trailing data after JSON edited without error")
	}
}

// SignImages writes each stored image as clients see it: never its key,
// place or source as stored, but s3_key, a signed url, ref, source_ref and
// origin_key. An image whose key does not sign keeps its identity without a
// url; only an image_content without one is incomplete. A keyless image of
// an older log keeps a fetchable url and loses any other.
func TestSignImages(t *testing.T) {
	ev := func(name, value string) Event {
		return Event{Type: Custom, Name: name, ContentAt: 11, Value: json.RawMessage(value)}
	}
	sign := func(key string) (string, error) {
		switch key {
		case "k/s3":
			return "https://s3.example/" + key, nil
		case "k/local":
			return "/api/blob/" + key + "?sig=1", nil
		default:
			return "", errors.New("cannot sign")
		}
	}
	decode := func(t *testing.T, e Event) map[string]any {
		t.Helper()
		var v map[string]any
		if err := json.Unmarshal(e.Value, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	stored := func(key string) string {
		return `{"messageId":"m1","mime_type":"image/png","key":"` + key + `","attach":{"node":"m1","idx":2}}`
	}

	for _, tc := range []struct{ key, want string }{
		{"k/s3", "https://s3.example/k/s3"},
		{"k/local", "/api/blob/k/local?sig=1"},
	} {
		out, complete, err := SignImages(ev(ImageContentName, stored(tc.key)), sign)
		if err != nil || !complete || out.ContentAt != 11 {
			t.Fatalf("%s: complete=%v err=%v", tc.key, complete, err)
		}
		want := map[string]any{"messageId": "m1", "mime_type": "image/png", "url": tc.want, "s3_key": tc.key,
			"ref": "attachment:/m1/2", "origin_key": "key:" + tc.key}
		if got := decode(t, out); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %v, want %v", tc.key, got, want)
		}
	}

	out, complete, err := SignImages(ev(ImageContentName, stored("k/bad")), sign)
	if err != nil || complete {
		t.Fatalf("unsignable image_content: complete=%v err=%v", complete, err)
	}
	if got := decode(t, out); got["url"] != nil || got["key"] != nil || got["s3_key"] != "k/bad" || got["ref"] != "attachment:/m1/2" {
		t.Fatalf("unsignable image_content = %v, want its identity without a url", got)
	}
	if out, complete, err := SignImages(ev(ImageContentName, stored("k/s3")), nil); err != nil || complete ||
		decode(t, out)["url"] != nil || decode(t, out)["s3_key"] != "k/s3" {
		t.Fatalf("no signer: %s complete=%v err=%v", out.Value, complete, err)
	}

	for _, bad := range []string{"legacy-scheme:u/o1/i1", "//evil.com/x.png", `/\evil.com/x.png`, "data:text/html,<script>alert(1)</script>", "data:image/svg+xml;base64,AAAA"} {
		raw, _ := json.Marshal(map[string]any{"messageId": "m1", "mime_type": "image/png", "url": bad})
		if out, complete, err := SignImages(ev(ImageContentName, string(raw)), sign); err != nil || complete ||
			strings.Contains(string(out.Value), `"url"`) {
			t.Fatalf("unsafe keyless url %q: %s complete=%v err=%v", bad, out.Value, complete, err)
		}
	}
	for _, u := range []string{"https://s3.example/a", "http://minio:9000/a", "/api/blob/a?sig=1", "data:image/png;base64,AAAA"} {
		out, complete, err := SignImages(ev(ImageContentName, `{"messageId":"m1","mime_type":"image/png","url":"`+u+`"}`), sign)
		if err != nil || !complete || !strings.Contains(string(out.Value), `"url":"`+u+`"`) {
			t.Fatalf("fetchable %q: out=%s complete=%v err=%v", u, out.Value, complete, err)
		}
	}
	if _, _, err := SignImages(ev(ImageContentName, `{"messageId":"m1","key":"k/s3","attach":"attachment:/m1/0"}`), sign); err == nil {
		t.Fatal("a stored place that is not {node, idx} signed without error")
	}

	// Metadata images keep their order, a copy names its original and
	// merges with it, and an unsignable one keeps its identity.
	meta := `{"tool_call_id":"tc1","images":[` +
		`{"mime_type":"image/png","key":"k/local","attach":{"node":"t1","idx":0}},` +
		`{"mime_type":"image/jpeg","key":"k/bad","attach":{"node":"t1","idx":1},"source":{"node":"a1","idx":0},"origin":"k/orig"},` +
		`{"mime_type":"image/jpeg","key":"k/s3","attach":{"node":"t1","idx":2},"source":{"node":"gone","idx":3}},` +
		`{"mime_type":"image/png","url":"legacy-scheme:u/o1/old"},` +
		`{"mime_type":"image/png","url":"/api/blob/existing?sig=2"}` +
		`]}`
	out, complete, err = SignImages(ev(ToolResultMetadataName, meta), sign)
	if err != nil || !complete {
		t.Fatalf("meta: complete=%v err=%v", complete, err)
	}
	var got struct {
		ToolCallID string           `json:"tool_call_id"`
		Images     []map[string]any `json:"images"`
	}
	if err := json.Unmarshal(out.Value, &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"mime_type": "image/png", "url": "/api/blob/k/local?sig=1", "s3_key": "k/local", "ref": "attachment:/t1/0", "origin_key": "key:k/local"},
		{"mime_type": "image/jpeg", "s3_key": "k/bad", "ref": "attachment:/t1/1", "source_ref": "attachment:/a1/0", "origin_key": "key:k/orig"},
		{"mime_type": "image/jpeg", "url": "https://s3.example/k/s3", "s3_key": "k/s3", "ref": "attachment:/t1/2",
			"source_ref": "attachment:/gone/3", "origin_key": "ref:attachment:/gone/3"},
		{"mime_type": "image/png"},
		{"mime_type": "image/png", "url": "/api/blob/existing?sig=2"},
	}
	if got.ToolCallID != "tc1" || !reflect.DeepEqual(got.Images, want) {
		t.Fatalf("meta images =\n%v\nwant\n%v", got.Images, want)
	}
}

// A round_remnant's images leave as SignImages writes them: an image
// whose key does not sign keeps its identity, and the legacy replay sends
// it as an image_content without a url.
func TestRemnantImagesKeepIdentity(t *testing.T) {
	sign := func(key string) (string, error) {
		if key == "k/bad" {
			return "", errors.New("cannot sign")
		}
		return "/s/" + key, nil
	}
	in := []RemnantImage{
		{ShownImage: ShownImage{MIMEType: "image/png", Key: "k/ok", Attach: resourceuri.AttachmentRef{Node: "m1", Index: 0}}},
		{ShownImage: ShownImage{MIMEType: "image/png", Key: "k/bad", Attach: resourceuri.AttachmentRef{Node: "m1", Index: 1}}},
		{ExitImage: ExitImage{URL: "/older"}, ShownImage: ShownImage{MIMEType: "image/gif"}},
		{ShownImage: ShownImage{MIMEType: "image/gif"}},
	}
	out := SignRemnantImages(in, sign)
	want := []RemnantImage{
		{ShownImage: ShownImage{MIMEType: "image/png"},
			ExitImage: ExitImage{URL: "/s/k/ok", S3Key: "k/ok", Ref: "attachment:/m1/0", OriginKey: "key:k/ok"}},
		{ShownImage: ShownImage{MIMEType: "image/png"},
			ExitImage: ExitImage{S3Key: "k/bad", Ref: "attachment:/m1/1", OriginKey: "key:k/bad"}},
		in[2],
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("SignRemnantImages =\n%+v\nwant\n%+v", out, want)
	}
	b, err := json.Marshal(out[1])
	if err != nil || string(b) != `{"mime_type":"image/png","s3_key":"k/bad","ref":"attachment:/m1/1","origin_key":"key:k/bad"}` {
		t.Fatalf("remnant image JSON = %s, %v", b, err)
	}

	evs, err := ExpandRemnantLegacy(RoundRemnant{KeepID: "m1", RemnantID: "m0", KeepImages: out}, "round_discard", ImageContentName, nil)
	if err != nil {
		t.Fatal(err)
	}
	var images []string
	for _, ev := range evs {
		if ev.Name == ImageContentName {
			images = append(images, string(ev.Value))
		}
	}
	wantImages := []string{
		`{"messageId":"m1","mime_type":"image/png","url":"/s/k/ok","s3_key":"k/ok","ref":"attachment:/m1/0","origin_key":"key:k/ok"}`,
		`{"messageId":"m1","mime_type":"image/png","s3_key":"k/bad","ref":"attachment:/m1/1","origin_key":"key:k/bad"}`,
		`{"messageId":"m1","mime_type":"image/gif","url":"/older"}`,
	}
	if !slices.Equal(images, wantImages) {
		t.Fatalf("replayed image_content =\n%s\nwant\n%s", strings.Join(images, "\n"), strings.Join(wantImages, "\n"))
	}
}

// No field a ShownImage stores reaches a client: an image with every one
// of them set leaves as its MIME type and its ExitImage alone.
func TestSignImagesHidesEveryStoredField(t *testing.T) {
	img := ShownImage{MIMEType: "image/png", Key: "k/1", Attach: resourceuri.AttachmentRef{Node: "m1", Index: 1},
		Source: resourceuri.AttachmentRef{Node: "m0"}, OriginBlobKey: "k/0"}
	value, err := json.Marshal(ImageContent{MessageID: "m1", ShownImage: img})
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err := json.Unmarshal(value, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != reflect.TypeFor[ShownImage]().NumField()+1 {
		t.Fatalf("stored %v, want every ShownImage field set", stored)
	}
	out, _, err := SignImages(Event{Type: Custom, Name: ImageContentName, Value: value}, func(k string) (string, error) { return "/api/blob/" + k, nil })
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Value, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"messageId": "m1", "mime_type": "image/png", "url": "/api/blob/k/1", "s3_key": "k/1",
		"ref": "attachment:/m1/1", "source_ref": "attachment:/m0/0", "origin_key": "key:k/0"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("client sees %v, want %v", got, want)
	}
}
