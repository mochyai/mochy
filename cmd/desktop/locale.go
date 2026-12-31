//go:build darwin || linux || windows

package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/store"
)

type desktopLocale string

const (
	localeZhCN desktopLocale = "zh-CN"
	localeEn   desktopLocale = "en"
)

func parseStoredLocale(raw string) (desktopLocale, bool) {
	switch strings.TrimSpace(raw) {
	case string(localeZhCN):
		return localeZhCN, true
	case string(localeEn):
		return localeEn, true
	default:
		return "", false
	}
}

func normalizeLocalePref(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "system" {
		return "system", true
	}
	if loc, ok := parseStoredLocale(s); ok {
		return string(loc), true
	}
	return "", false
}

// parseLocaleTag maps a BCP 47 or POSIX locale tag (such as "zh-Hans-CN",
// "zh_CN.UTF-8", "en-US", or "fr_FR.UTF-8") to localeZhCN or localeEn.
// Neutral POSIX defaults ("C", "C.UTF-8", "POSIX") return false so callers can
// fall through to the OS GUI language preference.
func parseLocaleTag(raw string) (desktopLocale, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	if lower == "" || lower == "c" || lower == "posix" || lower == "system" {
		return "", false
	}
	primary := lower
	if i := strings.IndexAny(primary, "-_"); i >= 0 {
		primary = primary[:i]
	}
	if len(primary) < 2 || len(primary) > 3 {
		return "", false
	}
	for _, r := range primary {
		if r < 'a' || r > 'z' || !unicode.IsLetter(r) {
			return "", false
		}
	}
	if primary == "zh" {
		return localeZhCN, true
	}
	return localeEn, true
}

// resolveDesktopLocale resolves the active desktop UI locale from persisted
// shell preference, POSIX locale environment variables, and the OS UI language.
func resolveDesktopLocale(savedPref string, getenv func(string) string, osLang func() string) desktopLocale {
	if loc, ok := parseStoredLocale(savedPref); ok {
		return loc
	}
	if getenv != nil {
		for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANGUAGE", "LANG"} {
			val := strings.TrimSpace(getenv(key))
			if val == "" {
				continue
			}
			for _, part := range strings.Split(val, ":") {
				if loc, ok := parseLocaleTag(part); ok {
					return loc
				}
			}
		}
	}
	if osLang != nil {
		if loc, ok := parseLocaleTag(osLang()); ok {
			return loc
		}
	}
	return localeEn
}

type desktopCopy struct {
	Lang                 string
	WindowTitleLocal     string
	AboutMochy           string
	Services             string
	HideMochy            string
	HideOthers           string
	ShowAll              string
	MenuFile             string
	CloseWindow          string
	MenuEdit             string
	Undo                 string
	Redo                 string
	Cut                  string
	Copy                 string
	Paste                string
	PasteMatchStyle      string
	Delete               string
	SelectAll            string
	Speech               string
	StartSpeaking        string
	StopSpeaking         string
	MenuView             string
	ReloadPage           string
	ForceReloadPage      string
	ToggleDevTools       string
	ActualSize           string
	ZoomIn               string
	ZoomOut              string
	ToggleFullScreen     string
	MenuWindow           string
	Minimize             string
	Zoom                 string
	BringAllToFront      string
	MenuHelp             string
	OpenMochy            string
	NewWindow            string
	ReloadMochy          string
	OpenInBrowser        string
	ShowLog              string
	QuitMochy            string
	Quit                 string
	Cancel               string
	Continue             string
	ModeOnline           string
	ModeOnlineHost       string
	EditServerMenu       string
	ModeStandalone       string
	EnableExecutor       string
	ExecPaused           string
	ExecConnected        string
	ExecCLIActive        string
	ExecReconnecting     string
	ExecConnecting       string
	ExecDisconnected     string
	ExecRePair           string
	ExecConnect          string
	FailStoppedTitle     string
	FailStartTitle       string
	ReasonNotResp        string
	ReasonLocked         string
	QuitConfirmTitle     string
	QuitConfirmOne       string
	QuitConfirmMany      string
	QuitConfirmUnknown   string
	SwitchModeTitle      string
	SwitchAction         string
	SwitchModeOne        string
	SwitchModeMany       string
	SwitchModeUnknown    string
	ChangeSrvTitle       string
	ChangeSrvOne         string
	ChangeSrvMany        string
	ChangeSrvUnknown     string
	PauseExecTitle       string
	PauseExecAction      string
	PauseExecOne         string
	PauseExecMany        string
	PauseExecUnknown     string
	RePairExecTitle      string
	RePairExecAction     string
	RePairExecOne        string
	RePairExecMany       string
	RePairExecUnknown    string
	AuthDoneTitle        string
	AuthDoneBody         string
	AuthCompleting       string
	CardServerLabel      string
	CardServerHint       string
	CardReopenBrowser    string
	CardInWindowAuth     string
	CardSwitchLocal      string
	CardRestoreDefault   string
	CardSetupHeading     string
	CardSetupSubtitle    string
	CardSetupPrimary     string
	CardEditHeading      string
	CardEditPrimary      string
	CardErrorHeading     string
	CardErrorSubtitle    string
	CardErrorPrimary     string
	CardAuthHeading      string
	CardAuthSubtitle     string
	CardStartAuth        string
	CardOpeningBrowser   string
	CardChangeServerLink string
	CardBack             string
}

