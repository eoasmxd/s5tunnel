package tunnel

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultFailThreshold = 10
	DefaultProbeInterval = 5 * time.Minute
	minProbeInterval     = 10 * time.Second
)

type ServerProfile struct {
	Name       string
	ServerAddr string
	ServerSNI  string
	Token      string
	TLSVerify  bool
	Priority   int
	Order      int
}

// TLSServerName 返回连接服务端时使用的 TLS SNI 主机名。
// TLSServerName returns the TLS SNI hostname used when connecting to the server.
func (profile ServerProfile) TLSServerName() string {
	if profile.ServerSNI != "" {
		return profile.ServerSNI
	}
	host, _, err := net.SplitHostPort(profile.ServerAddr)
	if err == nil {
		return host
	}
	return profile.ServerAddr
}

type ForwardRule struct {
	Name       string
	LocalAddr  string
	RemoteAddr string
	ServerName string
}

type ClientConfig struct {
	LocalAddr string
	RedirAddr string
	PACFile   string
	Forwards  []ForwardRule
	Manager   *ServerManager
}

// ServerForwardRule 服务端单端口静态 SNI 转发规则。
// ServerForwardRule holds a server-side static SNI forwarding rule on the common listen port.
type ServerForwardRule struct {
	Name       string
	BindSNIs   []string
	TargetAddr string
}

type ServerConfig struct {
	BindAddr    string
	BindSNIs    []string
	Token       string
	TLSCertFile string
	TLSKeyFile  string
	PACFile     string
	Forwards    []ServerForwardRule
}

func LoadClientConfig(path string) (ClientConfig, error) {
	sections, err := parseIniSections(path)
	if err != nil {
		return ClientConfig{}, err
	}

	var (
		common          map[string]string
		serverSections  []iniSection
		forwardSections []iniSection
		seenServers     = make(map[string]struct{})
		seenForwards    = make(map[string]struct{})
	)
	for _, sec := range sections {
		if sec.Name == "common" {
			common = sec.Values
			continue
		}
		if strings.HasPrefix(sec.Name, "server.") {
			serverName := strings.TrimSpace(sec.Name[len("server."):])
			if serverName == "" || strings.ContainsAny(serverName, "/ \t") {
				return ClientConfig{}, fmt.Errorf("invalid server section name [%s]", sec.Name)
			}
			if _, exists := seenServers[serverName]; exists {
				return ClientConfig{}, fmt.Errorf("duplicate server name %q", serverName)
			}
			seenServers[serverName] = struct{}{}
			serverSections = append(serverSections, iniSection{Name: serverName, Values: sec.Values})
			continue
		}
		if strings.HasPrefix(sec.Name, "forward.") {
			forwardName := strings.TrimSpace(sec.Name[len("forward."):])
			if forwardName == "" || strings.ContainsAny(forwardName, "/ \t") {
				return ClientConfig{}, fmt.Errorf("invalid forward section name [%s]", sec.Name)
			}
			if _, exists := seenForwards[forwardName]; exists {
				return ClientConfig{}, fmt.Errorf("duplicate forward name %q", forwardName)
			}
			seenForwards[forwardName] = struct{}{}
			forwardSections = append(forwardSections, iniSection{Name: forwardName, Values: sec.Values})
			continue
		}
		return ClientConfig{}, fmt.Errorf("unsupported section [%s]", sec.Name)
	}
	if common == nil {
		return ClientConfig{}, errors.New("missing [common] section")
	}

	localAddr, err := parseOptionalListenAddr("local_addr", "local_port", common["local_addr"], common["local_port"], "127.0.0.1")
	if err != nil {
		return ClientConfig{}, err
	}
	redirAddr, err := parseOptionalListenAddr("redir_addr", "redir_port", common["redir_addr"], common["redir_port"], "0.0.0.0")
	if err != nil {
		return ClientConfig{}, err
	}

	failThreshold, err := parseFailThreshold(common["fail_threshold"])
	if err != nil {
		return ClientConfig{}, err
	}
	probeInterval, err := parseProbeInterval(common["probe_interval"])
	if err != nil {
		return ClientConfig{}, err
	}

	var servers []ServerProfile
	if strings.TrimSpace(common["server_addr"]) != "" {
		if _, exists := seenServers["default"]; exists {
			return ClientConfig{}, fmt.Errorf("duplicate server name %q", "default")
		}
		profile, err := parseServerProfile("default", common, 0)
		if err != nil {
			return ClientConfig{}, err
		}
		servers = append(servers, profile)
	}
	for _, sec := range serverSections {
		profile, err := parseServerProfile(sec.Name, sec.Values, len(servers))
		if err != nil {
			return ClientConfig{}, err
		}
		servers = append(servers, profile)
	}
	if len(servers) == 0 {
		profile, err := parseServerProfile("default", common, 0)
		if err != nil {
			return ClientConfig{}, err
		}
		servers = []ServerProfile{profile}
	}

	serverNames := make(map[string]struct{}, len(servers))
	for _, srv := range servers {
		serverNames[srv.Name] = struct{}{}
	}

	forwards := make([]ForwardRule, 0, len(forwardSections))
	for _, sec := range forwardSections {
		rule, err := parseForwardRule(sec.Name, sec.Values)
		if err != nil {
			return ClientConfig{}, err
		}
		if rule.ServerName != "" {
			if _, ok := serverNames[rule.ServerName]; !ok {
				return ClientConfig{}, fmt.Errorf("unknown server %q in [forward.%s]", rule.ServerName, rule.Name)
			}
		}
		forwards = append(forwards, rule)
	}

	pacFile := filepath.Join(filepath.Dir(path), "pac.ini")
	cfg := ClientConfig{
		LocalAddr: localAddr,
		RedirAddr: redirAddr,
		PACFile:   pacFile,
		Forwards:  forwards,
		Manager:   NewServerManager(servers, pacFile, failThreshold, probeInterval),
	}
	if cfg.LocalAddr == "" && cfg.RedirAddr == "" && len(cfg.Forwards) == 0 {
		cfg.LocalAddr = "127.0.0.1:1080"
	}
	if err := ValidateClientListenAddrs(cfg); err != nil {
		return ClientConfig{}, err
	}
	return cfg, nil
}

