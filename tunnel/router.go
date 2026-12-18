package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type RouteAction int

const (
	RouteReject RouteAction = iota
	RouteDirect
	RouteProxy
)

type ServerStatus struct {
	Profile     ServerProfile
	Alive       bool
	Disabled    bool
	Probed      bool
	ConsecFails int
	HasPAC      bool
	LastErr     error
}

type ServerPACGroup struct {
	Name  string
	Rules PACRules
}

type ServerNode struct {
	Profile ServerProfile

	alive            bool
	disabled         bool
	probed           bool
	consecutiveFails int
	rules            PACRules
	rulesJSON        []byte
	compiled         compiledPAC
	lastErr          error
}

type compiledPAC struct {
	directPrefixes []netip.Prefix
	proxyPrefixes  []netip.Prefix
	directDomains  map[string]struct{}
	proxyDomains   map[string]struct{}
}

type localPACCache struct {
	mu           sync.Mutex
	useStatic    bool
	exists       bool
	modTime      time.Time
	size         int64
	defaultProxy bool
	rules        PACRules
	compiled     compiledPAC
}

// ServerManager 管理多个服务端节点的并发 PAC 探活、迟钝判死与确定性路由裁决。
// ServerManager manages concurrent PAC probing, failure-threshold eviction, and deterministic routing across servers.
type ServerManager struct {
	nodes             []*ServerNode
	localPACFile      string
	localCache        localPACCache
	forceDefaultProxy atomic.Bool
	failThreshold     int
	probeInterval     time.Duration

	mu            sync.RWMutex
	callbackMu    sync.RWMutex
	onStateChange func()
}

func NewServerManager(servers []ServerProfile, localPACFile string, failThreshold int, probeInterval time.Duration) *ServerManager {
	if failThreshold <= 0 {
		failThreshold = DefaultFailThreshold
	}
	if probeInterval < minProbeInterval {
		probeInterval = DefaultProbeInterval
	}

	sorted := make([]ServerProfile, len(servers))
	copy(sorted, servers)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority < sorted[j].Priority
		}
		return sorted[i].Order < sorted[j].Order
	})

	nodes := make([]*ServerNode, len(sorted))
	for i, profile := range sorted {
		nodes[i] = &ServerNode{Profile: profile}
	}

	return &ServerManager{
		nodes:         nodes,
		localPACFile:  localPACFile,
		failThreshold: failThreshold,
		probeInterval: probeInterval,
	}
}

func (m *ServerManager) SetOnStateChange(fn func()) {
	m.callbackMu.Lock()
	m.onStateChange = fn
	m.callbackMu.Unlock()
}

// SetForceDefaultProxy 控制内存态默认走代理覆盖开关。
func (m *ServerManager) SetForceDefaultProxy(enabled bool) {
	m.forceDefaultProxy.Store(enabled)
}

// SetLocalPACRules 设置内存态本地 PAC 规则，设置后优先于磁盘文件使用。
// SetLocalPACRules sets in-memory local PAC rules that take precedence over the disk file.
func (m *ServerManager) SetLocalPACRules(rules PACRules) {
	compiled := compilePACRules(rules)
	m.localCache.mu.Lock()
	m.localCache.useStatic = true
	m.localCache.exists = true
	m.localCache.defaultProxy = rules.IsDefaultProxy()
	m.localCache.rules = rules
	m.localCache.compiled = compiled
	m.localCache.mu.Unlock()
}

func (m *ServerManager) SetDisabledServers(names []string) {
	disabledSet := make(map[string]struct{}, len(names))
	for _, name := range names {
		disabledSet[name] = struct{}{}
	}

	m.mu.Lock()
	for _, node := range m.nodes {
		if _, disabled := disabledSet[node.Profile.Name]; disabled {
			node.disabled = true
			node.alive = false
			node.probed = false
			node.consecutiveFails = 0
			node.lastErr = nil
			node.rules = PACRules{}
			node.rulesJSON = nil
			node.compiled = compiledPAC{}
		} else {
			node.disabled = false
		}
	}
	m.mu.Unlock()
}

