package tunnel

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	tlsRecordTypeHandshake  byte = 0x16
	tlsRecordMajorVersion   byte = 0x03
	tlsRecordHeaderLen           = 5
	maxTLSRecordPayloadLen       = 16 * 1024
	maxClientHelloPeekBytes      = maxTLSRecordPayloadLen + tlsRecordHeaderLen
	maxDomainLabelLength         = 63
	sniFirstByteTimeout          = 500 * time.Millisecond
	sniHandshakeTimeout          = 5 * time.Second
)

var (
	errSNIPeekAborted  = errors.New("sni peek aborted")
	errSNIPeekReadOnly = errors.New("sni peek connection is read-only")
)

// ParseSNIList 将逗号分隔的 SNI 配置字符串解析并归一化为去重列表。
// ParseSNIList parses and normalizes a comma-separated SNI configuration string into a deduplicated slice.
func ParseSNIList(rawList string) ([]string, error) {
	if strings.TrimSpace(rawList) == "" {
		return nil, nil
	}
	return NormalizeSNIs(strings.Split(rawList, ","))
}

// NormalizeSNIs 对 SNI 列表逐项归一化、校验并按首次出现顺序去重。
// NormalizeSNIs normalizes, validates, and deduplicates an SNI slice while preserving first-seen order.
func NormalizeSNIs(rawSNIs []string) ([]string, error) {
	if len(rawSNIs) == 0 {
		return nil, nil
	}

	seenSNIs := make(map[string]struct{}, len(rawSNIs))
	normalizedList := make([]string, 0, len(rawSNIs))
	for _, rawItem := range rawSNIs {
		normalizedItem, err := NormalizeSNI(rawItem)
		if err != nil {
			return nil, err
		}
		if _, exists := seenSNIs[normalizedItem]; exists {
			continue
		}
		seenSNIs[normalizedItem] = struct{}{}
		normalizedList = append(normalizedList, normalizedItem)
	}
	return normalizedList, nil
}

// NormalizeSNI 归一化并校验单个精确域名或单级泛域名（*.example.com）。
// NormalizeSNI normalizes and validates a single exact hostname or single-level wildcard hostname (*.example.com).
func NormalizeSNI(rawSNI string) (string, error) {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawSNI)), ".")
	if normalized == "" {
		return "", errors.New("invalid empty SNI entry")
	}

	domainToValidate := normalized
	if strings.HasPrefix(normalized, "*.") {
		domainToValidate = strings.TrimPrefix(normalized, "*.")
		if domainToValidate == "" {
			return "", fmt.Errorf("invalid wildcard SNI %q", rawSNI)
		}
	}

	if strings.Contains(domainToValidate, "*") {
		return "", fmt.Errorf("invalid wildcard position in SNI %q", rawSNI)
	}

	labels := strings.Split(domainToValidate, ".")
	for _, label := range labels {
		if !isValidDomainLabel(label) {
			return "", fmt.Errorf("invalid SNI hostname %q", rawSNI)
		}
	}
	return normalized, nil
}

// NormalizeExactSNI 归一化并校验单个具体主机名，禁止通配符与字面 IP。
// NormalizeExactSNI normalizes and validates a single exact hostname, rejecting wildcards and literal IP addresses.
func NormalizeExactSNI(rawSNI string) (string, error) {
	normalized, err := NormalizeSNI(rawSNI)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(normalized, "*.") {
		return "", fmt.Errorf("wildcard SNI %q is not allowed", rawSNI)
	}
	if net.ParseIP(normalized) != nil {
		return "", fmt.Errorf("IP literal %q is not a valid SNI hostname", rawSNI)
	}
	return normalized, nil
}