func parseForwardRule(name string, values map[string]string) (ForwardRule, error) {
	section := "forward." + name
	localHost, err := validateHostOnly("local_addr", "local_port", values["local_addr"])
	if err != nil {
		return ForwardRule{}, fmt.Errorf("in [%s]: %w", section, err)
	}
	if localHost == "" {
		localHost = "127.0.0.1"
	}
	localPort, err := parseMandatoryPort(section, "local_port", values["local_port"])
	if err != nil {
		return ForwardRule{}, err
	}

	remoteHost, err := validateHostOnly("remote_addr", "remote_port", values["remote_addr"])
	if err != nil {
		return ForwardRule{}, fmt.Errorf("in [%s]: %w", section, err)
	}
	if remoteHost == "" {
		return ForwardRule{}, fmt.Errorf("remote_addr cannot be empty in [%s]", section)
	}
	remotePort, err := parseMandatoryPort(section, "remote_port", values["remote_port"])
	if err != nil {
		return ForwardRule{}, err
	}

	return ForwardRule{
		Name:       name,
		LocalAddr:  net.JoinHostPort(localHost, strconv.Itoa(localPort)),
		RemoteAddr: net.JoinHostPort(remoteHost, strconv.Itoa(remotePort)),
		ServerName: strings.TrimSpace(values["server"]),
	}, nil
}

func parseMandatoryPort(section, key, raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("%s cannot be empty in [%s]", key, section)
	}
	port, err := strconv.Atoi(trimmed)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid %s in [%s]: %s", key, section, raw)
	}
	return port, nil
}

// ValidateClientListenAddrs 校验本地代理、透明代理与各静态转发规则的监听地址互不冲突。
// ValidateClientListenAddrs verifies that local proxy, transparent proxy, and static forward listen addresses do not conflict.
func ValidateClientListenAddrs(cfg ClientConfig) error {
	used := make(map[string]string)
	register := func(addr, owner string) error {
		if addr == "" {
			return nil
		}
		if prev, exists := used[addr]; exists {
			return fmt.Errorf("duplicate listen address %s between %s and %s", addr, prev, owner)
		}
		used[addr] = owner
		return nil
	}

	if err := register(cfg.LocalAddr, "local_addr"); err != nil {
		return err
	}
	if err := register(cfg.RedirAddr, "redir_addr"); err != nil {
		return err
	}
	for _, rule := range cfg.Forwards {
		if err := register(rule.LocalAddr, fmt.Sprintf("[forward.%s]", rule.Name)); err != nil {
			return err
		}
	}
	return nil
}

