package wiretest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	machineproto "github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// ownerChat runs the first user's chat and returns its branch, tree, and run.
func ownerChat(t *testing.T, c *client) (branch, tree, runID string) {
	t.Helper()
	rec := c.request(http.MethodPost, "/api/trees", c.chat("private-run", "private question"), token)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/trees = %d %s", rec.Code, rec.Body.String())
	}
	var adm nativeAdmission
	if err := json.Unmarshal(rec.Body.Bytes(), &adm); err != nil {
		t.Fatalf("decode admission: %v", err)
	}
	ev := c.request(http.MethodGet, "/api/branches/"+adm.Branch+"/events?run="+adm.Run, "", token)
	fs := frames(t, ev.Body.String())
	if ev.Code != http.StatusOK || len(fs) < 2 || fs[0]["type"] != "RUN_STARTED" || fs[len(fs)-1]["type"] != "RUN_FINISHED" {
		t.Fatalf("chat stream %d %s", ev.Code, ev.Body.String())
	}
	if adm.Branch == "" || adm.Tree == "" || adm.Run == "" {
		t.Fatalf("incomplete admission %+v", adm)
	}
	return adm.Branch, adm.Tree, adm.Run
}

// firstMessage is the number of the first message of the owner's branch.
func firstMessage(t *testing.T, c *client, branch string) int64 {
	t.Helper()
	var h struct {
		Messages []struct {
			No int64 `json:"no"`
		} `json:"messages"`
	}
	c.call(http.MethodGet, "/api/branches/"+branch+"/messages", nil, http.StatusOK, &h)
	if len(h.Messages) == 0 {
		t.Fatal("the branch has no message")
	}
	return h.Messages[0].No
}