func isValidDomainLabel(label string) bool {
	if label == "" || len(label) > maxDomainLabelLength {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for index := 0; index < len(label); index++ {
		char := label[index]
		isLowerLetter := char >= 'a' && char <= 'z'
		isDigit := char >= '0' && char <= '9'
		isAllowedSymbol := char == '-' || char == '_'
		if !isLowerLetter && !isDigit && !isAllowedSymbol {
			return false
		}
	}
	return true
}

type rawErrorTrackingReader struct {
	reader  io.Reader
	readErr error
}

func (tracker *rawErrorTrackingReader) Read(buffer []byte) (int, error) {
	bytesRead, err := tracker.reader.Read(buffer)
	if err != nil {
		tracker.readErr = err
	}
	return bytesRead, err
}

type sniPeekConn struct {
	reader  io.Reader
	rawConn net.Conn
}

func (peekConn *sniPeekConn) Read(buffer []byte) (int, error) {
	return peekConn.reader.Read(buffer)
}

func (peekConn *sniPeekConn) Write(_ []byte) (int, error) {
	return 0, errSNIPeekReadOnly
}

func (peekConn *sniPeekConn) Close() error {
	return nil
}

func (peekConn *sniPeekConn) LocalAddr() net.Addr {
	return peekConn.rawConn.LocalAddr()
}

func (peekConn *sniPeekConn) RemoteAddr() net.Addr {
	return peekConn.rawConn.RemoteAddr()
}

func (peekConn *sniPeekConn) SetDeadline(_ time.Time) error {
	return nil
}

func (peekConn *sniPeekConn) SetReadDeadline(_ time.Time) error {
	return nil
}

func (peekConn *sniPeekConn) SetWriteDeadline(_ time.Time) error {
	return nil
}

func looksLikeTLSHandshakePrefix(prefix []byte) bool {
	if len(prefix) == 0 || prefix[0] != tlsRecordTypeHandshake {
		return false
	}
	if len(prefix) >= 2 && prefix[1] != tlsRecordMajorVersion {
		return false
	}
	if len(prefix) >= tlsRecordHeaderLen {
		recordLen := int(prefix[3])<<8 | int(prefix[4])
		if recordLen == 0 || recordLen > maxTLSRecordPayloadLen {
			return false
		}
	}
	return true
}

func isPeekFallbackError(err error) bool {
	if errors.Is(err, io.EOF) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// PeekClientHelloSNI 非破坏性预读连接首包并解析 TLS ClientHello SNI，超时、非 TLS 或预读回退时返回已读字节。
// PeekClientHelloSNI non-destructively peeks initial bytes to extract TLS ClientHello SNI, returning buffered bytes on timeout, non-TLS, or fallback errors.
func PeekClientHelloSNI(rawConn net.Conn, firstByteTimeout, handshakeTimeout time.Duration) (serverName string, peekedBytes []byte, err error) {
	if firstByteTimeout > 0 {
		_ = rawConn.SetReadDeadline(time.Now().Add(firstByteTimeout))
	} else {
		_ = rawConn.SetReadDeadline(time.Time{})
	}

	var initialHeader [tlsRecordHeaderLen]byte
	bytesRead, readErr := rawConn.Read(initialHeader[:])
	if bytesRead == 0 {
		_ = rawConn.SetReadDeadline(time.Time{})
		var netErr net.Error
		if errors.As(readErr, &netErr) && netErr.Timeout() {
			return "", nil, nil
		}
		return "", nil, readErr
	}

	initialBytes := append([]byte(nil), initialHeader[:bytesRead]...)
	if !looksLikeTLSHandshakePrefix(initialBytes) {
		_ = rawConn.SetReadDeadline(time.Time{})
		return "", initialBytes, nil
	}
	if readErr != nil {
		_ = rawConn.SetReadDeadline(time.Time{})
		if isPeekFallbackError(readErr) {
			return "", initialBytes, nil
		}
		return "", nil, readErr
	}

	defer func() {
		_ = rawConn.SetReadDeadline(time.Time{})
	}()
	if handshakeTimeout > 0 {
		_ = rawConn.SetReadDeadline(time.Now().Add(handshakeTimeout))
	} else {
		_ = rawConn.SetReadDeadline(time.Time{})
	}

	captureBuffer := bytes.NewBuffer(make([]byte, 0, len(initialBytes)+512))
	_, _ = captureBuffer.Write(initialBytes)
	trackingReader := &rawErrorTrackingReader{reader: rawConn}
	limitedReader := io.LimitReader(trackingReader, int64(maxClientHelloPeekBytes-len(initialBytes)))
	replayReader := io.MultiReader(
		bytes.NewReader(initialBytes),
		io.TeeReader(limitedReader, captureBuffer),
	)
	peekConn := &sniPeekConn{
		reader:  replayReader,
		rawConn: rawConn,
	}

	var (
		capturedServerName string
		helloCaptured      bool
	)
	peekTLSConfig := &tls.Config{
		GetConfigForClient: func(helloInfo *tls.ClientHelloInfo) (*tls.Config, error) {
			capturedServerName = helloInfo.ServerName
			helloCaptured = true
			return nil, errSNIPeekAborted
		},
	}

	_ = tls.Server(peekConn, peekTLSConfig).Handshake()
	if helloCaptured {
		normalizedName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(capturedServerName)), ".")
		return normalizedName, captureBuffer.Bytes(), nil
	}
	if trackingReader.readErr != nil {
		if isPeekFallbackError(trackingReader.readErr) {
			return "", captureBuffer.Bytes(), nil
		}
		return "", nil, trackingReader.readErr
	}
	return "", captureBuffer.Bytes(), nil
}

