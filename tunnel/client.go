package tunnel

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	socks4Version            = 4
	socks5Version            = 5
	cmdConnect               = 1
	atypIPv4                 = 1
	atypDomainName           = 3
	atypIPv6                 = 4
	socks4ReplyGranted       = 90
	socks4ReplyRejected      = 91
	socks5ReplySucceeded      = 0
	socks5ReplyRefused        = 5
	socks5ReplyCmdNotSupported = 7
	maxSocks4StringLen        = 255
)

// HandleMixedProxy 在单端口同时处理 SOCKS4/SOCKS4a、SOCKS5、HTTP/HTTPS 代理与本地 PAC 请求。
// HandleMixedProxy handles SOCKS4/SOCKS4a, SOCKS5, HTTP/HTTPS proxy, and local PAC requests on a single port.
func HandleMixedProxy(conn net.Conn, cfg ClientConfig) {
	defer conn.Close()

	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		return
	}

	if first[0] == socks4Version {
		target, err := readSocks4Request(br, conn)
		if err != nil {
			log.Printf("socks4 handshake failed: %v", err)
			return
		}
		remoteConn, err := dialTarget(target, cfg, true)
		if err != nil {
			log.Printf("%v", err)
			_ = replySocks4(conn, socks4ReplyRejected)
			return
		}
		defer remoteConn.Close()

		if err := replySocks4(conn, socks4ReplyGranted); err != nil {
			return
		}
		if err := Relay(remoteConn, NewBufConn(conn, br)); err != nil {
			log.Printf("relay error: %v", err)
		}
		return
	}

	if first[0] == socks5Version {
		bufConn := NewBufConn(conn, br)
		target, err := readSocks5Request(bufConn)
		if err != nil {
			log.Printf("socks5 handshake failed: %v", err)
			return
		}
		remoteConn, err := dialTarget(target, cfg, true)
		if err != nil {
			log.Printf("%v", err)
			_ = replySocks5(bufConn, socks5ReplyRefused)
			return
		}
		defer remoteConn.Close()

		if err := replySocks5(bufConn, socks5ReplySucceeded); err != nil {
			return
		}
		if err := Relay(remoteConn, bufConn); err != nil {
			log.Printf("relay error: %v", err)
		}
		return
	}

	handleHTTPProxy(conn, br, cfg)
}

func ForwardTarget(conn net.Conn, target string, cfg ClientConfig) {
	forwardTarget(conn, target, cfg, true)
}

// ForwardRedirTarget 转发透明代理捕获的连接，仅允许路由至在线服务端。
// ForwardRedirTarget forwards connections captured by transparent proxy, routing only to online servers.
func ForwardRedirTarget(conn net.Conn, target string, cfg ClientConfig) {
	forwardTarget(conn, target, cfg, false)
}

// ForwardStaticTarget 将本地静态端口转发连接通过隧道转往目标地址，不受本地直连与回环限制。
// ForwardStaticTarget forwards a static port-forward connection through the tunnel to target, bypassing local direct and loopback restrictions.
func ForwardStaticTarget(conn net.Conn, target string, serverName string, cfg ClientConfig) {
	if cfg.Manager == nil {
		log.Printf("no available server for forward target %s", target)
		return
	}
	node := cfg.Manager.ResolveForward(target, serverName)
	if node == nil {
		if serverName != "" {
			log.Printf("server [%s] unavailable for forward target %s", serverName, target)
		} else {
			log.Printf("no available server for forward target %s", target)
		}
		return
	}
	remoteConn, err := dialServerTunnel(target, node, cfg.Manager)
	if err != nil {
		log.Printf("%v", err)
		return
	}
	defer remoteConn.Close()

	if err := Relay(remoteConn, conn); err != nil {
		log.Printf("relay error: %v", err)
	}
}

func forwardTarget(conn net.Conn, target string, cfg ClientConfig, allowDirect bool) {
	remoteConn, err := dialTarget(target, cfg, allowDirect)
	if err != nil {
		log.Printf("%v", err)
		return
	}
	defer remoteConn.Close()

	if err := Relay(remoteConn, conn); err != nil {
		log.Printf("relay error: %v", err)
	}
}