func TestOwnerBoundaryAcrossRoutes(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("private reply"))
		c := newClient(t, db, up)
		branch, tree, runID := ownerChat(t, c)
		first := firstMessage(t, c, branch)

		machine := pairMachine(t, c)
		file, folder, key := privateFile(t, c)
		c.call(http.MethodPut, "/api/push/devices/dev-owner", map[string]string{
			"platform":     "ios",
			"environment":  "production",
			"device_token": strings.Repeat("a", 64),
		}, http.StatusNoContent, nil)
		var exec string
		if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
			return query.Of(s).QueryRow(`SELECT id FROM execution_executions WHERE branch = ? AND kind = 'run'`, branch).Scan(&exec)
		}); err != nil {
			t.Fatal(err)
		}
		// Resolve the second principal before measuring protected resource rows.
		c.request(http.MethodGet, "/api/runs/active", "", otherToken)
		cases := []struct {
			method, path, body string
			status             int
		}{
			// Activity
			{"POST", "/api/activity/branches/" + branch + "/read", `{"up_to":1}`, 404},
			{"POST", "/api/activity/branches/" + branch + "/unread", `{}`, 404},
			{"POST", "/api/activity/trees/" + tree + "/ack", `{"runs":["private-run"]}`, 404},

			// Agent
			{"GET", "/api/agents/" + c.agent, "", 404},
			{"PUT", "/api/agents/" + c.agent, `{"version":1,"spec":{"name":"changed","mode":"chat"}}`, 404},
			{"PATCH", "/api/agents/" + c.agent, `{"version":1,"name":"changed"}`, 404},
			{"DELETE", "/api/agents/" + c.agent + "?version=1", "", 404},
			{"GET", "/api/trees/" + tree + "/agent-draft", "", 404},
			{"PUT", "/api/trees/" + tree + "/agent-draft", `{"base":"builtin:agent","version":0,"spec":{"name":"Mine","mode":"agent"}}`, 404},
			{"PUT", "/api/trees/" + tree + "/agent-draft", `{"base":"builtin:agent","version":1,"spec":{"name":"Mine","mode":"agent"}}`, 404},
			{"DELETE", "/api/trees/" + tree + "/agent-draft?version=1", "", 404},
			{"POST", "/api/trees/" + tree + "/agent-draft/promote", `{"version":1}`, 404},
			{"POST", "/api/trees/" + tree + "/agent-draft/save-as", `{"version":1,"id":"stolen","name":"stolen"}`, 404},

			// Capture (admin-gated)
			{"GET", "/api/experience/recordings/private/bundle", "", 403},
			{"PATCH", "/api/experience/recordings/private", `{}`, 403},

			// Conversation
			{"GET", "/api/trees/" + tree + "/map", "", 404},
			{"GET", "/api/trees/" + tree + "/messages", "", 403},
			{"GET", "/api/branches/" + branch + "/history", "", 404},
			{"GET", "/api/branches/" + branch + "/messages", "", 403},
			{"GET", "/api/branches/" + branch + "/files", "", 403},
			{"POST", "/api/branches/" + branch + "/attachments/resolve", `{"refs":["attachment:/x/0"]}`, 403},
			{"GET", "/api/branches/" + branch + "/attachments/content?ref=attachment:/x/0", "", 403},
			{"PATCH", "/api/branches/" + branch, `{"pinned":true}`, 404},
			{"GET", "/api/cloud-space/entries/" + file + "/references", "", 403},

			// Environment & Terminal
			{"GET", "/api/branches/" + branch + "/environment", "", 404},
			{"PUT", "/api/branches/" + branch + "/environment/focus", `{"kind":"machine","machine_id":"` + machine + `"}`, 404},
			{"PUT", "/api/branches/" + branch + "/environment/lock", `{"locked":true}`, 404},
			{"POST", "/api/branches/" + branch + "/environment/mounts", `{"machine_id":"` + machine + `"}`, 404},
			{"DELETE", "/api/branches/" + branch + "/environment/mounts", "", 404},
			{"DELETE", "/api/branches/" + branch + "/environment/mounts/" + machine, "", 404},
			{"DELETE", "/api/branches/" + branch + "/environment/world-mounts/w1", "", 404},
			{"GET", "/api/environments/" + machine, "", 404},
			{"PATCH", "/api/environments/" + machine, `{"name":"changed"}`, 404},
			{"PATCH", "/api/environments/" + machine + "/spec", `{"profile":"default"}`, 404},
			{"POST", "/api/environments/" + machine + "/wake", `{}`, 404},
			{"POST", "/api/environments/" + machine + "/sleep", `{}`, 404},
			{"DELETE", "/api/environments/" + machine, "", 404},
			{"GET", "/api/environments/" + machine + "/files", "", 404},
			{"GET", "/api/environments/" + machine + "/files/content?path=/private", "", 404},
			{"POST", "/api/environments/" + machine + "/files", `{}`, 404},
			{"GET", "/api/environments/" + machine + "/terminal?cols=80&rows=24", "", 404},
			{"DELETE", "/api/environments/previews/pv1", "", 404},
			{"POST", "/api/environments/previews/pv1/open-ticket", `{}`, 404},
			{"GET", "/api/environments/" + machine + "/previews", "", 404},
			{"POST", "/api/environments/" + machine + "/previews", `{"port":8080}`, 404},

			// Execution & Tasks
			{"GET", "/api/executions/" + exec, "", 404},
			{"GET", "/api/executions/" + exec + "/lineage", "", 404},
			{"POST", "/api/executions/" + exec + "/cancel", "", 404},
			{"GET", "/api/trees/" + tree + "/tasks", "", 200},
			{"POST", "/api/trees/" + tree + "/tasks/" + exec + "/cancel", "", 404},

			// Files & Cloud Space
			{"GET", "/api/files/download-url?s3_key=" + url.QueryEscape(key), "", 403},
			{"GET", "/api/cloud-space/files/" + file + "/content", "", 403},
			{"GET", "/api/cloud-space/files/" + file + "/download-url", "", 403},
			{"DELETE", "/api/cloud-space/files/" + file, "", 403},
			{"DELETE", "/api/cloud-space/entries/" + file, "", 403},
			{"POST", "/api/cloud-space/entries/" + file + "/move", `{"target_folder":""}`, 403},
			{"GET", "/api/cloud-space/entries/" + file + "/delete-impact", "", 403},
			{"POST", "/api/cloud-space/folders/" + folder + "/move", `{"target_folder":""}`, 403},
			{"GET", "/api/cloud-space/folders/" + folder + "/delete-impact", "", 403},
			{"DELETE", "/api/cloud-space/folders/" + folder, "", 403},

			// Inbox & Questions
			{"DELETE", "/api/inbox/1", "", 404},
			{"GET", "/api/branches/" + branch + "/inbox", "", 404},
			{"GET", "/api/runs/" + exec + "/questions", "", 200},
			{"GET", "/api/branches/" + branch + "/questions", "", 404},
			{"POST", "/api/questions/q1/answer", `{"selections":[]}`, 404},
			{"POST", "/api/questions/q1/presence", `{"client":"c1","watching":true}`, 404},

			// Machines
			{"PATCH", "/api/machines/" + machine, `{"name":"changed"}`, 404},
			{"DELETE", "/api/machines/" + machine, "", 404},

			// Models, Channels, Catalog & Admin
			{"PATCH", "/api/channels/" + c.channel, `{"version":1,"name":"changed"}`, 404},
			{"PUT", "/api/channels/" + c.channel + "/key", `{"version":1,"key":{"plain":"new"}}`, 404},
			{"PUT", "/api/channels/" + c.channel + "/enabled", `{"version":1,"enabled":false}`, 404},
			{"DELETE", "/api/channels/" + c.channel + "?version=1", "", 204},
			{"POST", "/api/channels/" + c.channel + "/unlinked", `{"version":1,"upstream":"u1"}`, 404},
			{"PUT", "/api/channels/" + c.channel + "/unlinked", `{"version":1,"upstream":"u1","formats":["openai"]}`, 404},
			{"DELETE", "/api/channels/" + c.channel + "/unlinked?version=1&upstream=u1", "", 404},
			{"GET", "/api/channels/" + c.channel + "/remote-models", "", 404},
			{"GET", "/api/channels/" + c.channel + "/balance", "", 404},
			{"PUT", "/api/channels/" + c.channel + "/binding", `{"from":{"model":"` + c.model + `","upstream":"u1","version":1},"to":{"model":"` + c.model + `","upstream":"u2","version":1}}`, 404},
			{"PATCH", "/api/catalog/" + c.model, `{"version":1,"name":"changed"}`, 404},
			{"PUT", "/api/catalog/" + c.model + "/capabilities", `{"version":1,"capabilities":{"in":["text"],"out":["text"]}}`, 404},
			{"POST", "/api/catalog/" + c.model + "/bind", `{"version":1,"channel":"` + c.channel + `","upstream":"u1"}`, 404},
			{"PUT", "/api/catalog/" + c.model + "/bindings", `{"version":1,"channel":"` + c.channel + `","upstream":"u1","formats":["openai"]}`, 404},
			{"POST", "/api/catalog/" + c.model + "/unbind", `{"version":1,"channel":"` + c.channel + `"}`, 404},
			{"POST", "/api/catalog/" + c.model + "/reorder", `{"version":1,"order":["` + c.channel + `"]}`, 404},
			{"DELETE", "/api/catalog/" + c.model + "?version=1", "", 204},
			{"GET", "/api/models/" + c.model + "/route-preview", "", 404},
			{"GET", "/api/models/" + c.model + "/capabilities", "", 404},
			{"POST", "/api/admin/channels/" + c.channel + "/credits", `{"amount":1}`, 403},
			{"PATCH", "/api/admin/channels/" + c.channel, `{"version":1}`, 403},
			{"PUT", "/api/admin/channels/" + c.channel + "/key", `{"version":1}`, 403},
			{"PUT", "/api/admin/channels/" + c.channel + "/enabled", `{"version":1}`, 403},
			{"DELETE", "/api/admin/channels/" + c.channel + "?version=1", "", 403},
			{"POST", "/api/admin/channels/" + c.channel + "/unlinked", `{"version":1}`, 403},
			{"PUT", "/api/admin/channels/" + c.channel + "/unlinked", `{"version":1}`, 403},
			{"DELETE", "/api/admin/channels/" + c.channel + "/unlinked?version=1", "", 403},
			{"GET", "/api/admin/channels/" + c.channel + "/remote-models", "", 403},
			{"GET", "/api/admin/channels/" + c.channel + "/balance", "", 403},
			{"PATCH", "/api/admin/catalog/" + c.model, `{"version":1}`, 403},
			{"PUT", "/api/admin/catalog/" + c.model + "/capabilities", `{"version":1}`, 403},
			{"POST", "/api/admin/catalog/" + c.model + "/bind", `{"version":1}`, 403},
			{"PUT", "/api/admin/catalog/" + c.model + "/bindings", `{"version":1}`, 403},
			{"POST", "/api/admin/catalog/" + c.model + "/unbind", `{"version":1}`, 403},
			{"POST", "/api/admin/catalog/" + c.model + "/reorder", `{"version":1}`, 403},
			{"DELETE", "/api/admin/catalog/" + c.model + "?version=1", "", 403},

			// Monitors
			{"GET", "/api/trees/" + tree + "/monitors", "", 200},
			{"POST", "/api/trees/" + tree + "/monitors/m1/cancel", "", 404},

			// Run & SSE
			{"GET", "/api/runs/" + exec, "", 404},
			{"GET", "/api/branches/" + branch + "/events", "", 404},
			{"GET", "/api/branches/" + branch + "/leaf", "", 404},
			{"POST", "/api/branches/" + branch + "/cancel", "", 404},
			{"POST", "/api/branches/" + branch + "/switch-channel", `{}`, 404},
			{"POST", "/api/branches/" + branch + "/messages", `{"key":"foreign-send","message":{"content":"private edit"}}`, 403},
			{"POST", "/api/branches/" + branch + "/send-now", `{"key":"foreign-now","message":{"content":"private edit"}}`, 403},
			{"POST", "/api/branches/" + branch + "/continue", `{"key":"foreign-continue"}`, 403},
			{"POST", "/api/branches/" + branch + "/regenerate", `{"key":"foreign-regen"}`, 403},
			{"POST", "/api/branches/" + branch + "/regenerate", fmt.Sprintf(`{"key":"foreign-regen-at","at_no":%d}`, first), 403},
			{"POST", "/api/branches/" + branch + "/compact", `{"key":"foreign-compact"}`, 403},
			{"POST", "/api/trees/" + tree + "/fork", fmt.Sprintf(`{"key":"foreign-fork-at","from_no":%d,"message":{"content":"private edit"}}`, first), 403},
			{"POST", "/api/trees/" + tree + "/fork", `{"key":"foreign-fork-root","from_root":true,"message":{"content":"private edit"}}`, 403},
			{"DELETE", "/api/branches/" + branch, "", 404},
			{"PATCH", "/api/inbox/1/delivery", `{"deliver":"next_call"}`, 404},
			{"GET", "/api/branches/" + branch + "/agent-selection", "", 404},
			{"PUT", "/api/branches/" + branch + "/agent-selection", `{"selection":{"chat":true},"expected_version":0}`, 404},

			// Push
			{"DELETE", "/api/push/devices/dev-owner", "", 204},
			{"PUT", "/api/push/branches/" + branch + "/live-activity", `{"device_id":"dev-owner","environment":"production","activity_token":"` + strings.Repeat("b", 64) + `"}`, 404},

			// Usage
			{"GET", "/api/usage/trees/" + tree, "", 404},
			{"GET", "/api/usage/runs/" + runID, "", 404},
		}
		before := protectedRows(t, db)
		views := []string{"/api/agents/" + c.agent, "/api/branches/" + branch + "/messages", "/api/machines", "/api/cloud-space/files"}
		snapshot := func() []string {
			var out []string
			for _, path := range views {
				r := c.request(http.MethodGet, path, "", token)
				if r.Code != http.StatusOK {
					t.Fatalf("owner read %s: %d %s", path, r.Code, r.Body.String())
				}
				out = append(out, r.Body.String())
			}
			return out
		}
		saved := snapshot()
		covered := map[string]bool{}
		for _, route := range nativeRoutes(t) {
			if !strings.Contains(route, "{") {
				continue
			}
			method, path, _ := strings.Cut(route, " ")
			path = strings.ReplaceAll(path, "{$}", "")
			exp := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pathParameter.ReplaceAllString(path, "PARAMETER")), "PARAMETER", "[^/]+") + "$")
			for _, tc := range cases {
				p, _, _ := strings.Cut(strings.TrimPrefix(tc.path, "/api"), "?")
				if tc.method == method && exp.MatchString(p) {
					covered[route] = true
				}
			}
		}
		for route := range map[string]string{
			"GET /machines/pair/{code}":       "pairing preview is shared by the code before approval",
			"GET /skills/{name}":              "skill names resolve in the caller's catalog, with shared global skills",
			"PUT /experience/turns/{turn_id}": "turn ids are scoped to the authenticated caller",
			"PUT /push/devices/{id}":          "device ids are scoped to the authenticated caller",
			"GET /user/{id}/avatar":           "avatars are readable by authenticated users",
		} {
			covered[route] = true
		}
		for _, route := range nativeRoutes(t) {
			if strings.Contains(route, "{") && !covered[route] {
				t.Errorf("owner rule lacks a scenario: %s", route)
			}
		}
		for _, tc := range cases {
			t.Run(tc.method+tc.path, func(t *testing.T) {
				rec := c.request(tc.method, tc.path, tc.body, otherToken)
				if rec.Code != tc.status {
					t.Errorf("status %d %s, want %d", rec.Code, rec.Body.String(), tc.status)
				}
				if want, ok := map[string]string{
					"/api/runs/" + exec + "/questions": `{"questions":[]}`,
					"/api/trees/" + tree + "/tasks":    `{"tasks":[]}`,
					"/api/trees/" + tree + "/monitors": `{"monitors":[]}`,
				}[tc.path]; ok && strings.TrimSpace(rec.Body.String()) != want {
					t.Errorf("private collection: %s", rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), "data:") || strings.Contains(rec.Body.String(), "private question") || strings.Contains(rec.Body.String(), "private reply") {
					t.Errorf("resource leaked: %s", rec.Body.String())
				}
				if after := protectedRows(t, db); !reflect.DeepEqual(after, before) {
					t.Errorf("rows changed: %v -> %v", before, after)
				}
				if after := snapshot(); !reflect.DeepEqual(after, saved) {
					t.Error("another owner changed a protected resource")
				}
				if rec.Code == 404 && strings.TrimSpace(rec.Body.String()) == `{"code":"NOT_FOUND","error":"not found"}` {
					t.Error("request reached route fallback")
				}
				if got := len(up.Requests()); got != 1 {
					t.Fatalf("upstream called %d times", got)
				}
			})
		}
	})
}