type prefixedConn struct {
	net.Conn
	remainingPrefix []byte
}

// NewPrefixedConn 将预读字节前置到原始连接之前，使下游读取完整数据流。
// NewPrefixedConn prepends peeked bytes before the underlying connection so downstream readers receive the full stream.
func NewPrefixedConn(rawConn net.Conn, prefix []byte) net.Conn {
	if len(prefix) == 0 {
		return rawConn
	}
	return &prefixedConn{
		Conn:            rawConn,
		remainingPrefix: prefix,
	}
}

func (conn *prefixedConn) Read(buffer []byte) (int, error) {
	if len(conn.remainingPrefix) > 0 {
		copied := copy(buffer, conn.remainingPrefix)
		if copied == len(conn.remainingPrefix) {
			conn.remainingPrefix = nil
		} else {
			conn.remainingPrefix = conn.remainingPrefix[copied:]
		}
		return copied, nil
	}
	return conn.Conn.Read(buffer)
}

func (conn *prefixedConn) CloseWrite() error {
	return closeWriteConn(conn.Conn)
}

// RelayWithPrefix 先将预读字节写入目标连接，再使用 Relay 执行带半关闭控制的双向转发。
// RelayWithPrefix writes peeked bytes to targetConn first and then invokes Relay for bidirectional forwarding with half-close handling.
func RelayWithPrefix(targetConn, clientConn net.Conn, prefix []byte) error {
	for written := 0; written < len(prefix); {
		bytesWritten, writeErr := targetConn.Write(prefix[written:])
		written += bytesWritten
		if writeErr != nil {
			return writeErr
		}
		if bytesWritten == 0 {
			return io.ErrShortWrite
		}
	}
	return Relay(targetConn, clientConn)
}

// SNIConnHandler 处理分流后的原始连接及可选的预读字节。
// SNIConnHandler handles a dispatched raw connection along with any peeked prefix bytes.
type SNIConnHandler func(rawConn net.Conn, peekedBytes []byte)

type sniRoute struct {
	owner   string
	handler SNIConnHandler
}

// ServerSNIRouter 在单个监听端口上维护多个命名 SNI 路由与至多一个无 SNI 兜底路由。
// ServerSNIRouter maintains multiple named SNI routes and at most one fallback route on a single listen port.
type ServerSNIRouter struct {
	mu             sync.RWMutex
	exactRoutes    map[string]*sniRoute
	wildcardRoutes map[string]*sniRoute
	defaultRoute   *sniRoute
}

