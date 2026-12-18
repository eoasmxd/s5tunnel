//go:build windows

package main

import (
	"syscall"

	"github.com/eoasmxd/s5tunnel/tunnel"
)

const primaryLangChinese = 0x04

type uiText struct {
	errTitle       string
	errGetExePath  string
	errChdir       string
	alreadyRunning string
	errLoadConfig  string
	errListen      string
	errSetSysProxy string
	errSwitchProxy   string
	errInitTray      string
	errStartForward  string
	errStartForwards string
	modeGlobal       string
	modePAC          string
	modeDisabled     string
	menuGlobal       string
	menuPAC          string
	menuDisabled     string
	menuServers      string
	menuForwards     string
	menuQuit         string
	tipFormat      string

	serverDisabled   string
	serverChecking   string
	serverOnline     string
	serverErrAuth    string
	serverErrCert    string
	serverErrTLS     string
	serverErrTimeout string
	serverErrOffline string
}

var zhUIText = uiText{
	errTitle:         "S5Tunnel 错误",
	errGetExePath:    "获取程序路径失败: %v",
	errChdir:         "切换工作目录失败: %v",
	alreadyRunning:   "当前目录下已有一个 S5Tunnel 实例正在运行，请查看系统托盘。",
	errLoadConfig:    "读取配置文件 %s 失败: %v",
	errListen:        "本地端口监听失败 %s: %v",
	errSetSysProxy:   "设置系统代理失败: %v",
	errSwitchProxy:   "切换系统代理失败: %v",
	errInitTray:      "初始化系统托盘失败: %v",
	errStartForward:  "启动端口转发 [%s] (%s) 失败: %v",
	errStartForwards: "以下端口转发启动失败:\n%s",
	modeGlobal:       "全局",
	modePAC:          "PAC",
	modeDisabled:     "已禁用",
	menuGlobal:       "全局模式",
	menuPAC:          "PAC 模式",
	menuDisabled:     "禁用",
	menuServers:      "服务器 (%d/%d)",
	menuForwards:     "端口转发 (%d/%d)",
	menuQuit:         "退出",
	tipFormat:        "S5Tunnel %s (%s)\n本地: %s",
	serverDisabled:   "已停用",
	serverChecking:   "检测中",
	serverOnline:     "在线",
	serverErrAuth:    "认证失败",
	serverErrCert:    "证书错误",
	serverErrTLS:     "TLS错误",
	serverErrTimeout: "超时",
	serverErrOffline: "离线",
}

var enUIText = uiText{
	errTitle:         "S5Tunnel Error",
	errGetExePath:    "Failed to get executable path: %v",
	errChdir:         "Failed to change working directory: %v",
	alreadyRunning:   "An S5Tunnel instance is already running in this directory. Please check the system tray.",
	errLoadConfig:    "Failed to load config %s: %v",
	errListen:        "Failed to listen on %s: %v",
	errSetSysProxy:   "Failed to set system proxy: %v",
	errSwitchProxy:   "Failed to switch system proxy: %v",
	errInitTray:      "Failed to initialize system tray: %v",
	errStartForward:  "Failed to start port forward [%s] (%s): %v",
	errStartForwards: "Failed to start port forwards:\n%s",
	modeGlobal:       "Global",
	modePAC:          "PAC",
	modeDisabled:     "Disabled",
	menuGlobal:       "Global Mode",
	menuPAC:          "PAC Mode",
	menuDisabled:     "Disabled",
	menuServers:      "Servers (%d/%d)",
	menuForwards:     "Port Forwards (%d/%d)",
	menuQuit:         "Quit",
	tipFormat:        "S5Tunnel %s (%s)\nLocal: %s",
	serverDisabled:   "Disabled",
	serverChecking:   "Checking",
	serverOnline:     "OK",
	serverErrAuth:    "Auth",
	serverErrCert:    "Cert",
	serverErrTLS:     "TLS",
	serverErrTimeout: "Timeout",
	serverErrOffline: "Offline",
}

var ui = detectUIText()

func detectUIText() uiText {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetUserDefaultUILanguage")
	langID, _, _ := proc.Call()
	if uint16(langID)&0x3FF == primaryLangChinese {
		return zhUIText
	}
	return enUIText
}

func (t uiText) serverStatusText(status tunnel.ServerStatus) string {
	if status.Disabled {
		return t.serverDisabled
	}
	if !status.Probed {
		return t.serverChecking
	}
	if status.Alive {
		return t.serverOnline
	}
	switch tunnel.ClassifyTunnelError(status.LastErr) {
	case tunnel.TunnelErrAuth:
		return t.serverErrAuth
	case tunnel.TunnelErrCert:
		return t.serverErrCert
	case tunnel.TunnelErrTLSHandshake:
		return t.serverErrTLS
	case tunnel.TunnelErrTimeout:
		return t.serverErrTimeout
	default:
		return t.serverErrOffline
	}
}