// A second user who names the first user's branch or tree on any native
// run-admission route is refused with 403 forbidden. Nothing is written and
// the model is not called again.
func TestAnotherOwnersChatIsRefused(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("mine"))
		c := newClient(t, db, up)
		branch, tree, _ := ownerChat(t, c)
		first := firstMessage(t, c, branch)
		// Resolve the second principal before measuring rows.
		c.request(http.MethodGet, "/api/runs/active", "", otherToken)
		rows, calls := protectedRows(t, db), len(up.Requests())
		chatAgent := map[string]any{"chat": true}
		userMsg := map[string]any{"content": "let me in"}
		for _, tc := range []struct {
			name string
			path string
			body map[string]any
		}{
			{"send", "/api/branches/" + branch + "/messages", map[string]any{"key": "run-b-send", "message": userMsg, "agent": chatAgent}},
			{"send-now", "/api/branches/" + branch + "/send-now", map[string]any{"key": "run-b-now", "message": userMsg, "agent": chatAgent}},
			{"continue", "/api/branches/" + branch + "/continue", map[string]any{"key": "run-b-cont", "agent": chatAgent}},
			{"continue switching channel", "/api/branches/" + branch + "/continue", map[string]any{"key": "run-b-sw", "agent": chatAgent, "switch_channel": true, "channel": "fake"}},
			{"regenerate", "/api/branches/" + branch + "/regenerate", map[string]any{"key": "run-b-reg", "agent": chatAgent}},
			{"regenerate with tree", "/api/branches/" + branch + "/regenerate", map[string]any{"key": "run-b-reg-t", "tree": tree, "agent": chatAgent}},
			{"regenerate at a message", "/api/branches/" + branch + "/regenerate", map[string]any{"key": "run-b-reg-at", "tree": tree, "at_no": first, "agent": chatAgent}},
			{"compact", "/api/branches/" + branch + "/compact", map[string]any{"key": "run-b-cmp", "agent": chatAgent}},
			{"fork at a message", "/api/trees/" + tree + "/fork", map[string]any{"key": "run-b-fork-at", "from_no": first, "message": userMsg, "agent": chatAgent}},
			{"fork from the root", "/api/trees/" + tree + "/fork", map[string]any{"key": "run-b-fork-root", "from_root": true, "message": userMsg, "agent": chatAgent}},
		} {
			raw, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			rec := c.request(http.MethodPost, tc.path, string(raw), otherToken)
			var errResp struct {
				Error   string `json:"error"`
				Message string `json:"message"`
			}
			if rec.Code != http.StatusForbidden || json.Unmarshal(rec.Body.Bytes(), &errResp) != nil || errResp.Error != "forbidden" || errResp.Message == "" {
				t.Errorf("%s = %d %s, want 403 forbidden", tc.name, rec.Code, rec.Body.String())
			}
			if after := protectedRows(t, db); !reflect.DeepEqual(after, rows) {
				t.Errorf("%s wrote rows: %v -> %v", tc.name, rows, after)
			}
		}
		if got := len(up.Requests()); got != calls {
			t.Errorf("the model was called %d more times", got-calls)
		}
	})
}

