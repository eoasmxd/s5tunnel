package tunnel

import (
	"bufio"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultDialTimeout     = 10 * time.Second
	connectResponseTimeout = 15 * time.Second
	defaultKeepAlive       = 30 * time.Second
	halfCloseIdleTimeout   = 20 * time.Second
	deadlineExtendStep     = 2 * time.Second
	relayBufferSize        = 32 * 1024
)

type closeWriter interface {
	CloseWrite() error
}

func closeWriteConn(conn net.Conn) error {
	if cw, ok := conn.(closeWriter); ok {
		return cw.CloseWrite()
	}
	return nil
}

// bufConn 将预读的 bufio.Reader 与底层 net.Conn 绑定，避免读取握手头时丢失后续字节。
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func NewBufConn(c net.Conn, r *bufio.Reader) net.Conn {
	return &bufConn{Conn: c, r: r}
}

func (c *bufConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func (c *bufConn) CloseWrite() error {
	return closeWriteConn(c.Conn)
}

func ConnectServerWithTLS(addr string, tlsVerify bool) (net.Conn, error) {
	return ConnectServerWithTLSAndSNI(addr, "", tlsVerify)
}

// ConnectServerWithTLSAndSNI 建立 TLS 连接并支持指定独立的服务端 SNI 主机名。
// ConnectServerWithTLSAndSNI dials a TLS connection with an optional explicit server SNI hostname.
func ConnectServerWithTLSAndSNI(addr, serverSNI string, tlsVerify bool) (net.Conn, error) {
	dialer := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: defaultKeepAlive,
	}
	rawConn, err := dialer.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}

	tlsServerName := serverSNI
	if tlsServerName == "" {
		tlsServerName, _, _ = net.SplitHostPort(addr)
	}
	tlsCfg := NewClientTLSConfig(tlsServerName, tlsVerify)

	tlsConn := tls.Client(rawConn, tlsCfg)
	_ = tlsConn.SetDeadline(time.Now().Add(defaultDialTimeout))
	if err := tlsConn.Handshake(); err != nil {
		tlsConn.Close()
		return nil, err
	}
	_ = tlsConn.SetDeadline(time.Time{})
	return tlsConn, nil
}

var ErrServerRejected = errors.New("server rejected connection")

type TunnelErrorKind int

const (
	TunnelStatusOK TunnelErrorKind = iota
	TunnelErrAuth
	TunnelErrCert
	TunnelErrTLSHandshake
	TunnelErrTimeout
	TunnelErrConnect
)

// ClassifyTunnelError 将服务端连接错误归类为状态枚举。
// ClassifyTunnelError classifies a server connection error into a status enum.
func ClassifyTunnelError(err error) TunnelErrorKind {
	if err == nil {
		return TunnelStatusOK
	}
	if errors.Is(err, ErrServerRejected) {
		return TunnelErrAuth
	}

	var certVerifyErr *tls.CertificateVerificationError
	var unknownAuthErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var certInvalidErr x509.CertificateInvalidError
	var sysRootsErr x509.SystemRootsError
	if errors.As(err, &certVerifyErr) ||
		errors.As(err, &unknownAuthErr) ||
		errors.As(err, &hostnameErr) ||
		errors.As(err, &certInvalidErr) ||
		errors.As(err, &sysRootsErr) {
		return TunnelErrCert
	}

	var recordHeaderErr tls.RecordHeaderError
	var alertErr tls.AlertError
	if errors.As(err, &recordHeaderErr) || errors.As(err, &alertErr) {
		return TunnelErrTLSHandshake
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return TunnelErrTimeout
	}

	return TunnelErrConnect
}

var clientSessionCache = tls.NewLRUClientSessionCache(64)

// NewClientTLSConfig 创建客户端 TLS 配置，支持按需启用服务端证书校验。
// NewClientTLSConfig creates a client TLS configuration with optional server certificate verification.
func NewClientTLSConfig(serverAddr string, tlsVerify bool) *tls.Config {
	cfg := &tls.Config{
		InsecureSkipVerify: !tlsVerify,
		ClientSessionCache: clientSessionCache,
	}
	if serverAddr != "" {
		if tlsVerify || net.ParseIP(serverAddr) == nil {
			cfg.ServerName = serverAddr
		}
	}
	return cfg
}

// NewServerTLSConfig 加载指定的 TLS 证书，未指定时在内存中自动生成自签名证书。
func NewServerTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, err
		}
		return &tls.Config{Certificates: []tls.Certificate{cert}}, nil
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{tlsCert}}, nil
}

func WriteHTTP404(w io.Writer) {
	const resp404 = "HTTP/1.1 404 Not Found\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: 13\r\nConnection: close\r\n\r\n404 Not Found"
	_, _ = io.WriteString(w, resp404)
}

var relayBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, relayBufferSize)
		return &buf
	},
}

const (
	relayStateNormal int32 = iota
	relayStateHalfClosed
	relayStateAborted
)

