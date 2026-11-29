//go:build windows

package main

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/eoasmxd/s5tunnel/tunnel"
)

const (
	errorAlreadyExists = syscall.Errno(183)
	configFileName     = "s5tc.ini"
	stateFileName      = "s5tc-gui.json"
)

var (
	mainKernel32DLL = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutex = mainKernel32DLL.NewProc("CreateMutexW")
	procCloseHandle = mainKernel32DLL.NewProc("CloseHandle")
)

func main() {
	runtime.LockOSThread()

	exePath, err := os.Executable()
	if err != nil {
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errGetExePath, err))
		return
	}
	exeDir := filepath.Dir(exePath)
	if err := os.Chdir(exeDir); err != nil {
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errChdir, err))
		return
	}

	mutexHandle, alreadyRunning := acquireSingleInstanceMutex(exeDir)
	if alreadyRunning {
		showErrorBox("S5Tunnel", ui.alreadyRunning)
		return
	}
	if mutexHandle != 0 {
		defer procCloseHandle.Call(mutexHandle)
	}

	cfg, err := tunnel.LoadClientConfig(configFileName)
	if err != nil {
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errLoadConfig, configFileName, err))
		return
	}
	if cfg.LocalAddr == "" {
		cfg.LocalAddr = "127.0.0.1:1080"
	}

	var (
		statusMu     sync.Mutex
		tray         *trayApp
		currentMode  proxyMode
		connStatus   = ui.statusChecking
		balloonShown bool
	)
	reportStatus := func(err error) {
		shortStatus, detail := ui.tunnelStatus(tunnel.ClassifyTunnelError(err))

		statusMu.Lock()
		mode := currentMode
		t := tray
		connStatus = shortStatus
		shouldNotify := err != nil && !balloonShown && t != nil
		if shouldNotify {
			balloonShown = true
		}
		statusMu.Unlock()

		if t == nil {
			return
		}
		tip := formatTrayTip(mode, cfg, shortStatus)
		if shouldNotify {
			t.showBalloon(tip, ui.balloonTitle, detail)
		} else {
			t.updateTip(tip)
		}
	}
	cfg.OnTunnelStatus = reportStatus

	ln, err := net.Listen("tcp", cfg.LocalAddr)
	if err != nil {
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errListen, cfg.LocalAddr, err))
		return
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go tunnel.HandleMixedProxy(conn, cfg)
		}
	}()

	proxyEndpoint := tunnel.NormalizeLocalAddr(cfg.LocalAddr)
	sysProxy := &sysProxyManager{}
	applyMode := func(mode proxyMode) error {
		var pacURL string
		if mode == modePAC {
			var err error
			pacURL, err = tunnel.PACURL(cfg)
			if err != nil {
				return err
			}
		}
		return sysProxy.apply(mode, proxyEndpoint, pacURL)
	}

	statusMu.Lock()
	var hasSavedMode bool
	currentMode, hasSavedMode = resolveInitialMode(stateFileName)
	if err := applyMode(currentMode); err != nil {
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errSetSysProxy, err))
		currentMode = modeDisabled
	}
	initMode := currentMode
	initStatus := connStatus
	statusMu.Unlock()

	onModeChange := func(next proxyMode) proxyMode {
		if err := applyMode(next); err != nil {
			showErrorBox(ui.errTitle, fmt.Sprintf(ui.errSwitchProxy, err))
			statusMu.Lock()
			mode := currentMode
			statusMu.Unlock()
			return mode
		}
		statusMu.Lock()
		currentMode = next
		status := connStatus
		t := tray
		statusMu.Unlock()

		_ = saveProxyMode(stateFileName, next)
		if t != nil {
			t.updateState(next, formatTrayTip(next, cfg, status))
		}
		return next
	}

	onExit := func() {
		_ = sysProxy.apply(modeDisabled, "", "")
		_ = ln.Close()
	}

	createdTray, err := newTrayApp(initMode, formatTrayTip(initMode, cfg, initStatus), func() bool {
		return tunnel.HasPAC(cfg)
	}, onModeChange, onExit)
	if err != nil {
		onExit()
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errInitTray, err))
		return
	}

	statusMu.Lock()
	tray = createdTray
	statusMu.Unlock()

	go func() {
		_, err := tunnel.FetchServerPAC(cfg)
		reportStatus(err)
		if err != nil {
			return
		}

		statusMu.Lock()
		mode := currentMode
		status := connStatus
		t := tray
		statusMu.Unlock()

		if mode != modePAC {
			return
		}

		if !tunnel.HasPAC(cfg) {
			fallback := modeGlobal
			if hasSavedMode {
				fallback = modeDisabled
			}
			if applyErr := applyMode(fallback); applyErr == nil {
				statusMu.Lock()
				currentMode = fallback
				status = connStatus
				statusMu.Unlock()
				if t != nil {
					t.updateState(fallback, formatTrayTip(fallback, cfg, status))
				}
			}
			return
		}

		_ = applyMode(modePAC)
	}()

	createdTray.run()
}

func acquireSingleInstanceMutex(dir string) (uintptr, bool) {
	sum := md5.Sum([]byte(strings.ToLower(filepath.Clean(dir))))
	name := "Local\\S5TunnelGUI_" + hex.EncodeToString(sum[:])
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}

	handle, _, callErr := procCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	runtime.KeepAlive(namePtr)
	if callErr == errorAlreadyExists {
		if handle != 0 {
			procCloseHandle.Call(handle)
		}
		return 0, true
	}
	return handle, false
}

func formatTrayTip(mode proxyMode, cfg tunnel.ClientConfig, status string) string {
	var modeName string
	switch mode {
	case modeGlobal:
		modeName = ui.modeGlobal
	case modePAC:
		modeName = ui.modePAC
	default:
		modeName = ui.modeDisabled
	}
	return fmt.Sprintf(ui.tipFormat, tunnel.Version(), modeName, cfg.LocalAddr, cfg.ServerAddr, status)
}