func protectedRows(t *testing.T, db store.DB) []int {
	t.Helper()
	tables := []string{"conv_branches", "conv_log", "inbox_items", "execution_runs", "execution_executions", "model_routes", "agent_drafts", "machine_machines", "push_devices", "push_live_activities"}
	rows := make([]int, len(tables))
	err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
		for i, table := range tables {
			if err := query.Of(s).QueryRow(fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(&rows[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// Pairing is public until approval, while poll and finalize prove possession
// of the device key independently of the account bearer.
func pairMachine(t *testing.T, c *client) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	call := func(path string, body any, status int, out any) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := c.request(http.MethodPost, "/api"+path, string(raw), "")
		if r.Code != status {
			t.Fatalf("device %s: %d %s", path, r.Code, r.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(r.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var start machineproto.PairStartResponse
	call(machineproto.PathPairStart, machineproto.PairStartRequest{PublicKey: pub, Hostname: "private-computer", OS: "linux", Arch: "arm64", ClientVersion: "test"}, 200, &start)
	for _, path := range []string{machineproto.PathPairPoll, machineproto.PathPairFinalize} {
		call(path, machineproto.PairSignedRequest{PairID: start.PairID, Sig: make([]byte, ed25519.SignatureSize)}, 401, nil)
	}
	c.call(http.MethodPost, "/api/machines/pair/confirm", map[string]string{"code": start.Code, "name": "private-computer"}, 200, nil)
	var finalized machineproto.PairFinalizeResponse
	call(machineproto.PathPairFinalize, machineproto.PairSignedRequest{PairID: start.PairID, Sig: ed25519.Sign(priv, machinedomain.PairSigningBytes(machinedomain.PairingID(start.PairID), machinedomain.PairActionFinalize))}, 200, &finalized)
	return finalized.MachineID
}

func privateFile(t *testing.T, c *client) (file, folder, key string) {
	t.Helper()
	var created struct {
		ID string `json:"id"`
	}
	c.call(http.MethodPost, "/api/cloud-space/folders", map[string]string{"path": "private"}, 201, &created)
	folder = created.ID
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "private.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("private file content")); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("path", "private"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := c.request(http.MethodPost, "/api/cloud-space/files", body.String(), token, "Content-Type", form.FormDataContentType())
	if r.Code != 201 {
		t.Fatalf("upload: %d %s", r.Code, r.Body.String())
	}
	if err := json.Unmarshal(r.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	return created.ID, folder, string(raw)
}
