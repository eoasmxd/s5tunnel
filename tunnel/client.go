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
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	socks4Version       = 4
	socks5Version       = 5
	cmdConnect          = 1
	atypIPv4            = 1
	atypDomainName      = 3
	atypIPv6            = 4
	socks4ReplyGranted  = 90
	socks4ReplyRejected = 91
	maxSocks4StringLen  = 255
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
		target, err := socks4Handshake(br, conn)
		if err != nil {
			log.Printf("socks4 handshake failed: %v", err)
			return
		}
		ForwardTarget(NewBufConn(conn, br), target, cfg)
		return
	}

	if first[0] == socks5Version {
		bufConn := NewBufConn(conn, br)
		target, err := socks5Handshake(bufConn)
		if err != nil {
			log.Printf("socks5 handshake failed: %v", err)
			return
		}
		ForwardTarget(bufConn, target, cfg)
		return
	}

	handleHTTPProxy(conn, br, cfg)
}

func ForwardTarget(conn net.Conn, target string, cfg ClientConfig) {
	tlsConn, err := dialTunnel(target, cfg)
	if err != nil {
		log.Printf("%v", err)
		return
	}
	defer tlsConn.Close()

	if err := Relay(tlsConn, conn); err != nil {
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

		tlsConn, err := dialTunnel(target, cfg)
		if err != nil {
			log.Printf("%v", err)
			_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
			return
		}
		defer tlsConn.Close()

		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}

		if err := Relay(tlsConn, NewBufConn(conn, br)); err != nil {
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

	tlsConn, err := dialTunnel(target, cfg)
	if err != nil {
		log.Printf("%v", err)
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
		return
	}
	defer tlsConn.Close()

	req.RequestURI = ""
	req.Host = host
	req.URL.Scheme = ""
	req.URL.Host = ""
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authenticate")
	req.Header.Del("Proxy-Authorization")
	req.Header.Set("Connection", "close")
	req.Close = true

	if err := req.Write(tlsConn); err != nil {
		log.Printf("write HTTP request failed: %v", err)
		return
	}

	if err := Relay(tlsConn, NewBufConn(conn, br)); err != nil {
		log.Printf("relay error: %v", err)
	}
}

var (
	errTunnelHandshakeEOF     = errors.New("tunnel closed before connect response")
	errTunnelHandshakeTimeout = errors.New("tunnel connect response timeout")
)

const (
	winErrNetnameDeleted = syscall.Errno(64)
	wsaeNetReset         = syscall.Errno(10052)
	wsaeConnAborted      = syscall.Errno(10053)
	wsaeConnReset        = syscall.Errno(10054)
	wsaeShutdown         = syscall.Errno(10058)
)

func isStalePooledReadErr(err error) bool {
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.ENETRESET) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}
	if runtime.GOOS == "windows" {
		return errors.Is(err, wsaeConnReset) ||
			errors.Is(err, wsaeConnAborted) ||
			errors.Is(err, wsaeNetReset) ||
			errors.Is(err, wsaeShutdown) ||
			errors.Is(err, winErrNetnameDeleted)
	}
	return false
}