var errRelayAborted = errors.New("relay aborted")

// relayPeerControl 管理单向转发结束后的对端半关闭空闲超时与异常中止状态。
// relayPeerControl manages half-close idle deadlines and abort states for a relay peer after one direction finishes.
type relayPeerControl struct {
	src        net.Conn
	dst        net.Conn
	state      atomic.Int32
	lastExtend atomic.Pointer[time.Time]
	mu         sync.Mutex
}

func newRelayPeerControl(src, dst net.Conn) *relayPeerControl {
	return &relayPeerControl{src: src, dst: dst}
}

func (c *relayPeerControl) markHalfClosed() {
	c.mu.Lock()
	if c.state.CompareAndSwap(relayStateNormal, relayStateHalfClosed) {
		now := time.Now()
		c.lastExtend.Store(&now)
		_ = c.src.SetReadDeadline(now.Add(halfCloseIdleTimeout))
	}
	c.mu.Unlock()
}

func (c *relayPeerControl) markAborted() {
	now := time.Now()
	c.mu.Lock()
	c.state.Store(relayStateAborted)
	_ = c.src.SetReadDeadline(now)
	_ = c.dst.SetWriteDeadline(now)
	c.mu.Unlock()
}

func (c *relayPeerControl) isAborted() bool {
	return c.state.Load() == relayStateAborted
}

func (c *relayPeerControl) closeDstWrite() {
	c.mu.Lock()
	aborted := c.state.Load() == relayStateAborted
	if !aborted {
		_ = c.dst.SetWriteDeadline(time.Now().Add(defaultDialTimeout))
	}
	c.mu.Unlock()
	if !aborted {
		_ = closeWriteConn(c.dst)
		c.mu.Lock()
		if c.state.Load() != relayStateAborted {
			_ = c.dst.SetWriteDeadline(time.Time{})
		}
		c.mu.Unlock()
	}
}

func (c *relayPeerControl) extendIfHalfClosed() bool {
	switch c.state.Load() {
	case relayStateNormal:
		return true
	case relayStateAborted:
		return false
	default:
		now := time.Now()
		if last := c.lastExtend.Load(); last != nil && now.Sub(*last) < deadlineExtendStep {
			return true
		}
		c.mu.Lock()
		if last := c.lastExtend.Load(); c.state.Load() == relayStateHalfClosed && (last == nil || now.Sub(*last) >= deadlineExtendStep) {
			extendAt := now
			c.lastExtend.Store(&extendAt)
			_ = c.src.SetReadDeadline(now.Add(halfCloseIdleTimeout))
		}
		c.mu.Unlock()
		return c.state.Load() != relayStateAborted
	}
}

func copyStream(dst, src net.Conn, srcCtrl *relayPeerControl) (error, int32) {
	bufPtr := relayBufPool.Get().(*[]byte)
	defer relayBufPool.Put(bufPtr)
	buf := *bufPtr

	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if !srcCtrl.extendIfHalfClosed() {
				return errRelayAborted, relayStateAborted
			}
			for written := 0; written < n; {
				w, writeErr := dst.Write(buf[written:n])
				written += w
				if writeErr != nil {
					if srcCtrl.isAborted() && errors.Is(writeErr, os.ErrDeadlineExceeded) {
						return errRelayAborted, relayStateAborted
					}
					return writeErr, srcCtrl.state.Load()
				}
				if w == 0 {
					return io.ErrShortWrite, srcCtrl.state.Load()
				}
			}
			if !srcCtrl.extendIfHalfClosed() {
				return errRelayAborted, relayStateAborted
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if srcCtrl.isAborted() {
					return errRelayAborted, relayStateAborted
				}
				return nil, srcCtrl.state.Load()
			}
			return readErr, srcCtrl.state.Load()
		}
	}
}

func isReportableRelayErr(err error, state int32) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, errRelayAborted) {
		return false
	}
	if errors.Is(err, os.ErrDeadlineExceeded) && state != relayStateNormal {
		return false
	}
	return true
}

func Relay(left, right net.Conn) error {
	leftCtrl := newRelayPeerControl(left, right)
	rightCtrl := newRelayPeerControl(right, left)

	var (
		leftErr, rightErr     error
		leftState, rightState int32
		wg                    sync.WaitGroup
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		leftErr, leftState = copyStream(right, left, leftCtrl)
		if leftErr == nil {
			rightCtrl.markHalfClosed()
			leftCtrl.closeDstWrite()
		} else {
			rightCtrl.markAborted()
		}
	}()

	rightErr, rightState = copyStream(left, right, rightCtrl)
	if rightErr == nil {
		leftCtrl.markHalfClosed()
		rightCtrl.closeDstWrite()
	} else {
		leftCtrl.markAborted()
	}
	wg.Wait()

	if isReportableRelayErr(leftErr, leftState) {
		return leftErr
	}
	if isReportableRelayErr(rightErr, rightState) {
		return rightErr
	}
	return nil
}