// ToggleServer 切换指定服务端节点的手动启停状态，重新启用时异步发起探活。
// ToggleServer toggles a server node's manual enabled state and triggers an async probe when re-enabled.
func (m *ServerManager) ToggleServer(ctx context.Context, name string) (enabled bool, stateChanged bool, ok bool) {
	m.mu.Lock()
	var target *ServerNode
	for _, node := range m.nodes {
		if node.Profile.Name == name {
			target = node
			break
		}
	}
	if target == nil {
		m.mu.Unlock()
		return false, false, false
	}

	if !target.disabled {
		wasAlive := target.alive
		target.disabled = true
		target.alive = false
		target.consecutiveFails = 0
		target.lastErr = nil
		target.rules = PACRules{}
		target.rulesJSON = nil
		target.compiled = compiledPAC{}
		m.mu.Unlock()

		log.Printf("server disabled [%s] %s", target.Profile.Name, target.Profile.ServerAddr)
		return false, wasAlive, true
	}

	target.disabled = false
	target.alive = false
	target.probed = false
	target.consecutiveFails = 0
	target.lastErr = nil
	m.mu.Unlock()

	log.Printf("server enabled [%s] %s", target.Profile.Name, target.Profile.ServerAddr)
	go func() {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		if m.probeNode(target) && (ctx == nil || ctx.Err() == nil) {
			m.notifyStateChange()
		}
	}()
	return true, false, true
}

func (m *ServerManager) HasEnabledServer() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, node := range m.nodes {
		if !node.disabled {
			return true
		}
	}
	return false
}

func (m *ServerManager) DisabledServerNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var names []string
	for _, node := range m.nodes {
		if node.disabled {
			names = append(names, node.Profile.Name)
		}
	}
	return names
}

// ProbeAll 同步并发探测全部服务端节点的 PAC 规则并返回状态或规则是否发生变化。
// ProbeAll concurrently probes PAC rules from all server nodes and returns whether any state or rule changed.
func (m *ServerManager) ProbeAll() bool {
	return m.probeNodes(m.enabledNodes())
}

// StartProbeLoop 仅启动后台周期探活协程，按固定周期探测离线节点。
// StartProbeLoop starts only the background periodic probing loop for offline server nodes.
func (m *ServerManager) StartProbeLoop(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	go m.runProbeLoop(ctx)
}

// Start 启动时并发探测全部服务端 PAC，随后按固定周期仅对离线节点发起 PAC 探活。
// Start probes all servers' PAC concurrently at startup, then periodically probes only offline nodes.
func (m *ServerManager) Start(ctx context.Context, onInitialDone func()) {
	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		changed := m.ProbeAll()
		if onInitialDone != nil {
			onInitialDone()
		} else if changed {
			m.notifyStateChange()
		}
		m.runProbeLoop(ctx)
	}()
}

func (m *ServerManager) runProbeLoop(ctx context.Context) {
	ticker := time.NewTicker(m.probeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			downNodes := m.offlineNodes()
			if len(downNodes) == 0 {
				continue
			}
			if m.probeNodes(downNodes) {
				m.notifyStateChange()
			}
		}
	}
}

func (m *ServerManager) enabledNodes() []*ServerNode {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []*ServerNode
	for _, node := range m.nodes {
		if !node.disabled {
			list = append(list, node)
		}
	}
	return list
}

func (m *ServerManager) isNodeDisabled(node *ServerNode) bool {
	m.mu.RLock()
	disabled := node.disabled
	m.mu.RUnlock()
	return disabled
}

func (m *ServerManager) offlineNodes() []*ServerNode {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []*ServerNode
	for _, node := range m.nodes {
		if !node.disabled && !node.alive {
			list = append(list, node)
		}
	}
	return list
}

func (m *ServerManager) probeNodes(nodes []*ServerNode) bool {
	if len(nodes) == 0 {
		return false
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		changed bool
	)
	for _, node := range nodes {
		wg.Add(1)
		go func(targetNode *ServerNode) {
			defer wg.Done()
			if m.probeNode(targetNode) {
				mu.Lock()
				changed = true
				mu.Unlock()
			}
		}(node)
	}
	wg.Wait()
	return changed
}

