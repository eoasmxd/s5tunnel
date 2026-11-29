//go:build windows

package main

import (
	"syscall"

	"github.com/eoasmxd/s5tunnel/tunnel"
)

const primaryLangChinese = 0x04

type uiText struct {
	errTitle       string
	balloonTitle   string
	errGetExePath  string
	errChdir       string
	alreadyRunning string
	errLoadConfig  string
	errListen      string
	errSetSysProxy string
	errSwitchProxy string
	errInitTray    string
	statusChecking string
	modeGlobal     string
	modePAC        string
	modeDisabled   string
	menuGlobal     string
	menuPAC        string
	menuDisabled   string
	menuQuit       string
	tipFormat      string

	statusOK        string
	errAuthShort    string
	errAuthDetail   string
	errCertShort    string
	errCertDetail   string
	errTLSShort     string
	errTLSDetail    string
	errTimeoutShort string
	errTimeoutDet   string
	errConnectShort string
	errConnectDet   string
}

var zhUIText = uiText{
	errTitle:        "S5Tunnel 错误",
	balloonTitle:    "S5Tunnel 连接异常",
	errGetExePath:   "获取程序路径失败: %v",
	errChdir:        "切换工作目录失败: %v",
	alreadyRunning:  "当前目录下已有一个 S5Tunnel 实例正在运行，请查看系统托盘。",
	errLoadConfig:   "读取配置文件 %s 失败: %v",
	errListen:       "本地端口监听失败 %s: %v",
	errSetSysProxy:  "设置系统代理失败: %v",
	errSwitchProxy:  "切换系统代理失败: %v",
	errInitTray:     "初始化系统托盘失败: %v",
	statusChecking:  "检测中...",
	modeGlobal:      "全局",
	modePAC:         "PAC",
	modeDisabled:    "已禁用",
	menuGlobal:      "全局模式",
	menuPAC:         "PAC 模式",
	menuDisabled:    "禁用",
	menuQuit:        "退出",
	tipFormat:       "S5Tunnel %s (%s)\n本地: %s\n服务端: %s\n状态: %s",
	statusOK:        "正常",
	errAuthShort:    "认证失败 (Token 错误)",
	errAuthDetail:   "服务端拒绝连接，请检查 token 或服务端配置",
	errCertShort:    "证书校验失败",
	errCertDetail:   "TLS 证书校验未通过，请检查服务端证书/域名或关闭 tls_verify",
	errTLSShort:     "TLS 握手失败",
	errTLSDetail:    "服务端 TLS 握手失败，请检查服务端端口与证书配置",
	errTimeoutShort: "连接超时",
	errTimeoutDet:   "连接服务端超时，请检查网络、防火墙或服务端地址与端口",
	errConnectShort: "无法连接服务端",
	errConnectDet:   "无法连接到服务端，请检查网络、地址或服务端是否已启动",
}

var enUIText = uiText{
	errTitle:        "S5Tunnel Error",
	balloonTitle:    "S5Tunnel Connection Error",
	errGetExePath:   "Failed to get executable path: %v",
	errChdir:        "Failed to change working directory: %v",
	alreadyRunning:  "An S5Tunnel instance is already running in this directory. Please check the system tray.",
	errLoadConfig:   "Failed to load config %s: %v",
	errListen:       "Failed to listen on %s: %v",
	errSetSysProxy:  "Failed to set system proxy: %v",
	errSwitchProxy:  "Failed to switch system proxy: %v",
	errInitTray:     "Failed to initialize system tray: %v",
	statusChecking:  "Checking...",
	modeGlobal:      "Global",
	modePAC:         "PAC",
	modeDisabled:    "Disabled",
	menuGlobal:      "Global Mode",
	menuPAC:         "PAC Mode",
	menuDisabled:    "Disabled",
	menuQuit:        "Quit",
	tipFormat:       "S5Tunnel %s (%s)\nLocal: %s\nServer: %s\nStatus: %s",
	statusOK:        "OK",
	errAuthShort:    "Auth failed (Token)",
	errAuthDetail:   "Server rejected the connection. Please check your token or server configuration.",
	errCertShort:    "Cert verify failed",
	errCertDetail:   "TLS certificate verification failed. Please check server cert/domain or disable tls_verify.",
	errTLSShort:     "TLS handshake failed",
	errTLSDetail:    "TLS handshake failed. Please check server port and TLS configuration.",
	errTimeoutShort: "Connection timed out",
	errTimeoutDet:   "Timed out connecting to server. Please check your network, firewall, or server address.",
	errConnectShort: "Cannot connect",
	errConnectDet:   "Unable to connect to server. Please check your network, address, or server status.",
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

func (t uiText) tunnelStatus(kind tunnel.TunnelErrorKind) (shortStatus, detail string) {
	switch kind {
	case tunnel.TunnelStatusOK:
		return t.statusOK, ""
	case tunnel.TunnelErrAuth:
		return t.errAuthShort, t.errAuthDetail
	case tunnel.TunnelErrCert:
		return t.errCertShort, t.errCertDetail
	case tunnel.TunnelErrTLSHandshake:
		return t.errTLSShort, t.errTLSDetail
	case tunnel.TunnelErrTimeout:
		return t.errTimeoutShort, t.errTimeoutDet
	default:
		return t.errConnectShort, t.errConnectDet
	}
}