func parseServerProfile(name string, values map[string]string, order int) (ServerProfile, error) {
	serverHost, err := validateHostOnly("server_addr", "server_port", values["server_addr"])
	if err != nil {
		return ServerProfile{}, err
	}
	if serverHost == "" {
		return ServerProfile{}, fmt.Errorf("server_addr cannot be empty in [%s]", name)
	}
	serverPort, err := parseRequiredPort("server_port", values["server_port"], 3017)
	if err != nil {
		return ServerProfile{}, err
	}

	tlsVerify := false
	if raw := strings.TrimSpace(values["tls_verify"]); raw != "" {
		verified, err := strconv.ParseBool(raw)
		if err != nil {
			return ServerProfile{}, fmt.Errorf("invalid tls_verify in [%s]: %s", name, raw)
		}
		tlsVerify = verified
	}

	priority := 0
	if raw := strings.TrimSpace(values["priority"]); raw != "" {
		parsedPriority, err := strconv.Atoi(raw)
		if err != nil {
			return ServerProfile{}, fmt.Errorf("invalid priority in [%s]: %s", name, raw)
		}
		priority = parsedPriority
	}

	var serverSNI string
	if rawSNI := strings.TrimSpace(values["server_sni"]); rawSNI != "" {
		normalizedSNI, err := NormalizeExactSNI(rawSNI)
		if err != nil {
			return ServerProfile{}, fmt.Errorf("invalid server_sni in [%s]: %w", name, err)
		}
		serverSNI = normalizedSNI
	}

	return ServerProfile{
		Name:       name,
		ServerAddr: net.JoinHostPort(serverHost, strconv.Itoa(serverPort)),
		ServerSNI:  serverSNI,
		Token:      values["token"],
		TLSVerify:  tlsVerify,
		Priority:   priority,
		Order:      order,
	}, nil
}

func parseFailThreshold(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultFailThreshold, nil
	}
	threshold, err := strconv.Atoi(raw)
	if err != nil || threshold < 1 {
		return 0, fmt.Errorf("invalid fail_threshold: %s", raw)
	}
	return threshold, nil
}

func parseProbeInterval(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultProbeInterval, nil
	}
	var interval time.Duration
	if secs, err := strconv.Atoi(raw); err == nil {
		interval = time.Duration(secs) * time.Second
	} else {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return 0, fmt.Errorf("invalid probe_interval: %s", raw)
		}
		interval = parsed
	}
	if interval < minProbeInterval {
		return 0, fmt.Errorf("probe_interval must be at least %s: %s", minProbeInterval, raw)
	}
	return interval, nil
}

// NormalizeLocalAddr 将通配监听地址转换为本机可连接地址。
func NormalizeLocalAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "127.0.0.1:1080"
	}
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "127.0.0.1" + addr[len("0.0.0.0"):]
	}
	if strings.HasPrefix(addr, "[::]:") {
		return "[::1]" + addr[len("[::]"):]
	}
	return addr
}

func LoadServerConfig(path string) (ServerConfig, error) {
	sections, err := parseIniSections(path)
	if err != nil {
		return ServerConfig{}, err
	}

	var (
		common          map[string]string
		forwardSections []iniSection
		seenForwards    = make(map[string]struct{})
	)
	for _, sec := range sections {
		if sec.Name == "common" {
			common = sec.Values
			continue
		}
		if strings.HasPrefix(sec.Name, "forward.") {
			forwardName := strings.TrimSpace(sec.Name[len("forward."):])
			if forwardName == "" || strings.ContainsAny(forwardName, "/ \t") {
				return ServerConfig{}, fmt.Errorf("invalid forward section name [%s]", sec.Name)
			}
			if _, exists := seenForwards[forwardName]; exists {
				return ServerConfig{}, fmt.Errorf("duplicate forward name %q", forwardName)
			}
			seenForwards[forwardName] = struct{}{}
			forwardSections = append(forwardSections, iniSection{Name: forwardName, Values: sec.Values})
			continue
		}
		return ServerConfig{}, fmt.Errorf("unsupported section [%s]", sec.Name)
	}
	if common == nil {
		return ServerConfig{}, errors.New("missing [common] section")
	}

	bindHost, err := validateHostOnly("bind_addr", "bind_port", common["bind_addr"])
	if err != nil {
		return ServerConfig{}, err
	}
	if bindHost == "" {
		bindHost = "0.0.0.0"
	}
	bindPort, err := parseRequiredPort("bind_port", common["bind_port"], 3017)
	if err != nil {
		return ServerConfig{}, err
	}
	bindSNIs, err := ParseSNIList(common["bind_sni"])
	if err != nil {
		return ServerConfig{}, fmt.Errorf("invalid bind_sni in [common]: %w", err)
	}

	forwards := make([]ServerForwardRule, 0, len(forwardSections))
	for _, sec := range forwardSections {
		rule, parseErr := parseServerForwardRule(sec.Name, sec.Values)
		if parseErr != nil {
			return ServerConfig{}, parseErr
		}
		forwards = append(forwards, rule)
	}

	cfg := ServerConfig{
		BindAddr:    net.JoinHostPort(bindHost, strconv.Itoa(bindPort)),
		BindSNIs:    bindSNIs,
		Token:       common["token"],
		TLSCertFile: common["tls_cert_file"],
		TLSKeyFile:  common["tls_key_file"],
		PACFile:     filepath.Join(filepath.Dir(path), "pac.ini"),
		Forwards:    forwards,
	}
	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return ServerConfig{}, errors.New("tls_cert_file and tls_key_file must be set together")
	}
	return cfg, nil
}

