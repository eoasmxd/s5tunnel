package tunnel

import (
	"bufio"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const maxServerPACBodyBytes = 2 << 20

type PACNetwork struct {
	Network string `json:"network"`
	Mask    string `json:"mask"`
}

type PACRules struct {
	DefaultAction  string       `json:"default_action,omitempty"`
	ProxyNetworks  []PACNetwork `json:"proxy_networks,omitempty"`
	ProxyDomains   []string     `json:"proxy_domains,omitempty"`
	DirectNetworks []PACNetwork `json:"direct_networks,omitempty"`
	DirectDomains  []string     `json:"direct_domains,omitempty"`
}

func (r PACRules) IsEmpty() bool {
	return r.DefaultAction == "" &&
		len(r.ProxyNetworks) == 0 &&
		len(r.ProxyDomains) == 0 &&
		len(r.DirectNetworks) == 0 &&
		len(r.DirectDomains) == 0
}

// LoadPACFile 读取并解析指定的 pac.ini 文件，文件不存在时返回空规则。
// LoadPACFile reads and parses the specified pac.ini file, returning empty rules if the file does not exist.
func LoadPACFile(path string) (PACRules, error) {
	if strings.TrimSpace(path) == "" {
		return PACRules{}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return PACRules{}, nil
		}
		return PACRules{}, err
	}
	return ParsePACIni(string(b))
}

// ParsePACIni 解析多行分段格式的 pac.ini 内容并校验规则合法性。
// ParsePACIni parses multi-line sectioned pac.ini content and validates rule syntax.
func ParsePACIni(content string) (PACRules, error) {
	var (
		rules         PACRules
		current       string
		proxyNetSeen  = make(map[string]struct{})
		directNetSeen = make(map[string]struct{})
		proxyDomSeen  = make(map[string]struct{})
		directDomSeen = make(map[string]struct{})
	)

	scanner := bufio.NewScanner(strings.NewReader(content))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			switch current {
			case "default", "proxy", "direct":
			default:
				return PACRules{}, fmt.Errorf("unsupported section [%s] at line %d", current, lineNum)
			}
			continue
		}

		if current == "" {
			return PACRules{}, fmt.Errorf("rule outside section at line %d", lineNum)
		}

		cleanLine := stripInlineComment(line)
		if cleanLine == "" {
			continue
		}

		if current == "default" {
			idx := strings.IndexByte(cleanLine, '=')
			if idx < 0 {
				return PACRules{}, fmt.Errorf("invalid [default] syntax at line %d", lineNum)
			}
			key := strings.ToLower(strings.TrimSpace(cleanLine[:idx]))
			val := strings.ToLower(strings.TrimSpace(cleanLine[idx+1:]))
			if key != "action" {
				return PACRules{}, fmt.Errorf("unsupported [default] key %q at line %d", key, lineNum)
			}
			if val != "direct" && val != "proxy" {
				return PACRules{}, fmt.Errorf("invalid [default] action %q at line %d", val, lineNum)
			}
			rules.DefaultAction = val
			continue
		}

		netRule, domain, isNet, err := parsePACRuleEntry(cleanLine)
		if err != nil {
			return PACRules{}, fmt.Errorf("invalid rule at line %d: %w", lineNum, err)
		}

		if current == "proxy" {
			if isNet {
				key := netRule.Network + "/" + netRule.Mask
				if _, ok := proxyNetSeen[key]; !ok {
					proxyNetSeen[key] = struct{}{}
					rules.ProxyNetworks = append(rules.ProxyNetworks, netRule)
				}
			} else if _, ok := proxyDomSeen[domain]; !ok {
				proxyDomSeen[domain] = struct{}{}
				rules.ProxyDomains = append(rules.ProxyDomains, domain)
			}
			continue
		}

		if isNet {
			key := netRule.Network + "/" + netRule.Mask
			if _, ok := directNetSeen[key]; !ok {
				directNetSeen[key] = struct{}{}
				rules.DirectNetworks = append(rules.DirectNetworks, netRule)
			}
		} else if _, ok := directDomSeen[domain]; !ok {
			directDomSeen[domain] = struct{}{}
			rules.DirectDomains = append(rules.DirectDomains, domain)
		}
	}

	if err := scanner.Err(); err != nil {
		return PACRules{}, err
	}
	return rules, nil
}