func handleHTTPProxy(conn net.Conn, br *bufio.Reader, cfg ClientConfig) {
	req, err := http.ReadRequest(br)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			log.Printf("read HTTP proxy request failed: %v", err)
		}
		return
	}
	defer req.Body.Close()

	if req.Method == http.MethodConnect {
		target := normalizeHostPort(req.Host, "443")
		if target == "" {
			_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n")
			return
		}

		remoteConn, err := dialTarget(target, cfg, true)
		if err != nil {
			log.Printf("%v", err)
			_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
			return
		}
		defer remoteConn.Close()

		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}

		if err := Relay(remoteConn, NewBufConn(conn, br)); err != nil {
			log.Printf("relay error: %v", err)
		}
		return
	}

	if !req.URL.IsAbs() && req.URL.Host == "" {
		handleLocalHTTP(conn, req, cfg)
		return
	}

	host := req.URL.Host
	target := normalizeHostPort(host, "80")
	if target == "" {
		_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n")
		return
	}

	remoteConn, err := dialTarget(target, cfg, true)
	if err != nil {
		log.Printf("%v", err)
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
		return
	}
	defer remoteConn.Close()

	req.RequestURI = ""
	req.Host = host
	req.URL.Scheme = ""
	req.URL.Host = ""
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authenticate")
	req.Header.Del("Proxy-Authorization")
	req.Header.Set("Connection", "close")
	req.Close = true

	if err := req.Write(remoteConn); err != nil {
		log.Printf("write HTTP request failed: %v", err)
		return
	}

	if err := Relay(remoteConn, NewBufConn(conn, br)); err != nil {
		log.Printf("relay error: %v", err)
	}
}

func dialTarget(target string, cfg ClientConfig, allowDirect bool) (net.Conn, error) {
	if cfg.Manager == nil {
		return nil, fmt.Errorf("no available server for target %s", target)
	}
	action, node := cfg.Manager.Resolve(target, allowDirect)
	switch action {
	case RouteDirect:
		return dialDirect(target)
	case RouteProxy:
		return dialServerTunnel(target, node, cfg.Manager)
	default:
		return nil, fmt.Errorf("no available server for target %s", target)
	}
}

func dialDirect(target string) (net.Conn, error) {
	dialer := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: defaultKeepAlive,
	}
	conn, err := dialer.Dial("tcp", target)
	if err != nil {
		return nil, fmt.Errorf("direct dial failed %s: %w", target, err)
	}
	return conn, nil
}

func dialServerTunnel(target string, node *ServerNode, mgr *ServerManager) (net.Conn, error) {
	if node == nil {
		return nil, fmt.Errorf("no available server for target %s", target)
	}
	tlsConn, err := ConnectServerWithTLSAndSNI(node.Profile.ServerAddr, node.Profile.TLSServerName(), node.Profile.TLSVerify)
	if err != nil {
		wrapped := fmt.Errorf("connect server failed [%s] %s: %w", node.Profile.Name, node.Profile.ServerAddr, err)
		mgr.RecordFailure(node, wrapped)
		return nil, wrapped
	}

	if err := writeConnectRequest(tlsConn, target, node.Profile.Token); err != nil {
		_ = tlsConn.Close()
		return nil, err
	}

	br, serverOK, tunnelErr, err := readServerConnectResponse(tlsConn, target)
	if err != nil {
		_ = tlsConn.Close()
		if tunnelErr != nil {
			mgr.RecordFailure(node, tunnelErr)
		} else if serverOK {
			mgr.RecordSuccess(node)
		}
		return nil, err
	}
	mgr.RecordSuccess(node)
	return NewBufConn(tlsConn, br), nil
}

// readServerConnectResponse 同步读取服务端对 CONNECT 的响应头，并区分隧道层错误与目标不可达错误。
// readServerConnectResponse synchronously reads the server's CONNECT response headers and distinguishes tunnel errors from unreachable targets.
func readServerConnectResponse(conn net.Conn, target string) (br *bufio.Reader, serverOK bool, tunnelErr error, err error) {
	_ = conn.SetReadDeadline(time.Now().Add(connectResponseTimeout))
	br = bufio.NewReader(conn)
	resp, readErr := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	_ = conn.SetReadDeadline(time.Time{})
	if readErr != nil {
		wrapped := fmt.Errorf("read server response failed: %w", readErr)
		if errors.Is(readErr, os.ErrDeadlineExceeded) {
			return nil, false, wrapped, wrapped
		}
		return nil, false, nil, wrapped
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusBadGateway {
		return nil, true, nil, fmt.Errorf("server failed to connect target %s: HTTP %d", target, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		wrapped := fmt.Errorf("%w %s: HTTP %d", ErrServerRejected, target, resp.StatusCode)
		return nil, false, wrapped, wrapped
	}
	return br, true, nil, nil
}

func writeConnectRequest(conn net.Conn, target, token string) error {
	ts := time.Now().Unix()
	authKey := GetAuthKey(token, ts)
	reqStr := fmt.Sprintf(
		"CONNECT %s HTTP/1.1\r\nHost: %s\r\nX-Timestamp: %d\r\nX-Auth: %s\r\n\r\n",
		target, target, ts, authKey,
	)
	if _, err := io.WriteString(conn, reqStr); err != nil {
		return fmt.Errorf("send CONNECT request failed: %w", err)
	}
	return nil
}

func normalizeHostPort(host, defaultPort string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		if p == "" {
			return net.JoinHostPort(h, defaultPort)
		}
		return host
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), defaultPort)
}