func parseServerForwardRule(forwardName string, values map[string]string) (ServerForwardRule, error) {
	section := "forward." + forwardName
	bindSNIs, err := ParseSNIList(values["bind_sni"])
	if err != nil {
		return ServerForwardRule{}, fmt.Errorf("invalid bind_sni in [%s]: %w", section, err)
	}

	targetHost, err := validateHostOnly("target_addr", "target_port", values["target_addr"])
	if err != nil {
		return ServerForwardRule{}, fmt.Errorf("in [%s]: %w", section, err)
	}
	if targetHost == "" {
		targetHost = "127.0.0.1"
	}
	targetPort, err := parseMandatoryPort(section, "target_port", values["target_port"])
	if err != nil {
		return ServerForwardRule{}, err
	}

	return ServerForwardRule{
		Name:       forwardName,
		BindSNIs:   bindSNIs,
		TargetAddr: net.JoinHostPort(targetHost, strconv.Itoa(targetPort)),
	}, nil
}

func validateHostOnly(addrKey, portKey, raw string) (string, error) {
	host := strings.TrimSpace(raw)
	if host == "" {
		return "", nil
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		inner := host[1 : len(host)-1]
		if net.ParseIP(inner) != nil {
			return inner, nil
		}
	}
	if net.ParseIP(host) != nil {
		return host, nil
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return "", fmt.Errorf("%s should not include port; use %s instead", addrKey, portKey)
	}
	return host, nil
}

func parseRequiredPort(key, raw string, defaultPort int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultPort, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid %s: %s", key, raw)
	}
	return port, nil
}

func parseOptionalListenAddr(addrKey, portKey, rawAddr, rawPort, defaultHost string) (string, error) {
	host, err := validateHostOnly(addrKey, portKey, rawAddr)
	if err != nil {
		return "", err
	}
	rawPort = strings.TrimSpace(rawPort)
	if rawPort == "" {
		if host != "" {
			return "", fmt.Errorf("%s must be set when %s is specified", portKey, addrKey)
		}
		return "", nil
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 0 || port > 65535 {
		return "", fmt.Errorf("invalid %s: %s", portKey, rawPort)
	}
	if port == 0 {
		return "", nil
	}
	if host == "" {
		host = defaultHost
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

type iniSection struct {
	Name   string
	Values map[string]string
}

func parseIniSections(path string) ([]iniSection, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var (
		sections     []iniSection
		seenSections = make(map[string]struct{})
		currentIndex = -1
	)

	scanner := bufio.NewScanner(strings.NewReader(string(b)))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				return nil, fmt.Errorf("empty section name at line %d", lineNum)
			}
			if _, exists := seenSections[name]; exists {
				return nil, fmt.Errorf("duplicate section [%s] at line %d", name, lineNum)
			}
			seenSections[name] = struct{}{}
			sections = append(sections, iniSection{
				Name:   name,
				Values: make(map[string]string),
			})
			currentIndex = len(sections) - 1
			continue
		}
		if currentIndex < 0 {
			return nil, fmt.Errorf("key outside section at line %d", lineNum)
		}
		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			return nil, fmt.Errorf("invalid ini syntax at line %d", lineNum)
		}
		key := strings.TrimSpace(line[:idx])
		val := stripInlineComment(strings.TrimSpace(line[idx+1:]))
		sections[currentIndex].Values[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return sections, nil
}

func parseCommonIni(path string) (map[string]string, error) {
	sections, err := parseIniSections(path)
	if err != nil {
		return nil, err
	}
	for _, sec := range sections {
		if sec.Name == "common" {
			return sec.Values, nil
		}
	}
	return nil, errors.New("missing [common] section")
}

func stripInlineComment(s string) string {
	for i := 0; i < len(s); i++ {
		if (s[i] == '#' || s[i] == ';') && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}