var copyZhCN = desktopCopy{
	Lang:                 "zh-CN",
	WindowTitleLocal:     "Mochy · 本地独立",
	AboutMochy:           "关于 Mochy",
	Services:             "服务",
	HideMochy:            "隐藏 Mochy",
	HideOthers:           "隐藏其他",
	ShowAll:              "全部显示",
	MenuFile:             "文件",
	CloseWindow:          "关闭窗口",
	MenuEdit:             "编辑",
	Undo:                 "撤销",
	Redo:                 "重做",
	Cut:                  "剪切",
	Copy:                 "拷贝",
	Paste:                "粘贴",
	PasteMatchStyle:      "粘贴并匹配样式",
	Delete:               "删除",
	SelectAll:            "全选",
	Speech:               "语音",
	StartSpeaking:        "开始朗读",
	StopSpeaking:         "停止朗读",
	MenuView:             "视图",
	ReloadPage:           "重新加载页面",
	ForceReloadPage:      "强制重新加载",
	ToggleDevTools:       "切换开发者工具",
	ActualSize:           "实际大小",
	ZoomIn:               "放大",
	ZoomOut:              "缩小",
	ToggleFullScreen:     "切换全屏",
	MenuWindow:           "窗口",
	Minimize:             "最小化",
	Zoom:                 "缩放",
	BringAllToFront:      "前置全部窗口",
	MenuHelp:             "帮助",
	OpenMochy:            "打开 Mochy",
	NewWindow:            "新建窗口",
	ReloadMochy:          "重新加载 Mochy",
	OpenInBrowser:        "在浏览器中打开",
	ShowLog:              "查看日志",
	QuitMochy:            "退出 Mochy",
	Quit:                 "退出",
	Cancel:               "取消",
	Continue:             "继续",
	ModeOnline:           "在线模式",
	ModeOnlineHost:       "在线模式 (%s)",
	EditServerMenu:       "修改服务端地址…",
	ModeStandalone:       "本地独立模式",
	EnableExecutor:       "启用本机执行器",
	ExecPaused:           "本机执行器（已暂停）",
	ExecConnected:        "本机执行器（已连接）",
	ExecCLIActive:        "本机执行器（终端运行中）",
	ExecReconnecting:     "本机执行器（重连中…）",
	ExecConnecting:       "本机执行器（连接中…）",
	ExecDisconnected:     "本机执行器（已断开）",
	ExecRePair:           "重新配对本机…",
	ExecConnect:          "连接本机执行器…",
	FailStoppedTitle:     "Mochy 已停止",
	FailStartTitle:       "Mochy 无法启动",
	ReasonNotResp:        "Mochy 未响应（状态目录 %s）",
	ReasonLocked:         "已有另一个实例正在使用 %s",
	QuitConfirmTitle:     "退出 Mochy？",
	QuitConfirmOne:       "当前有 1 个任务正在运行，退出将中断该任务。",
	QuitConfirmMany:      "当前有 %d 个任务正在运行，退出将中断这些任务。",
	QuitConfirmUnknown:   "可能仍有任务正在运行，退出将中断这些任务。",
	SwitchModeTitle:      "切换运行模式？",
	SwitchAction:         "切换",
	SwitchModeOne:        "当前有 1 个任务正在运行，切换模式将中断该任务。",
	SwitchModeMany:       "当前有 %d 个任务正在运行，切换模式将中断这些任务。",
	SwitchModeUnknown:    "可能仍有任务正在运行，切换模式将中断这些任务。",
	ChangeSrvTitle:       "更换服务端？",
	ChangeSrvOne:         "当前有 1 个任务正在运行，更换服务端将中断该任务。",
	ChangeSrvMany:        "当前有 %d 个任务正在运行，更换服务端将中断这些任务。",
	ChangeSrvUnknown:     "可能仍有任务正在运行，更换服务端将中断这些任务。",
	PauseExecTitle:       "暂停本机执行器？",
	PauseExecAction:      "暂停",
	PauseExecOne:         "当前有 1 个任务正在运行，暂停本机执行器将中断该任务。",
	PauseExecMany:        "当前有 %d 个任务正在运行，暂停本机执行器将中断这些任务。",
	PauseExecUnknown:     "可能仍有任务正在运行，暂停本机执行器将中断这些任务。",
	RePairExecTitle:      "重新配对本机执行器？",
	RePairExecAction:     "重新配对",
	RePairExecOne:        "当前有 1 个任务正在运行，重新配对将中断该任务。",
	RePairExecMany:       "当前有 %d 个任务正在运行，重新配对将中断这些任务。",
	RePairExecUnknown:    "可能仍有任务正在运行，重新配对将中断这些任务。",
	AuthDoneTitle:        "已登录 Mochy",
	AuthDoneBody:         "已登录 Mochy，正在返回桌面客户端，可关闭此标签页。",
	AuthCompleting:       "正在完成登录…",
	CardServerLabel:      "服务端地址",
	CardServerHint:       "请输入服务端地址",
	CardReopenBrowser:    "重新打开浏览器",
	CardInWindowAuth:     "改用窗口内登录",
	CardSwitchLocal:      "切换到本地独立模式",
	CardRestoreDefault:   "恢复默认地址",
	CardSetupHeading:     "连接到 Mochy 服务端",
	CardSetupSubtitle:    "输入你的 Mochy 服务端地址进入在线模式，或使用本地独立模式。",
	CardSetupPrimary:     "连接",
	CardEditHeading:      "修改服务端地址",
	CardEditPrimary:      "保存并连接",
	CardErrorHeading:     "无法连接到服务端",
	CardErrorSubtitle:    "请检查网络或服务端地址后重试，也可以先切换到本地独立模式。",
	CardErrorPrimary:     "重试连接",
	CardAuthHeading:      "在浏览器中完成登录",
	CardAuthSubtitle:     "已在系统默认浏览器打开登录页，支持 Touch ID 指纹与通行密钥；登录完成后将自动回到 Mochy。",
	CardStartAuth:        "使用浏览器登录",
	CardOpeningBrowser:   "正在打开浏览器…",
	CardChangeServerLink: "修改服务端地址…",
	CardBack:             "返回",
}

