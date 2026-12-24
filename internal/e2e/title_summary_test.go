//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

type modelSettingsBody struct {
	ManualChannelSwitch bool   `json:"manual_channel_switch"`
	DefaultImageModel   string `json:"default_image_model"`
	TitleSummaryEnabled bool   `json:"title_summary_enabled"`
	TitleSummaryModel   string `json:"title_summary_model"`
}

func (c *client) configureModelAndPreset(up *fakeoai.Server, id string, toolGroups ...string) (presetID, modelID string) {
	c.t.Helper()
	var ch struct {
		ID string `json:"id"`
	}
	c.call(http.MethodPost, "/api/channels", map[string]any{
		"name": id, "base_url": up.URL(), "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-" + id},
	}, http.StatusCreated, &ch)
	var m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	c.call(http.MethodPost, "/api/catalog", map[string]any{
		"name": "Fake " + id, "capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192,
		},
	}, http.StatusCreated, &m)
	c.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{
		"version": m.Version, "channel": ch.ID, "upstream": upstreamModel,
	}, http.StatusOK, nil)
	mode := "agent"
	if toolGroups == nil {
		mode, toolGroups = "chat", []string{}
	}
	var a struct {
		ID string `json:"id"`
	}
	c.call(http.MethodPost, "/api/agents", map[string]any{"id": id,
		"spec": map[string]any{"name": id, "instructions": "You are a test agent.", "model": m.ID,
			"mode": mode, "tool_groups": toolGroups, "skills": []string{}},
	}, http.StatusCreated, &a)
	return a.ID, m.ID
}

func (c *client) searchActivity(q string) []listed {
	c.t.Helper()
	var out struct {
		Branches []listed `json:"branches"`
	}
	c.call(http.MethodGet, "/api/activity/search?q="+url.QueryEscape(q), nil, http.StatusOK, &out)
	return out.Branches
}