func NewServerSNIRouter() *ServerSNIRouter {
	return &ServerSNIRouter{
		exactRoutes:    make(map[string]*sniRoute),
		wildcardRoutes: make(map[string]*sniRoute),
	}
}

// Register 按先到先得原则原子注册路由，空 snis 占据唯一兜底槽位。
// Register atomically registers routes on a first-come, first-served basis; an empty snis slice claims the sole fallback slot.
func (router *ServerSNIRouter) Register(owner string, snis []string, handler SNIConnHandler) error {
	router.mu.Lock()
	defer router.mu.Unlock()

	if len(snis) == 0 {
		if router.defaultRoute != nil {
			return fmt.Errorf("default route is already in use by [%s]", router.defaultRoute.owner)
		}
		router.defaultRoute = &sniRoute{
			owner:   owner,
			handler: handler,
		}
		return nil
	}

	for _, sni := range snis {
		if strings.HasPrefix(sni, "*.") {
			wildcardKey := strings.TrimPrefix(sni, "*")
			if existingRoute, exists := router.wildcardRoutes[wildcardKey]; exists {
				return fmt.Errorf("SNI [%s] is already in use by [%s]", sni, existingRoute.owner)
			}
			continue
		}
		if existingRoute, exists := router.exactRoutes[sni]; exists {
			return fmt.Errorf("SNI [%s] is already in use by [%s]", sni, existingRoute.owner)
		}
	}

	route := &sniRoute{
		owner:   owner,
		handler: handler,
	}
	for _, sni := range snis {
		if strings.HasPrefix(sni, "*.") {
			wildcardKey := strings.TrimPrefix(sni, "*")
			router.wildcardRoutes[wildcardKey] = route
			continue
		}
		router.exactRoutes[sni] = route
	}
	return nil
}

// Dispatch 将新到达的连接按 SNI 或兜底路由分发给对应处理器；无命名路由时跳过预读直通兜底。
// Dispatch routes an incoming connection by SNI or fallback handler, bypassing peeking when no named routes exist.
func (router *ServerSNIRouter) Dispatch(rawConn net.Conn) {
	router.mu.RLock()
	hasNamedRoutes := len(router.exactRoutes) > 0 || len(router.wildcardRoutes) > 0
	if !hasNamedRoutes {
		fallbackRoute := router.defaultRoute
		router.mu.RUnlock()
		if fallbackRoute == nil {
			_ = rawConn.Close()
			return
		}
		fallbackRoute.handler(rawConn, nil)
		return
	}
	hasDefault := router.defaultRoute != nil
	router.mu.RUnlock()

	firstByteTimeout := sniHandshakeTimeout
	if hasDefault {
		firstByteTimeout = sniFirstByteTimeout
	}
	serverName, peekedBytes, err := PeekClientHelloSNI(rawConn, firstByteTimeout, sniHandshakeTimeout)
	if err != nil {
		_ = rawConn.Close()
		return
	}

	router.mu.RLock()
	selectedRoute := router.matchRouteLocked(serverName)
	router.mu.RUnlock()
	if selectedRoute == nil {
		_ = rawConn.Close()
		return
	}
	selectedRoute.handler(rawConn, peekedBytes)
}

func (router *ServerSNIRouter) matchRouteLocked(serverName string) *sniRoute {
	if serverName != "" {
		if exactRoute, exists := router.exactRoutes[serverName]; exists {
			return exactRoute
		}
		dotIndex := strings.IndexByte(serverName, '.')
		if dotIndex > 0 {
			wildcardKey := serverName[dotIndex:]
			if wildcardRoute, exists := router.wildcardRoutes[wildcardKey]; exists {
				return wildcardRoute
			}
		}
	}
	return router.defaultRoute
}