// readConnectResponse 同步读取并校验服务端对 CONNECT 的响应头，返回包装了剩余预读字节的缓冲读取器。
// readConnectResponse synchronously reads and validates the server CONNECT response header, returning a buffered reader with any prefetched bytes.
func readConnectResponse(conn net.Conn, target string, cfg ClientConfig, pool *serverConnPool, fromPool bool, pooledAt time.Time) (*bufio.Reader, error) {
	timeout := connectResponseTimeout
	if fromPool {
		timeout = pooledConnectResponseTimeout
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		if isStalePooledReadErr(err) {
			if fromPool && pool != nil {
				pool.discardOlderThan(pooledAt)
			}
			return nil, fmt.Errorf("read server response failed (%w): %w", errTunnelHandshakeEOF, err)
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			if fromPool && pool != nil {
				pool.discardOlderThan(pooledAt)
			}
			wrapped := fmt.Errorf("read server response failed (%w): %w", errTunnelHandshakeTimeout, err)
			if !fromPool {
				reportTunnelStatus(cfg, wrapped)
			}
			return nil, wrapped
		}
		return nil, fmt.Errorf("read server response failed: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusBadGateway {
		if pool != nil {
			pool.markVerified()
		}
		reportTunnelStatus(cfg, nil)
		return nil, fmt.Errorf("server failed to connect target %s: HTTP %d", target, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		if pool != nil {
			pool.handleAuthRejected()
		}
		wrapped := fmt.Errorf("%w %s: HTTP %d", ErrServerRejected, target, resp.StatusCode)
		reportTunnelStatus(cfg, wrapped)
		return nil, wrapped
	}
	if pool != nil {
		pool.markVerified()
	}
	reportTunnelStatus(cfg, nil)
	return br, nil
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

func dialTunnelFresh(target string, cfg ClientConfig, pool *serverConnPool) (net.Conn, error) {
	tlsConn, err := ConnectServerWithTLS(cfg.ServerAddr, cfg.TLSVerify)
	if err != nil {
		if pool != nil {
			pool.recordDialFailure()
		}
		wrapped := fmt.Errorf("connect server failed %s: %w", cfg.ServerAddr, err)
		reportTunnelStatus(cfg, wrapped)
		return nil, wrapped
	}

	if err := writeConnectRequest(tlsConn, target, cfg.Token); err != nil {
		_ = tlsConn.Close()
		return nil, err
	}

	br, err := readConnectResponse(tlsConn, target, cfg, pool, false, time.Time{})
	if err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	return NewBufConn(tlsConn, br), nil
}

func dialTunnel(target string, cfg ClientConfig) (net.Conn, error) {
	pool := getServerConnPool(cfg.ServerAddr, cfg.TLSVerify)
	tlsConn, pooledAt, fromPool, err := pool.acquire()
	if err != nil {
		wrapped := fmt.Errorf("connect server failed %s: %w", cfg.ServerAddr, err)
		reportTunnelStatus(cfg, wrapped)
		return nil, wrapped
	}

	if err := writeConnectRequest(tlsConn, target, cfg.Token); err != nil {
		_ = tlsConn.Close()
		if fromPool {
			pool.discardOlderThan(pooledAt)
			return dialTunnelFresh(target, cfg, pool)
		}
		return nil, err
	}

	br, err := readConnectResponse(tlsConn, target, cfg, pool, fromPool, pooledAt)
	if err != nil {
		_ = tlsConn.Close()
		if fromPool && (errors.Is(err, errTunnelHandshakeEOF) || errors.Is(err, errTunnelHandshakeTimeout)) {
			return dialTunnelFresh(target, cfg, pool)
		}
		return nil, err
	}
	return NewBufConn(tlsConn, br), nil
}

func reportTunnelStatus(cfg ClientConfig, err error) {
	if cfg.OnTunnelStatus != nil {
		cfg.OnTunnelStatus(err)
	}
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

func socks5Handshake(rw io.ReadWriter) (string, error) {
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
		_, _ = rw.Write([]byte{socks5Version, 7, 0, 1, 0, 0, 0, 0, 0, 0})
		return "", errors.New("SOCKS5 command not supported")
	}

	if _, err := rw.Write([]byte{socks5Version, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return "", err
	}
	return target, nil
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

func socks4Handshake(br *bufio.Reader, w io.Writer) (string, error) {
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
		_, _ = w.Write([]byte{0, socks4ReplyRejected, 0, 0, 0, 0, 0, 0})
		return "", errors.New("SOCKS4 command not supported")
	}
	if port == 0 || host == "" {
		_, _ = w.Write([]byte{0, socks4ReplyRejected, 0, 0, 0, 0, 0, 0})
		return "", errors.New("invalid SOCKS4 target address")
	}

	if _, err := w.Write([]byte{0, socks4ReplyGranted, 0, 0, 0, 0, 0, 0}); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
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