// Fresh server and desktop processes enable background session title
// summarization by default: turn 1 replaces the 15-rune placeholder with a
// model-generated noun phrase, turn 2 does not re-evaluate, turn 3 passes
// <current_title> and records replaced titles in previous_titles searchable via
// /api/activity/search, a dedicated title_summary_model routes summaries to its
// own channel, and turning the owner switch off stops background calls.
func TestTitleSummaryDefaultEnabledAndLifecycle(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			s := startServerWithTitles(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"))
			var st modelSettingsBody
			s.call(http.MethodGet, "/api/model/settings", nil, http.StatusOK, &st)
			if !st.TitleSummaryEnabled || st.TitleSummaryModel != "" {
				t.Fatalf("default model settings = %+v, want enabled=true model=''", st)
			}

			chatUp := fakeoai.New(t)
			preset, _ := s.configureModelAndPreset(chatUp, "chat")

			// Hold the first reply open while the summary updates the title.
			sumUp := fakeoai.New(t, fakeoai.Text("缓存穿透排查"))
			_, sumModelID := s.configureModelAndPreset(sumUp, "summary")
			s.call(http.MethodPut, "/api/model/settings", map[string]any{"title_summary_model": sumModelID}, http.StatusOK, nil)
			gate := fakeoai.NewGate()
			defer gate.Release()
			chatUp.Enqueue(held(gate, "先检查缓存过期", "与空值策略"))
			adm := s.newTree(preset, "帮我排查一下服务高并发下的缓存穿透问题应该怎么定位和修复")
			stream := s.follow(adm, "")
			reached(t, gate)
			eventually(t, "turn 1 title summarized while reply is open", func() bool {
				b := s.activity()[adm.Branch]
				return b.Running && b.Title == "缓存穿透排查"
			})
			gate.Release()
			stream.requireSuccess(t)
			if got := len(sumUp.ChatRequests()); got != 1 {
				t.Fatalf("dedicated summary upstream requests = %d, want 1", got)
			}
			s.call(http.MethodPut, "/api/model/settings", map[string]any{"title_summary_model": ""}, http.StatusOK, nil)

			// Turn 2: no background title summary on turn 2.
			chatUp.Enqueue(fakeoai.Text("可以再配合布隆过滤器拦截不存在的键"))
			s.follow(s.send(adm.Branch, preset, "那布隆过滤器需要怎么设计"), "").requireSuccess(t)
			if got := len(chatUp.ChatRequests()); got != 2 {
				t.Fatalf("requests after turn 2 = %d, want 2 (no summary on turn 2)", got)
			}

			// Turn 3: topic shifts -> progressive re-evaluation receives <current_title>
			// and records the replaced title in previous_titles for search.
			chatUp.Enqueue(fakeoai.Text("先用 EXPLAIN 分析慢查询并建联合索引"), fakeoai.Text("数据库索引优化"))
			s.follow(s.send(adm.Branch, preset, "顺便问下数据库慢查询怎么建联合索引"), "").requireSuccess(t)
			eventually(t, "turn 3 title updated", func() bool {
				b := s.activity()[adm.Branch]
				return b.Title == "数据库索引优化" && slices.Contains(b.PreviousTitles, "缓存穿透排查")
			})
			reqs := chatUp.ChatRequests()
			if len(reqs) != 4 {
				t.Fatalf("requests after turn 3 = %d, want 4", len(reqs))
			}
			if body := string(reqs[3].Body); !strings.Contains(body, "<current_title>缓存穿透排查</current_title>") {
				t.Fatalf("turn 3 summary request missing current_title: %s", body)
			}
			hits := s.searchActivity("缓存穿透")
			found := false
			for _, h := range hits {
				if h.Branch == adm.Branch && h.Title == "数据库索引优化" && slices.Contains(h.PreviousTitles, "缓存穿透排查") {
					found = true
				}
			}
			if !found {
				t.Fatalf("search by former title returned %+v, want branch %s", hits, adm.Branch)
			}

			var updated modelSettingsBody
			// Disabling title_summary_enabled prevents further background summary calls.
			s.call(http.MethodPut, "/api/model/settings", map[string]any{"title_summary_enabled": false, "title_summary_model": sumModelID}, http.StatusOK, &updated)
			if updated.TitleSummaryEnabled {
				t.Fatalf("expected title_summary_enabled=false, got %+v", updated)
			}
			chatUp.Enqueue(fakeoai.Text("已收到关闭后的消息"))
			adm3 := s.newTree(preset, "关闭自动总结后的第一条消息内容很长用来验证占位标题")
			s.follow(adm3, "").requireSuccess(t)
			if got := len(sumUp.ChatRequests()); got != 1 {
				t.Fatalf("summary upstream called while disabled: %d requests", got)
			}
			if got := s.activity()[adm3.Branch].Title; got != "关闭自动总结后的第一条消息内容..." {
				t.Fatalf("disabled placeholder title = %q", got)
			}
		})
	}

	t.Run("desktop_default_enabled", func(t *testing.T) {
		d := startDesktopWithTitles(t, filepath.Join(t.TempDir(), "state"))
		var st modelSettingsBody
		d.call(http.MethodGet, "/api/model/settings", nil, http.StatusOK, &st)
		if !st.TitleSummaryEnabled {
			t.Fatalf("desktop default title_summary_enabled = false, want true")
		}
		up := fakeoai.New(t, fakeoai.Text("桌面端日志排查"), fakeoai.Text("桌面端日志排查"))
		preset, _ := d.configureModelAndPreset(up, "desk")
		adm := d.newTree(preset, "帮我看一下桌面应用启动时的日志报错信息")
		d.checkCompleted(adm, d.follow(adm, "").toEnd(t), "桌面端日志排查")
		eventually(t, "desktop title summarized", func() bool {
			return d.activity()[adm.Branch].Title == "桌面端日志排查"
		})
	})
}