func parsePACRuleEntry(raw string) (PACNetwork, string, bool, error) {
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return PACNetwork{}, "", false, errors.New("empty rule")
	}

	if strings.Contains(entry, "/") {
		_, ipNet, err := net.ParseCIDR(entry)
		if err != nil {
			return PACNetwork{}, "", false, err
		}
		ipv4 := ipNet.IP.To4()
		if ipv4 == nil || len(ipNet.Mask) != net.IPv4len {
			return PACNetwork{}, "", false, errors.New("only IPv4 CIDR is supported")
		}
		maskIP := net.IP(ipNet.Mask).To4()
		return PACNetwork{Network: ipv4.String(), Mask: maskIP.String()}, "", true, nil
	}

	if ip := net.ParseIP(entry); ip != nil {
		ipv4 := ip.To4()
		if ipv4 == nil {
			return PACNetwork{}, "", false, errors.New("only IPv4 address is supported")
		}
		return PACNetwork{Network: ipv4.String(), Mask: "255.255.255.255"}, "", true, nil
	}

	if strings.ContainsAny(entry, " \t=") {
		return PACNetwork{}, "", false, errors.New("invalid domain format")
	}
	domain := strings.ToLower(entry)
	domain = strings.TrimPrefix(domain, "*.")
	domain = strings.Trim(domain, ".")
	if domain == "" {
		return PACNetwork{}, "", false, errors.New("empty domain")
	}
	return PACNetwork{}, domain, false, nil
}

// FetchServerPACByProfile 从指定服务端拉取集中维护的 PAC 规则。
// FetchServerPACByProfile fetches centralized PAC rules from the specified server profile.
func FetchServerPACByProfile(server ServerProfile) (PACRules, error) {
	tlsConn, err := ConnectServerWithTLS(server.ServerAddr, server.TLSVerify)
	if err != nil {
		return PACRules{}, err
	}
	defer tlsConn.Close()

	_ = tlsConn.SetDeadline(time.Now().Add(defaultDialTimeout))
	ts := time.Now().Unix()
	authKey := GetAuthKey(server.Token, ts)
	reqStr := fmt.Sprintf(
		"GET /pac HTTP/1.1\r\nHost: %s\r\nX-Timestamp: %d\r\nX-Auth: %s\r\nConnection: close\r\n\r\n",
		server.ServerAddr, ts, authKey,
	)
	if _, err := io.WriteString(tlsConn, reqStr); err != nil {
		return PACRules{}, err
	}

	br := bufio.NewReader(tlsConn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		return PACRules{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return PACRules{}, fmt.Errorf("%w /pac: HTTP %d", ErrServerRejected, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxServerPACBodyBytes+1))
	if err != nil {
		return PACRules{}, err
	}
	if len(body) > maxServerPACBodyBytes {
		return PACRules{}, errors.New("server PAC response too large")
	}

	var rules PACRules
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &rules); err != nil {
			return PACRules{}, err
		}
		rules.DefaultAction = strings.ToLower(strings.TrimSpace(rules.DefaultAction))
		if rules.DefaultAction != "" && rules.DefaultAction != "direct" && rules.DefaultAction != "proxy" {
			return PACRules{}, fmt.Errorf("invalid server default action: %q", rules.DefaultAction)
		}
	}
	return rules, nil
}

// PACURL 返回带内容摘要的本地融合 PAC 地址，避免客户端或系统缓存旧脚本。
// PACURL returns the local merged PAC URL with a content hash to prevent stale caching.
func PACURL(cfg ClientConfig) (string, error) {
	proxyAddr := NormalizeLocalAddr(cfg.LocalAddr)
	localRules, err := LoadPACFile(cfg.PACFile)
	if err != nil {
		return "", err
	}
	groups := collectServerPACGroups(cfg)
	script, err := renderMultiPACScript(localRules, groups, proxyAddr)
	if err != nil {
		return "", err
	}
	sum := md5.Sum([]byte(script))
	return fmt.Sprintf("http://%s/pac?hash=%s", proxyAddr, hex.EncodeToString(sum[:])), nil
}

func collectServerPACGroups(cfg ClientConfig) []ServerPACGroup {
	if cfg.Manager != nil {
		return cfg.Manager.AliveServerPACGroups()
	}
	return nil
}

type pacScriptGroup struct {
	DefaultProxy bool           `json:"defaultProxy,omitempty"`
	DirectNets   [][2]string    `json:"directNets"`
	DirectDoms   map[string]int `json:"directDoms"`
	ProxyNets    [][2]string    `json:"proxyNets"`
	ProxyDoms    map[string]int `json:"proxyDoms"`
}