func (m *ServerManager) probeNode(node *ServerNode) bool {
	if m.isNodeDisabled(node) {
		return false
	}

	rules, err := FetchServerPACByProfile(node.Profile)
	if err != nil {
		m.mu.Lock()
		if node.disabled {
			m.mu.Unlock()
			return false
		}
		node.probed = true
		node.lastErr = err
		m.mu.Unlock()

		log.Printf("server pac probe failed [%s] %s: %v", node.Profile.Name, node.Profile.ServerAddr, err)
		return false
	}

	rawJSON, _ := json.Marshal(rules)
	compiled := compilePACRules(rules)

	m.mu.Lock()
	if node.disabled {
		m.mu.Unlock()
		return false
	}
	wasAlive := node.alive
	wasProbed := node.probed
	rulesChanged := !bytes.Equal(node.rulesJSON, rawJSON)
	node.alive = true
	node.probed = true
	node.consecutiveFails = 0
	node.lastErr = nil
	node.rules = rules
	node.rulesJSON = rawJSON
	node.compiled = compiled
	m.mu.Unlock()

	if !wasAlive && wasProbed {
		log.Printf("server recovered [%s] %s", node.Profile.Name, node.Profile.ServerAddr)
	} else if rules.IsEmpty() {
		log.Printf("server probe ok [%s] %s", node.Profile.Name, node.Profile.ServerAddr)
	} else {
		log.Printf("server probe ok [%s] %s (server pac loaded)", node.Profile.Name, node.Profile.ServerAddr)
	}
	return !wasAlive || rulesChanged
}

func (m *ServerManager) RecordSuccess(node *ServerNode) {
	if node == nil {
		return
	}
	m.mu.Lock()
	if node.disabled || !node.alive {
		m.mu.Unlock()
		return
	}
	node.consecutiveFails = 0
	node.lastErr = nil
	m.mu.Unlock()
}

// RecordFailure 累计指定节点的隧道层失败次数，达到阈值后将其标记为离线。
// RecordFailure increments tunnel-level failures for the node and marks it offline when reaching the threshold.
func (m *ServerManager) RecordFailure(node *ServerNode, err error) {
	if node == nil {
		return
	}
	m.mu.Lock()
	if node.disabled {
		m.mu.Unlock()
		return
	}
	node.lastErr = err
	node.consecutiveFails++
	downed := false
	fails := node.consecutiveFails
	if node.alive && node.consecutiveFails >= m.failThreshold {
		node.alive = false
		downed = true
	}
	m.mu.Unlock()

	if downed {
		log.Printf("server marked down [%s] %s after %d consecutive failures: %v", node.Profile.Name, node.Profile.ServerAddr, fails, err)
		m.notifyStateChange()
	}
}

// ResolveForward 为静态端口转发选择唯一在线服务端节点；指定 serverName 时严格匹配该节点，省略时按在线服务端规则与优先级选路。
// ResolveForward selects a single online server node for static port forwarding; when serverName is set it matches strictly, otherwise it routes by online server rules and priority.
func (m *ServerManager) ResolveForward(target string, serverName string) *ServerNode {
	if serverName != "" {
		m.mu.RLock()
		defer m.mu.RUnlock()
		for _, node := range m.nodes {
			if node.Profile.Name == serverName {
				if node.disabled || !node.alive {
					return nil
				}
				return node
			}
		}
		return nil
	}

	host := extractTargetHost(target)
	addr, err := netip.ParseAddr(host)
	if err == nil {
		addr = addr.Unmap()
	}
	isIPv4 := err == nil && addr.Is4()

	m.mu.RLock()
	defer m.mu.RUnlock()
	bestNode, nonExcludedFallback, anyAliveFallback := m.matchOnlineServerLocked(host, addr, isIPv4)
	if bestNode != nil {
		return bestNode
	}
	if nonExcludedFallback != nil {
		return nonExcludedFallback
	}
	return anyAliveFallback
}