// SetSessionTitle updates the title with TitleTool precedence (auto does not
// overwrite it), manual PATCH overrides it with TitleUser (subsequent tool
// calls report updated=false), and delegated subagents do not see the tool.
func TestSetSessionTitleToolPrecedenceAndSubagentExclusion(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			s := startServerWithTitles(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"))
			parentUp := fakeoai.New(t)
			childUp := fakeoai.New(t)
			parentPreset := s.configureAgentFor(parentUp, "parent", "agent")
			childPreset := s.configureAgentFor(childUp, "child", "agent")

			// Turn 1: the main agent replaces an already generated title.
			sumUp := fakeoai.New(t, fakeoai.Text("自动生成标题"))
			_, sumModelID := s.configureModelAndPreset(sumUp, "summary")
			s.call(http.MethodPut, "/api/model/settings", map[string]any{"title_summary_model": sumModelID}, http.StatusOK, nil)
			gate := fakeoai.NewGate()
			defer gate.Release()
			parentUp.Enqueue(
				fakeoai.Reply{Hold: gate, HoldBefore: 1, ToolCalls: []fakeoai.ToolCall{{
					ID: "rename-1", Name: "SetSessionTitle", Arguments: jsonArgs(map[string]any{"title": "工具改定标题"}),
				}}},
				fakeoai.Text("已经帮你改名"),
			)
			adm := s.newTree(parentPreset, "把这个会话改名叫工具改定标题")
			stream := s.follow(adm, "")
			eventually(t, "initial title generated", func() bool {
				return s.activity()[adm.Branch].Title == "自动生成标题"
			})
			gate.Release()
			s.checkCompleted(adm, stream.toEnd(t), "已经帮你改名")
			if got := s.activity()[adm.Branch].Title; got != "工具改定标题" {
				t.Fatalf("title after SetSessionTitle = %q, want 工具改定标题", got)
			}
			if got := len(parentUp.ChatRequests()); got != 2 {
				t.Fatalf("foreground requests after tool rename = %d, want 2", got)
			}

			// User manual rename wins over tool and records former title.
			s.call(http.MethodPatch, "/api/branches/"+adm.Branch, map[string]any{"title": "手动改定标题"}, http.StatusNoContent, nil)
			if b := s.activity()[adm.Branch]; b.Title != "手动改定标题" || !slices.Contains(b.PreviousTitles, "工具改定标题") {
				t.Fatalf("after manual PATCH = %+v", b)
			}

			// Turn 2: SetSessionTitle cannot overwrite a user-assigned title.
			parentUp.Enqueue(
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
					ID: "rename-2", Name: "SetSessionTitle", Arguments: jsonArgs(map[string]any{"title": "覆盖尝试"}),
				}}},
				fakeoai.Text("尊重手动标题"),
			)
			s.follow(s.send(adm.Branch, parentPreset, "再试试改标题"), "").requireSuccess(t)
			if got := s.activity()[adm.Branch].Title; got != "手动改定标题" {
				t.Fatalf("user title overwritten: %q", got)
			}
			lastReq := string(parentUp.ChatRequests()[len(parentUp.ChatRequests())-1].Body)
			if !strings.Contains(lastReq, `\"updated\":false`) && !strings.Contains(lastReq, `"updated":false`) {
				t.Fatalf("tool result did not report updated=false: %s", lastReq)
			}

			// Subagent delegation: parent sees SetSessionTitle, child does not.
			childUp.Enqueue(fakeoai.Text("subagent ok"))
			parentUp.Enqueue(
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
					ID: "sub-1", Name: "Agent", Arguments: jsonArgs(map[string]any{
						"description": "Check tools", "prompt": "Say ok", "agent_id": childPreset,
					}),
				}}},
				fakeoai.Text("delegation done"),
			)
			s.follow(s.send(adm.Branch, parentPreset, "派一个子代理检查一下"), "").requireSuccess(t)
			eventually(t, "subagent called", func() bool { return len(childUp.ChatRequests()) == 1 })

			toolNames := func(raw []byte) []string {
				var req struct {
					Tools []struct {
						Function struct {
							Name string `json:"name"`
						} `json:"function"`
					} `json:"tools"`
				}
				if err := json.Unmarshal(raw, &req); err != nil {
					t.Fatal(err)
				}
				out := make([]string, 0, len(req.Tools))
				for _, tl := range req.Tools {
					out = append(out, tl.Function.Name)
				}
				return out
			}
			if !slices.Contains(toolNames(parentUp.ChatRequests()[0].Body), "SetSessionTitle") {
				t.Fatalf("parent tools missing SetSessionTitle: %v", toolNames(parentUp.ChatRequests()[0].Body))
			}
			if slices.Contains(toolNames(childUp.ChatRequests()[0].Body), "SetSessionTitle") {
				t.Fatalf("subagent unexpectedly received SetSessionTitle: %v", toolNames(childUp.ChatRequests()[0].Body))
			}
		})
	}
}