func renderMultiPACScript(local PACRules, groups []ServerPACGroup, proxyAddr string) (string, error) {
	proxyStr, err := json.Marshal(fmt.Sprintf("PROXY %s; SOCKS5 %s; DIRECT", proxyAddr, proxyAddr))
	if err != nil {
		return "", err
	}

	localDefault := strings.ToLower(strings.TrimSpace(local.DefaultAction))
	if localDefault != "proxy" && localDefault != "direct" {
		localDefault = ""
	}
	localDefaultJSON, err := json.Marshal(localDefault)
	if err != nil {
		return "", err
	}

	localDirectNets, err := json.Marshal(toNetworkPairs(local.DirectNetworks))
	if err != nil {
		return "", err
	}
	localProxyNets, err := json.Marshal(toNetworkPairs(local.ProxyNetworks))
	if err != nil {
		return "", err
	}
	localDirectDoms, err := json.Marshal(toDomainMap(local.DirectDomains))
	if err != nil {
		return "", err
	}
	localProxyDoms, err := json.Marshal(toDomainMap(local.ProxyDomains))
	if err != nil {
		return "", err
	}

	scriptGroups := make([]pacScriptGroup, 0, len(groups))
	for _, group := range groups {
		rules := group.Rules
		defaultProxy := rules.DefaultAction == "proxy"
		if !defaultProxy &&
			len(rules.DirectNetworks) == 0 && len(rules.DirectDomains) == 0 &&
			len(rules.ProxyNetworks) == 0 && len(rules.ProxyDomains) == 0 {
			continue
		}
		scriptGroups = append(scriptGroups, pacScriptGroup{
			DefaultProxy: defaultProxy,
			DirectNets:   toNetworkPairs(rules.DirectNetworks),
			DirectDoms:   toDomainMap(rules.DirectDomains),
			ProxyNets:    toNetworkPairs(rules.ProxyNetworks),
			ProxyDoms:    toDomainMap(rules.ProxyDomains),
		})
	}
	serverGroupsJSON, err := json.Marshal(scriptGroups)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "var proxy = %s;\r\n", proxyStr)
	b.WriteString("var direct = 'DIRECT';\r\n")
	fmt.Fprintf(&b, "var localDefaultAction = %s;\r\n", localDefaultJSON)
	fmt.Fprintf(&b, "var localDirectNetworks = %s;\r\n", localDirectNets)
	fmt.Fprintf(&b, "var localDirectDomains = %s;\r\n", localDirectDoms)
	fmt.Fprintf(&b, "var localProxyNetworks = %s;\r\n", localProxyNets)
	fmt.Fprintf(&b, "var localProxyDomains = %s;\r\n", localProxyDoms)
	fmt.Fprintf(&b, "var serverRuleGroups = %s;\r\n", serverGroupsJSON)
	b.WriteString(pacScriptTemplate)
	return b.String(), nil
}

func toNetworkPairs(nets []PACNetwork) [][2]string {
	pairs := make([][2]string, len(nets))
	for i, n := range nets {
		pairs[i] = [2]string{n.Network, n.Mask}
	}
	return pairs
}

func toDomainMap(domains []string) map[string]int {
	m := make(map[string]int, len(domains))
	for _, d := range domains {
		m[d] = 1
	}
	return m
}