func (m *ServerManager) matchOnlineServerLocked(host string, addr netip.Addr, isIPv4 bool) (bestNode, nonExcludedFallback, anyAliveFallback *ServerNode) {
	var bestSpecificity int
	for _, node := range m.nodes {
		if node.disabled || !node.alive {
			continue
		}
		if anyAliveFallback == nil {
			anyAliveFallback = node
		}
		if node.compiled.matchesDirect(host, addr, isIPv4) {
			continue
		}
		if nonExcludedFallback == nil {
			nonExcludedFallback = node
		}
		matched, specificity := node.compiled.matchesProxy(host, addr, isIPv4)
		if !matched {
			continue
		}
		if bestNode == nil || specificity > bestSpecificity {
			bestNode = node
			bestSpecificity = specificity
		}
	}
	return bestNode, nonExcludedFallback, anyAliveFallback
}

// Resolve 根据本地规则、在线服务端 PAC 精确度及优先级确定目标的唯一去向。
// Resolve determines the single target route based on local rules, online server PAC specificity, and priority.
func (m *ServerManager) Resolve(target string, allowDirect bool) (RouteAction, *ServerNode) {
	host := extractTargetHost(target)
	if isLoopbackHost(host) {
		if allowDirect {
			return RouteDirect, nil
		}
		return RouteReject, nil
	}

	addr, err := netip.ParseAddr(host)
	if err == nil {
		addr = addr.Unmap()
	}
	isIPv4 := err == nil && addr.Is4()

	local, localDefaultProxy := m.loadCompiledLocalPAC()
	if local.matchesDirect(host, addr, isIPv4) {
		if allowDirect {
			return RouteDirect, nil
		}
		return RouteReject, nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	bestNode, nonExcludedFallback, anyAliveFallback := m.matchOnlineServerLocked(host, addr, isIPv4)
	if bestNode != nil {
		return RouteProxy, bestNode
	}

	if !allowDirect || local.hasProxyMatch(host, addr, isIPv4) || localDefaultProxy || m.forceDefaultProxy.Load() {
		if nonExcludedFallback != nil {
			return RouteProxy, nonExcludedFallback
		}
		if anyAliveFallback != nil {
			return RouteProxy, anyAliveFallback
		}
		return RouteReject, nil
	}
	return RouteDirect, nil
}

func (m *ServerManager) AliveServerPACGroups() []ServerPACGroup {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var groups []ServerPACGroup
	for _, node := range m.nodes {
		if node.disabled || !node.alive {
			continue
		}
		groups = append(groups, ServerPACGroup{
			Name:  node.Profile.Name,
			Rules: node.rules,
		})
	}
	return groups
}

func (m *ServerManager) ServerPACByName(name string) (PACRules, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, node := range m.nodes {
		if node.Profile.Name == name {
			return node.rules, true
		}
	}
	return PACRules{}, false
}

func (m *ServerManager) ServerStatuses() []ServerStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]ServerStatus, len(m.nodes))
	for i, node := range m.nodes {
		out[i] = ServerStatus{
			Profile:     node.Profile,
			Alive:       node.alive,
			Disabled:    node.disabled,
			Probed:      node.probed,
			ConsecFails: node.consecutiveFails,
			HasPAC:      !node.rules.IsEmpty(),
			LastErr:     node.lastErr,
		}
	}
	return out
}