// A forked branch that grows to 3 turns splits into its own independent sidebar
// line and gets its own model-summarized line title; a subsequent update records
// its former line title for search.
func TestForkedIndependentLineTitleSummary(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			s := startServerWithTitles(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"))
			chatUp := fakeoai.New(t)
			sumUp := fakeoai.New(t)
			preset, _ := s.configureModelAndPreset(chatUp, "chat")
			_, sumModelID := s.configureModelAndPreset(sumUp, "sum")
			s.call(http.MethodPut, "/api/model/settings", map[string]any{"title_summary_model": sumModelID}, http.StatusOK, nil)

			// Grow primary branch to 4 turns (3 turns past forkAnchor) so it is the
			// first long line past the fork point and anchors line "0".
			chatUp.Enqueue(fakeoai.Text("主线回复一"))
			sumUp.Enqueue(fakeoai.Text("主线性能分析"))
			mainAdm := s.newTree(preset, "先分析一下主线的服务端内存占用问题")
			s.follow(mainAdm, "").requireSuccess(t)
			eventually(t, "primary turn 1 title", func() bool {
				return s.activity()[mainAdm.Branch].Title == "主线性能分析"
			})
			hist := s.history(mainAdm.Branch)
			forkAnchor := hist[len(hist)-1].Body.ID

			chatUp.Enqueue(fakeoai.Text("主线回复二"))
			s.follow(s.send(mainAdm.Branch, preset, "继续看堆快照分配热点"), "").requireSuccess(t)
			chatUp.Enqueue(fakeoai.Text("主线回复三"))
			sumUp.Enqueue(fakeoai.Text("主线性能分析"))
			s.follow(s.send(mainAdm.Branch, preset, "确认对象池复用效果"), "").requireSuccess(t)
			eventually(t, "primary turn 3 summary ran", func() bool { return len(sumUp.ChatRequests()) == 2 })
			chatUp.Enqueue(fakeoai.Text("主线回复四"))
			s.follow(s.send(mainAdm.Branch, preset, "再检查一下长连接缓冲区的复用率"), "").requireSuccess(t)

			// Fork after turn 1 and drive 3 turns on the fork to form an independent line.
			var forkAdm admission
			chatUp.Enqueue(fakeoai.Text("分叉回复一"))
			s.call(http.MethodPost, "/api/trees/"+mainAdm.Tree+"/fork", map[string]any{
				"from": forkAnchor, "key": key(),
				"message": map[string]any{"content": "分叉话题：讨论移动端离线缓存同步方案"},
				"agent":   map[string]any{"preset_id": preset},
			}, http.StatusAccepted, &forkAdm)
			s.follow(forkAdm, "").requireSuccess(t)

			// Fork Turn 2 is still a short non-primary fork under line "0":
			// must NOT trigger an automatic summary request.
			chatUp.Enqueue(fakeoai.Text("分叉回复二"))
			s.follow(s.send(forkAdm.Branch, preset, "冲突合并用版本号还是时间戳"), "").requireSuccess(t)
			if got := len(sumUp.ChatRequests()); got != 2 {
				t.Fatalf("short fork turn 2 unexpectedly triggered summary: %d requests, want 2", got)
			}

			chatUp.Enqueue(fakeoai.Text("分叉回复三"))
			sumUp.Enqueue(fakeoai.Text("离线缓存同步方案"))
			s.follow(s.send(forkAdm.Branch, preset, "离线队列断网重连怎么退避"), "").requireSuccess(t)

			eventually(t, "forked independent line title summarized", func() bool {
				return s.activity()[forkAdm.Branch].Title == "离线缓存同步方案"
			})
			// Confirm the forked line summary prompt saw only the fork segment.
			lastSum := string(sumUp.ChatRequests()[len(sumUp.ChatRequests())-1].Body)
			if !strings.Contains(lastSum, "离线队列断网重连") || strings.Contains(lastSum, "主线的服务端内存占用") {
				t.Fatalf("forked line summary prompt did not scope to fork segment: %s", lastSum)
			}

			// Manual rename of the forked line back to the parent's inherited title
			// still succeeds and updates the forked line title.
			s.call(http.MethodPatch, "/api/branches/"+forkAdm.Branch, map[string]any{"title": "主线性能分析"}, http.StatusNoContent, nil)
			if b := s.activity()[forkAdm.Branch]; b.Title != "主线性能分析" || !slices.Contains(b.PreviousTitles, "离线缓存同步方案") {
				t.Fatalf("forked line renamed to inherited parent title = %+v", b)
			}

			// Manual rename of the forked line records its previous line title for search.
			s.call(http.MethodPatch, "/api/branches/"+forkAdm.Branch, map[string]any{"title": "移动端同步定稿"}, http.StatusNoContent, nil)
			if b := s.activity()[forkAdm.Branch]; b.Title != "移动端同步定稿" || !slices.Contains(b.PreviousTitles, "离线缓存同步方案") {
				t.Fatalf("forked line after rename = %+v", b)
			}
			hits := s.searchActivity("离线缓存同步")
			found := false
			for _, h := range hits {
				if h.Branch == forkAdm.Branch && h.Title == "移动端同步定稿" {
					found = true
				}
			}
			if !found {
				t.Fatalf("search by forked line former title returned %+v, want %s", hits, forkAdm.Branch)
			}
		})
	}
}