var copyEn = desktopCopy{
	Lang:                 "en",
	WindowTitleLocal:     "Mochy · Standalone",
	AboutMochy:           "About Mochy",
	Services:             "Services",
	HideMochy:            "Hide Mochy",
	HideOthers:           "Hide Others",
	ShowAll:              "Show All",
	MenuFile:             "File",
	CloseWindow:          "Close Window",
	MenuEdit:             "Edit",
	Undo:                 "Undo",
	Redo:                 "Redo",
	Cut:                  "Cut",
	Copy:                 "Copy",
	Paste:                "Paste",
	PasteMatchStyle:      "Paste and Match Style",
	Delete:               "Delete",
	SelectAll:            "Select All",
	Speech:               "Speech",
	StartSpeaking:        "Start Speaking",
	StopSpeaking:         "Stop Speaking",
	MenuView:             "View",
	ReloadPage:           "Reload",
	ForceReloadPage:      "Force Reload",
	ToggleDevTools:       "Toggle Developer Tools",
	ActualSize:           "Actual Size",
	ZoomIn:               "Zoom In",
	ZoomOut:              "Zoom Out",
	ToggleFullScreen:     "Toggle Full Screen",
	MenuWindow:           "Window",
	Minimize:             "Minimize",
	Zoom:                 "Zoom",
	BringAllToFront:      "Bring All to Front",
	MenuHelp:             "Help",
	OpenMochy:            "Open Mochy",
	NewWindow:            "New Window",
	ReloadMochy:          "Reload Mochy",
	OpenInBrowser:        "Open in Browser",
	ShowLog:              "Show Log",
	QuitMochy:            "Quit Mochy",
	Quit:                 "Quit",
	Cancel:               "Cancel",
	Continue:             "Continue",
	ModeOnline:           "Online Mode",
	ModeOnlineHost:       "Online Mode (%s)",
	EditServerMenu:       "Change Server URL…",
	ModeStandalone:       "Standalone Mode",
	EnableExecutor:       "Enable Local Executor",
	ExecPaused:           "Local Executor (Paused)",
	ExecConnected:        "Local Executor (Connected)",
	ExecCLIActive:        "Local Executor (CLI Active)",
	ExecReconnecting:     "Local Executor (Reconnecting…)",
	ExecConnecting:       "Local Executor (Connecting…)",
	ExecDisconnected:     "Local Executor (Disconnected)",
	ExecRePair:           "Re-pair This Computer…",
	ExecConnect:          "Connect Local Executor…",
	FailStoppedTitle:     "Mochy stopped",
	FailStartTitle:       "Mochy could not start",
	ReasonNotResp:        "Mochy is not responding (state directory %s)",
	ReasonLocked:         "another instance is already running on %s",
	QuitConfirmTitle:     "Quit Mochy?",
	QuitConfirmOne:       "1 task is running. Quitting interrupts it.",
	QuitConfirmMany:      "%d tasks are running. Quitting interrupts them.",
	QuitConfirmUnknown:   "Tasks may still be running. Quitting interrupts them.",
	SwitchModeTitle:      "Switch mode?",
	SwitchAction:         "Switch",
	SwitchModeOne:        "1 task is running. Switching mode interrupts it.",
	SwitchModeMany:       "%d tasks are running. Switching mode interrupts them.",
	SwitchModeUnknown:    "Tasks may still be running. Switching mode interrupts them.",
	ChangeSrvTitle:       "Change server?",
	ChangeSrvOne:         "1 task is running. Changing server interrupts it.",
	ChangeSrvMany:        "%d tasks are running. Changing server interrupts them.",
	ChangeSrvUnknown:     "Tasks may still be running. Changing server interrupts them.",
	PauseExecTitle:       "Pause local executor?",
	PauseExecAction:      "Pause",
	PauseExecOne:         "1 task is running. Pausing the local executor interrupts it.",
	PauseExecMany:        "%d tasks are running. Pausing the local executor interrupts them.",
	PauseExecUnknown:     "Tasks may still be running. Pausing the local executor interrupts them.",
	RePairExecTitle:      "Re-pair local executor?",
	RePairExecAction:     "Re-pair",
	RePairExecOne:        "1 task is running. Re-pairing the local executor interrupts it.",
	RePairExecMany:       "%d tasks are running. Re-pairing the local executor interrupts them.",
	RePairExecUnknown:    "Tasks may still be running. Re-pairing the local executor interrupts them.",
	AuthDoneTitle:        "Signed in to Mochy",
	AuthDoneBody:         "Signed in to Mochy. Returning to the desktop app—you may close this tab.",
	AuthCompleting:       "Completing sign-in…",
	CardServerLabel:      "Server URL",
	CardServerHint:       "Please enter a server URL",
	CardReopenBrowser:    "Reopen Browser",
	CardInWindowAuth:     "Sign In Within Window",
	CardSwitchLocal:      "Switch to Standalone Mode",
	CardRestoreDefault:   "Restore Default URL",
	CardSetupHeading:     "Connect to Mochy Server",
	CardSetupSubtitle:    "Enter your Mochy server URL for online mode, or use local standalone mode.",
	CardSetupPrimary:     "Connect",
	CardEditHeading:      "Change Server URL",
	CardEditPrimary:      "Save & Connect",
	CardErrorHeading:     "Unable to Connect to Server",
	CardErrorSubtitle:    "Check your network or server URL and try again, or switch to standalone mode.",
	CardErrorPrimary:     "Retry Connection",
	CardAuthHeading:      "Complete Sign-In in Browser",
	CardAuthSubtitle:     "Opened the sign-in page in your default browser (Touch ID and passkeys supported). You will return to Mochy automatically once signed in.",
	CardStartAuth:        "Continue in Browser",
	CardOpeningBrowser:   "Opening browser…",
	CardChangeServerLink: "Change server URL…",
	CardBack:             "Back",
}

func copyForLocale(loc desktopLocale) desktopCopy {
	if loc == localeZhCN {
		return copyZhCN
	}
	return copyEn
}

func dialogReason(loc desktopLocale, cfg config, err error) string {
	cp := copyForLocale(loc)
	switch {
	case errors.Is(err, app.ErrNotResponding):
		return fmt.Sprintf(cp.ReasonNotResp, cfg.StateDir)
	case errors.Is(err, store.ErrLocked):
		return fmt.Sprintf(cp.ReasonLocked, cfg.StateDir)
	default:
		return err.Error()
	}
}