func (m *ServerManager) notifyStateChange() {
	m.callbackMu.RLock()
	fn := m.onStateChange
	m.callbackMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (m *ServerManager) loadCompiledLocalPAC() (compiledPAC, bool) {
	m.localCache.mu.Lock()
	if m.localCache.useStatic {
		compiled := m.localCache.compiled
		defaultProxy := m.localCache.defaultProxy
		m.localCache.mu.Unlock()
		return compiled, defaultProxy
	}
	m.localCache.mu.Unlock()

	path := strings.TrimSpace(m.localPACFile)
	if path == "" {
		return compiledPAC{}, false
	}

	info, statErr := os.Stat(path)

	m.localCache.mu.Lock()
	defer m.localCache.mu.Unlock()
	if m.localCache.useStatic {
		return m.localCache.compiled, m.localCache.defaultProxy
	}

	if statErr != nil || info.IsDir() {
		m.localCache.exists = false
		m.localCache.modTime = time.Time{}
		m.localCache.size = 0
		m.localCache.defaultProxy = false
		m.localCache.rules = PACRules{}
		m.localCache.compiled = compiledPAC{}
		return compiledPAC{}, false
	}

	if m.localCache.exists &&
		m.localCache.size == info.Size() &&
		m.localCache.modTime.Equal(info.ModTime()) {
		return m.localCache.compiled, m.localCache.defaultProxy
	}

	rules, err := LoadPACFile(path)
	if err != nil {
		log.Printf("load local pac file failed %s: %v", path, err)
		return m.localCache.compiled, m.localCache.defaultProxy
	}

	compiled := compilePACRules(rules)
	defaultProxy := rules.IsDefaultProxy()
	m.localCache.exists = true
	m.localCache.modTime = info.ModTime()
	m.localCache.size = info.Size()
	m.localCache.defaultProxy = defaultProxy
	m.localCache.rules = rules
	m.localCache.compiled = compiled
	return compiled, defaultProxy
}

func compilePACRules(rules PACRules) compiledPAC {
	return compiledPAC{
		directPrefixes: compilePACNetworks(rules.DirectNetworks),
		proxyPrefixes:  compilePACNetworks(rules.ProxyNetworks),
		directDomains:  compilePACDomains(rules.DirectDomains),
		proxyDomains:   compilePACDomains(rules.ProxyDomains),
	}
}

func compilePACNetworks(nets []PACNetwork) []netip.Prefix {
	if len(nets) == 0 {
		return nil
	}
	prefixes := make([]netip.Prefix, 0, len(nets))
	for _, network := range nets {
		addr, err := netip.ParseAddr(network.Network)
		if err != nil {
			continue
		}
		maskIP := net.ParseIP(network.Mask).To4()
		if maskIP == nil {
			continue
		}
		ones, bits := net.IPMask(maskIP).Size()
		if bits != 32 {
			continue
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr.Unmap(), ones).Masked())
	}
	return prefixes
}

func compilePACDomains(domains []string) map[string]struct{} {
	if len(domains) == 0 {
		return nil
	}
	domainSet := make(map[string]struct{}, len(domains))
	for _, domain := range domains {
		domainSet[strings.ToLower(domain)] = struct{}{}
	}
	return domainSet
}

func (c compiledPAC) matchesDirect(host string, addr netip.Addr, isIPv4 bool) bool {
	if isIPv4 {
		matched, _ := matchPrefixes(addr, c.directPrefixes)
		return matched
	}
	matched, _ := matchDomains(host, c.directDomains)
	return matched
}

func (c compiledPAC) matchesProxy(host string, addr netip.Addr, isIPv4 bool) (bool, int) {
	if isIPv4 {
		return matchPrefixes(addr, c.proxyPrefixes)
	}
	return matchDomains(host, c.proxyDomains)
}

func (c compiledPAC) hasProxyMatch(host string, addr netip.Addr, isIPv4 bool) bool {
	matched, _ := c.matchesProxy(host, addr, isIPv4)
	return matched
}

func matchPrefixes(addr netip.Addr, prefixes []netip.Prefix) (bool, int) {
	var (
		matched bool
		maxBits int
	)
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			if !matched || prefix.Bits() > maxBits {
				matched = true
				maxBits = prefix.Bits()
			}
		}
	}
	return matched, maxBits
}

func matchDomains(host string, domains map[string]struct{}) (bool, int) {
	if host == "" || len(domains) == 0 {
		return false, 0
	}
	normalizedHost := strings.ToLower(host)
	for len(normalizedHost) > 0 && normalizedHost[len(normalizedHost)-1] == '.' {
		normalizedHost = normalizedHost[:len(normalizedHost)-1]
	}
	for len(normalizedHost) > 0 {
		if _, ok := domains[normalizedHost]; ok {
			return true, strings.Count(normalizedHost, ".") + 1
		}
		idx := strings.IndexByte(normalizedHost, '.')
		if idx < 0 {
			break
		}
		normalizedHost = normalizedHost[idx+1:]
	}
	return false, 0
}

func extractTargetHost(target string) string {
	trimmed := strings.TrimSpace(target)
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(trimmed, "[]")
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	normalizedHost := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if normalizedHost == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(normalizedHost)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || (addr.Is6() && addr.IsLinkLocalUnicast())
}