const pacScriptTemplate = `var hasOwn = Object.prototype.hasOwnProperty;
var ipv4Pattern = /^[0-9]{1,3}(\.[0-9]{1,3}){3}$/;
var ipv6LoopbackOrLinkLocalPattern = /^(::1|(0+:){7}0*1)(%.*)?$|^fe[89ab][0-9a-f]:/i;

function isLoopbackHost(host) {
    if (!host) {
        return false;
    }
    var h = host;
    if (h.charAt(0) === '[' && h.charAt(h.length - 1) === ']') {
        h = h.substring(1, h.length - 1);
    }
    h = h.toLowerCase();
    if (h === 'localhost') {
        return true;
    }
    if (ipv4Pattern.test(h) && isInNet(h, '127.0.0.0', '255.0.0.0')) {
        return true;
    }
    if (h.indexOf(':') >= 0 && ipv6LoopbackOrLinkLocalPattern.test(h)) {
        return true;
    }
    return false;
}

function matchNetworks(host, networks) {
    if (!host || !ipv4Pattern.test(host)) {
        return false;
    }
    for (var i = 0; i < networks.length; i++) {
        if (isInNet(host, networks[i][0], networks[i][1])) {
            return true;
        }
    }
    return false;
}

function matchDomainMap(host, domainMap) {
    if (!host) {
        return false;
    }
    var h = host.toLowerCase();
    while (h.length > 0 && h.charAt(h.length - 1) === '.') {
        h = h.substring(0, h.length - 1);
    }
    while (h.length > 0) {
        if (hasOwn.call(domainMap, h)) {
            return true;
        }
        var idx = h.indexOf('.');
        if (idx < 0) {
            break;
        }
        h = h.substring(idx + 1);
    }
    return false;
}

function FindProxyForURL(url, host) {
    if (isLoopbackHost(host)) {
        return direct;
    }
    if (matchNetworks(host, localDirectNetworks) || matchDomainMap(host, localDirectDomains)) {
        return direct;
    }
    if (matchNetworks(host, localProxyNetworks) || matchDomainMap(host, localProxyDomains)) {
        return proxy;
    }
    var serverDefaultProxy = false;
    for (var i = 0; i < serverRuleGroups.length; i++) {
        var group = serverRuleGroups[i];
        if (matchNetworks(host, group.directNets) || matchDomainMap(host, group.directDoms)) {
            continue;
        }
        if (matchNetworks(host, group.proxyNets) || matchDomainMap(host, group.proxyDoms)) {
            return proxy;
        }
        if (group.defaultProxy) {
            serverDefaultProxy = true;
        }
    }
    if (localDefaultAction === 'proxy') {
        return proxy;
    }
    if (localDefaultAction === 'direct') {
        return direct;
    }
    return serverDefaultProxy ? proxy : direct;
}
`

func handleLocalHTTP(w io.Writer, req *http.Request, cfg ClientConfig) {
	path := req.URL.Path
	isSingleServerPAC := strings.HasPrefix(path, "/pac/server/") && len(path) > len("/pac/server/")
	if path != "/pac" && path != "/pac/local" && path != "/pac/server" && !isSingleServerPAC {
		WriteHTTP404(w)
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		const resp405 = "HTTP/1.1 405 Method Not Allowed\r\nAllow: GET, HEAD\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: 18\r\nConnection: close\r\n\r\nMethod Not Allowed"
		_, _ = io.WriteString(w, resp405)
		return
	}

	var (
		localRules PACRules
		groups     []ServerPACGroup
		err        error
	)
	proxyAddr := NormalizeLocalAddr(cfg.LocalAddr)

	switch {
	case path == "/pac":
		localRules, err = LoadPACFile(cfg.PACFile)
		if err != nil {
			log.Printf("read local pac file failed %s: %v", cfg.PACFile, err)
			writeHTTP500(w)
			return
		}
		groups = collectServerPACGroups(cfg)
	case path == "/pac/local":
		if strings.TrimSpace(cfg.PACFile) == "" {
			WriteHTTP404(w)
			return
		}
		if _, statErr := os.Stat(cfg.PACFile); errors.Is(statErr, os.ErrNotExist) {
			WriteHTTP404(w)
			return
		}
		localRules, err = LoadPACFile(cfg.PACFile)
		if err != nil {
			log.Printf("read local pac file failed %s: %v", cfg.PACFile, err)
			writeHTTP500(w)
			return
		}
	case path == "/pac/server":
		groups = collectServerPACGroups(cfg)
	case isSingleServerPAC:
		if cfg.Manager == nil {
			WriteHTTP404(w)
			return
		}
		serverName := strings.TrimPrefix(path, "/pac/server/")
		rules, found := cfg.Manager.ServerPACByName(serverName)
		if !found {
			WriteHTTP404(w)
			return
		}
		groups = []ServerPACGroup{{Name: serverName, Rules: rules}}
	}

	body, err := renderMultiPACScript(localRules, groups, proxyAddr)
	if err != nil {
		log.Printf("render pac script failed: %v", err)
		writeHTTP500(w)
		return
	}

	header := fmt.Sprintf(
		"HTTP/1.1 200 OK\r\nContent-Type: application/x-ns-proxy-autoconfig; charset=utf-8\r\nCache-Control: no-cache\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		len(body),
	)
	if _, err := io.WriteString(w, header); err != nil {
		return
	}
	if req.Method == http.MethodGet {
		_, _ = io.WriteString(w, body)
	}
}

func writeHTTP500(w io.Writer) {
	const resp500 = "HTTP/1.1 500 Internal Server Error\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: 21\r\nConnection: close\r\n\r\nInternal Server Error"
	_, _ = io.WriteString(w, resp500)
}
