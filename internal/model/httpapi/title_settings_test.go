package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestModelSettingsTitleSummary(t *testing.T) {
	t.Parallel()
	f := newFakes()
	h := f.handler()

	// Fresh owner defaults to title_summary_enabled=true and empty model.
	rec := do(t, h, alice, "GET", "/model/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /model/settings = %d %s", rec.Code, rec.Body.String())
	}
	var got modelSettingsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.TitleSummaryEnabled || got.TitleSummaryModel != "" {
		t.Fatalf("initial settings = %+v, want title_summary_enabled=true model=\"\"", got)
	}

	// Create a text model and a pure-image model.
	textRes := do(t, h, alice, "POST", "/catalog", `{"key":"fast-chat","name":"Fast Chat"}`)
	if textRes.Code != http.StatusCreated {
		t.Fatalf("POST /catalog text = %d %s", textRes.Code, textRes.Body.String())
	}
	imgRes := do(t, h, alice, "POST", "/catalog", `{"key":"pure-img","name":"Pure Img","capabilities":{"in":["text"],"out":["image"]}}`)
	if imgRes.Code != http.StatusCreated {
		t.Fatalf("POST /catalog img = %d %s", imgRes.Code, imgRes.Body.String())
	}

	// Pure-image model is rejected for title_summary_model.
	bad := do(t, h, alice, "PUT", "/model/settings", `{"title_summary_model":"pure-img"}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("PUT pure-image title_summary_model = %d %s, want 400", bad.Code, bad.Body.String())
	}

	// Text model and toggle update succeed and persist.
	ok := do(t, h, alice, "PUT", "/model/settings", `{"title_summary_enabled":false,"title_summary_model":"fast-chat"}`)
	if ok.Code != http.StatusOK {
		t.Fatalf("PUT /model/settings = %d %s", ok.Code, ok.Body.String())
	}
	if err := json.Unmarshal(ok.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TitleSummaryEnabled || got.TitleSummaryModel != "fast-chat" {
		t.Fatalf("updated settings = %+v", got)
	}

	// Clearing model restores "" while preserving title_summary_enabled.
	clr := do(t, h, alice, "PUT", "/model/settings", `{"title_summary_model":""}`)
	if clr.Code != http.StatusOK {
		t.Fatalf("PUT clear = %d %s", clr.Code, clr.Body.String())
	}
	if err := json.Unmarshal(clr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TitleSummaryEnabled || got.TitleSummaryModel != "" {
		t.Fatalf("cleared settings = %+v", got)
	}
}
