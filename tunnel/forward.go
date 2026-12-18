package tunnel

import (
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
)

type ForwardStatus struct {
	Rule    ForwardRule
	Running bool
}

type ForwardStartError struct {
	Rule ForwardRule
	Err  error
}

type forwardEntry struct {
	rule     ForwardRule
	listener net.Listener
	running  bool
}

// ForwardManager 管理静态本地端口转发规则的监听生命周期与动态启停。
// ForwardManager manages listeners and dynamic toggling for static local port-forwarding rules.
type ForwardManager struct {
	cfg     ClientConfig
	entries []*forwardEntry
	byName  map[string]*forwardEntry
	mu      sync.Mutex
}

func NewForwardManager(cfg ClientConfig) *ForwardManager {
	entries := make([]*forwardEntry, len(cfg.Forwards))
	byName := make(map[string]*forwardEntry, len(cfg.Forwards))
	for i, rule := range cfg.Forwards {
		entry := &forwardEntry{rule: rule}
		entries[i] = entry
		byName[rule.Name] = entry
	}
	return &ForwardManager{
		cfg:     cfg,
		entries: entries,
		byName:  byName,
	}
}

func (m *ForwardManager) HasRules() bool {
	return len(m.entries) > 0
}

// StartAll 按配置顺序启动所有未被禁用的转发监听器，单条失败不影响其余条目启动。
// StartAll starts all non-disabled forward listeners in config order without aborting on single failures.
func (m *ForwardManager) StartAll(disabledNames []string) []ForwardStartError {
	disabledSet := make(map[string]struct{}, len(disabledNames))
	for _, name := range disabledNames {
		disabledSet[name] = struct{}{}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var startErrs []ForwardStartError
	for _, entry := range m.entries {
		if _, disabled := disabledSet[entry.rule.Name]; disabled {
			continue
		}
		if err := m.startEntryLocked(entry); err != nil {
			startErrs = append(startErrs, ForwardStartError{
				Rule: entry.rule,
				Err:  err,
			})
		}
	}
	return startErrs
}

func (m *ForwardManager) Toggle(name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.byName[name]
	if !ok {
		return false, fmt.Errorf("unknown forward rule: %s", name)
	}
	if entry.running {
		m.stopEntryLocked(entry)
		return false, nil
	}
	if err := m.startEntryLocked(entry); err != nil {
		return false, err
	}
	return true, nil
}

func (m *ForwardManager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, entry := range m.entries {
		if entry.running {
			m.stopEntryLocked(entry)
		}
	}
}

func (m *ForwardManager) Statuses() []ForwardStatus {
	m.mu.Lock()
	defer m.mu.Unlock()

	statuses := make([]ForwardStatus, len(m.entries))
	for i, entry := range m.entries {
		statuses[i] = ForwardStatus{
			Rule:    entry.rule,
			Running: entry.running,
		}
	}
	return statuses
}

func (m *ForwardManager) startEntryLocked(entry *forwardEntry) error {
	if entry.running {
		return nil
	}
	ln, err := net.Listen("tcp", entry.rule.LocalAddr)
	if err != nil {
		return err
	}
	entry.listener = ln
	entry.running = true

	if entry.rule.ServerName != "" {
		log.Printf("forward [%s] listening on %s -> %s (server: %s)", entry.rule.Name, entry.rule.LocalAddr, entry.rule.RemoteAddr, entry.rule.ServerName)
	} else {
		log.Printf("forward [%s] listening on %s -> %s", entry.rule.Name, entry.rule.LocalAddr, entry.rule.RemoteAddr)
	}
	go m.acceptLoop(entry, ln)
	return nil
}

func (m *ForwardManager) stopEntryLocked(entry *forwardEntry) {
	if entry.listener != nil {
		_ = entry.listener.Close()
		entry.listener = nil
	}
	entry.running = false
	log.Printf("forward [%s] stopped on %s", entry.rule.Name, entry.rule.LocalAddr)
}

func (m *ForwardManager) acceptLoop(entry *forwardEntry, ln net.Listener) {
	rule := entry.rule
	defer func() {
		m.mu.Lock()
		if entry.listener == ln {
			entry.listener = nil
			entry.running = false
		}
		m.mu.Unlock()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				log.Printf("forward [%s] accept error: %v", rule.Name, err)
			}
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			ForwardStaticTarget(c, rule.RemoteAddr, rule.ServerName, m.cfg)
		}(conn)
	}
}