func readSocks5Request(rw io.ReadWriter) (string, error) {
	header := make([]byte, 3)
	if _, err := io.ReadFull(rw, header[:2]); err != nil {
		return "", err
	}
	if header[0] != socks5Version {
		return "", errors.New("unsupported SOCKS5 version")
	}

	methods := make([]byte, header[1])
	if _, err := io.ReadFull(rw, methods); err != nil {
		return "", err
	}
	if _, err := rw.Write([]byte{socks5Version, 0}); err != nil {
		return "", err
	}

	if _, err := io.ReadFull(rw, header[:3]); err != nil {
		return "", err
	}
	cmd := header[1]
	target, err := readSocks5Addr(rw)
	if err != nil {
		return "", err
	}

	if cmd != cmdConnect {
		_ = replySocks5(rw, socks5ReplyCmdNotSupported)
		return "", errors.New("SOCKS5 command not supported")
	}
	return target, nil
}

func replySocks5(w io.Writer, replyCode byte) error {
	_, err := w.Write([]byte{socks5Version, replyCode, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

func readSocks5Addr(r io.Reader) (string, error) {
	var atyp [1]byte
	if _, err := io.ReadFull(r, atyp[:]); err != nil {
		return "", err
	}

	var host string
	switch atyp[0] {
	case atypIPv4:
		var buf [net.IPv4len]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return "", err
		}
		host = net.IP(buf[:]).String()
	case atypDomainName:
		var lenBuf [1]byte
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return "", err
		}
		buf := make([]byte, lenBuf[0])
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		host = string(buf)
	case atypIPv6:
		var buf [net.IPv6len]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return "", err
		}
		host = net.IP(buf[:]).String()
	default:
		return "", errors.New("address type not supported")
	}

	var portBuf [2]byte
	if _, err := io.ReadFull(r, portBuf[:]); err != nil {
		return "", err
	}
	port := strconv.Itoa((int(portBuf[0]) << 8) | int(portBuf[1]))
	return net.JoinHostPort(host, port), nil
}

func readSocks4Request(br *bufio.Reader, w io.Writer) (string, error) {
	var header [8]byte
	if _, err := io.ReadFull(br, header[:]); err != nil {
		return "", err
	}
	if header[0] != socks4Version {
		return "", errors.New("unsupported SOCKS4 version")
	}

	cmd := header[1]
	port := (int(header[2]) << 8) | int(header[3])

	if _, err := readSocks4String(br, maxSocks4StringLen); err != nil {
		return "", err
	}

	var host string
	if header[4] == 0 && header[5] == 0 && header[6] == 0 && header[7] != 0 {
		domain, err := readSocks4String(br, maxSocks4StringLen)
		if err != nil {
			return "", err
		}
		host = domain
	} else {
		host = net.IP(header[4:8]).String()
	}

	if cmd != cmdConnect {
		_ = replySocks4(w, socks4ReplyRejected)
		return "", errors.New("SOCKS4 command not supported")
	}
	if port == 0 || host == "" {
		_ = replySocks4(w, socks4ReplyRejected)
		return "", errors.New("invalid SOCKS4 target address")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func replySocks4(w io.Writer, replyCode byte) error {
	_, err := w.Write([]byte{0, replyCode, 0, 0, 0, 0, 0, 0})
	return err
}

func readSocks4String(br *bufio.Reader, maxLen int) (string, error) {
	buf := make([]byte, 0, 32)
	for {
		b, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		if b == 0 {
			return string(buf), nil
		}
		if len(buf) >= maxLen {
			return "", errors.New("SOCKS4 string field too long")
		}
		buf = append(buf, b)
	}
}

