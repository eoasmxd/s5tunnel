//go:build windows

package main

import (
	"context"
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
		modeApplyMu  sync.Mutex
		tray         *trayApp
		intendedMode proxyMode
		currentMode  proxyMode
	)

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
		if err := sysProxy.apply(mode, proxyEndpoint, pacURL); err != nil {
			return err
		}
		cfg.Manager.SetForceDefaultProxy(mode == modeGlobal)
		return nil
	}

	savedMode, disabledServers := loadGUIState(stateFileName)
	cfg.Manager.SetDisabledServers(disabledServers)

	effectiveMode := savedMode
	if !cfg.Manager.HasEnabledServer() {
		effectiveMode = modeDisabled
	}
	if err := applyMode(effectiveMode); err != nil {
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errSetSysProxy, err))
		effectiveMode = modeDisabled
	}

	statusMu.Lock()
	intendedMode = savedMode
	currentMode = effectiveMode
	initMode := currentMode
	statusMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())

	onModeChange := func(next proxyMode) proxyMode {
		modeApplyMu.Lock()
		if ctx.Err() != nil {
			modeApplyMu.Unlock()
			statusMu.Lock()
			mode := currentMode
			statusMu.Unlock()
			return mode
		}
		if next != modeDisabled && !cfg.Manager.HasEnabledServer() {
			modeApplyMu.Unlock()
			statusMu.Lock()
			mode := currentMode
			statusMu.Unlock()
			return mode
		}
		if err := applyMode(next); err != nil {
			modeApplyMu.Unlock()
			showErrorBox(ui.errTitle, fmt.Sprintf(ui.errSwitchProxy, err))
			statusMu.Lock()
			mode := currentMode
			statusMu.Unlock()
			return mode
		}
		statusMu.Lock()
		intendedMode = next
		currentMode = next
		t := tray
		statusMu.Unlock()
		disabled := cfg.Manager.DisabledServerNames()
		modeApplyMu.Unlock()

		_ = saveGUIState(stateFileName, next, disabled)
		if t != nil {
			t.updateState(next, formatTrayTip(next, cfg))
		}
		return next
	}

	onToggleServer := func(name string) proxyMode {
		modeApplyMu.Lock()
		if ctx.Err() != nil {
			modeApplyMu.Unlock()
			statusMu.Lock()
			mode := currentMode
			statusMu.Unlock()
			return mode
		}

		wasAnyEnabled := cfg.Manager.HasEnabledServer()
		_, stateChanged, ok := cfg.Manager.ToggleServer(ctx, name)
		if !ok {
			modeApplyMu.Unlock()
			statusMu.Lock()
			mode := currentMode
			statusMu.Unlock()
			return mode
		}

		hasAnyEnabled := cfg.Manager.HasEnabledServer()
		statusMu.Lock()
		curMode := currentMode
		targetMode := intendedMode
		t := tray
		statusMu.Unlock()

		nextMode := curMode
		if !hasAnyEnabled && curMode != modeDisabled {
			nextMode = modeDisabled
		} else if !wasAnyEnabled && hasAnyEnabled && curMode == modeDisabled && targetMode != modeDisabled {
			nextMode = targetMode
		}

		var applyErr error
		if nextMode != curMode {
			applyErr = applyMode(nextMode)
			if applyErr == nil {
				statusMu.Lock()
				currentMode = nextMode
				statusMu.Unlock()
			}
		} else if stateChanged && nextMode == modePAC {
			_ = applyMode(modePAC)
		}

		statusMu.Lock()
		finalMode := currentMode
		saveMode := intendedMode
		statusMu.Unlock()
		disabled := cfg.Manager.DisabledServerNames()
		modeApplyMu.Unlock()

		_ = saveGUIState(stateFileName, saveMode, disabled)
		if applyErr != nil {
			showErrorBox(ui.errTitle, fmt.Sprintf(ui.errSwitchProxy, applyErr))
			return finalMode
		}
		if t != nil && finalMode != curMode {
			t.updateState(finalMode, formatTrayTip(finalMode, cfg))
		}
		return finalMode
	}

	onExit := func() {
		modeApplyMu.Lock()
		cancel()
		_ = sysProxy.apply(modeDisabled, "", "")
		cfg.Manager.SetForceDefaultProxy(false)
		modeApplyMu.Unlock()
		_ = ln.Close()
	}

	serverMenuItems := func() []menuServerItem {
		statuses := cfg.Manager.ServerStatuses()
		items := make([]menuServerItem, 0, len(statuses))
		for _, status := range statuses {
			items = append(items, menuServerItem{
				Name:    status.Profile.Name,
				Label:   formatServerMenuLabel(status),
				Enabled: !status.Disabled,
			})
		}
		return items
	}

	createdTray, err := newTrayApp(initMode, formatTrayTip(initMode, cfg), serverMenuItems, onModeChange, onToggleServer, cfg.Manager.HasEnabledServer, onExit)
	if err != nil {
		onExit()
		showErrorBox(ui.errTitle, fmt.Sprintf(ui.errInitTray, err))
		return
	}

	statusMu.Lock()
	tray = createdTray
	statusMu.Unlock()

	refreshPACMode := func() {
		modeApplyMu.Lock()
		defer modeApplyMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		statusMu.Lock()
		mode := currentMode
		statusMu.Unlock()
		if mode == modePAC {
			_ = applyMode(modePAC)
		}
	}

	cfg.Manager.SetOnStateChange(refreshPACMode)
	cfg.Manager.Start(ctx, nil)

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

func formatServerMenuLabel(status tunnel.ServerStatus) string {
	statusText := ui.serverStatusText(status)
	if status.Profile.Name == "default" {
		return fmt.Sprintf("%s - %s", status.Profile.ServerAddr, statusText)
	}
	return fmt.Sprintf("%s (%s) - %s", status.Profile.Name, status.Profile.ServerAddr, statusText)
}

func formatTrayTip(mode proxyMode, cfg tunnel.ClientConfig) string {
	var modeName string
	switch mode {
	case modeGlobal:
		modeName = ui.modeGlobal
	case modePAC:
		modeName = ui.modePAC
	default:
		modeName = ui.modeDisabled
	}
	return fmt.Sprintf(ui.tipFormat, tunnel.Version(), modeName, cfg.LocalAddr)
}

