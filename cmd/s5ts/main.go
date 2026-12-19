package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/eoasmxd/s5tunnel/tunnel"
)

const (
	handshakeTimeout   = 10 * time.Second
	idleRequestTimeout = 15 * time.Second
	targetKeepAlive    = 30 * time.Second
)

var targetDialer = &net.Dialer{
	Timeout:   handshakeTimeout,
	KeepAlive: targetKeepAlive,
}

func main() {
	confPath := flag.String("c", "./s5ts.ini", "config file path")
	showVersion := flag.Bool("v", false, "show version")
	flag.Parse()

	if *showVersion {
		fmt.Println(tunnel.Version())
		os.Exit(0)
	}

	cfg, err := tunnel.LoadServerConfig(*confPath)
	if err != nil {
		log.Fatalf("load config failed %s: %v", *confPath, err)
	}

	tlsCfg, err := tunnel.NewServerTLSConfig(cfg.TLSCertFile, cfg.TLSKeyFile)
	if err != nil {
		log.Fatalf("init TLS config failed: %v", err)
	}

	sniRouter := tunnel.NewServerSNIRouter()
	if err := sniRouter.Register("s5ts", cfg.BindSNIs, func(rawConn net.Conn, peekedBytes []byte) {
		tlsConn := tls.Server(tunnel.NewPrefixedConn(rawConn, peekedBytes), tlsCfg)
		handleServer(tlsConn, cfg)
	}); err != nil {
		log.Fatalf("register s5ts route failed: %v", err)
	}
	for _, forwardRule := range cfg.Forwards {
		rule := forwardRule
		if err := sniRouter.Register("forward:"+rule.Name, rule.BindSNIs, newForwardHandler(rule)); err != nil {
			log.Fatalf("register forward [%s] route failed: %v", rule.Name, err)
		}
		if len(rule.BindSNIs) > 0 {
			log.Printf("forward [%s] registered sni %v -> %s", rule.Name, rule.BindSNIs, rule.TargetAddr)
		} else {
			log.Printf("forward [%s] registered default -> %s", rule.Name, rule.TargetAddr)
		}
	}

	ln, err := net.Listen("tcp", cfg.BindAddr)
	if err != nil {
		log.Fatalf("listen failed %s: %v", cfg.BindAddr, err)
	}
	if len(cfg.BindSNIs) > 0 {
		log.Printf("server listening on %s sni %v", cfg.BindAddr, cfg.BindSNIs)
	} else {
		log.Printf("server listening on %s", cfg.BindAddr)
	}

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept error: %v", err)
			continue
		}
		go sniRouter.Dispatch(conn)
	}
}

func newForwardHandler(rule tunnel.ServerForwardRule) tunnel.SNIConnHandler {
	return func(rawConn net.Conn, peekedBytes []byte) {
		defer rawConn.Close()
		targetConn, err := targetDialer.Dial("tcp", rule.TargetAddr)
		if err != nil {
			log.Printf("forward [%s] connect target failed %s: %v", rule.Name, rule.TargetAddr, err)
			return
		}
		defer targetConn.Close()
		if err := tunnel.RelayWithPrefix(targetConn, rawConn, peekedBytes); err != nil {
			log.Printf("forward [%s] relay error: %v", rule.Name, err)
		}
	}
}

func handleServer(conn net.Conn, cfg tunnel.ServerConfig) {
	defer conn.Close()

	if tlsConn, ok := conn.(*tls.Conn); ok {
		_ = tlsConn.SetDeadline(time.Now().Add(handshakeTimeout))
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		_ = tlsConn.SetDeadline(time.Time{})
	}

	_ = conn.SetReadDeadline(time.Now().Add(idleRequestTimeout))
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrDeadlineExceeded) {
			tunnel.WriteHTTP404(conn)
		}
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	if req.Method == http.MethodGet && req.URL.Path == "/pac" {
		if !tunnel.CheckAuth(cfg.Token, req.Header.Get("X-Timestamp"), req.Header.Get("X-Auth")) {
			log.Printf("auth failed: %s", conn.RemoteAddr())
			tunnel.WriteHTTP404(conn)
			return
		}
		handleServerPAC(conn, cfg)
		return
	}

	if req.Method != http.MethodConnect || req.Host == "" {
		tunnel.WriteHTTP404(conn)
		return
	}

	if !tunnel.CheckAuth(cfg.Token, req.Header.Get("X-Timestamp"), req.Header.Get("X-Auth")) {
		log.Printf("auth failed: %s", conn.RemoteAddr())
		tunnel.WriteHTTP404(conn)
		return
	}

	targetConn, err := targetDialer.Dial("tcp", req.Host)
	if err != nil {
		log.Printf("connect target failed %s: %v", req.Host, err)
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	defer targetConn.Close()

	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		log.Printf("send 200 response failed: %v", err)
		return
	}

	if err := tunnel.Relay(tunnel.NewBufConn(conn, br), targetConn); err != nil {
		log.Printf("relay error: %v", err)
	}
}

func handleServerPAC(conn net.Conn, cfg tunnel.ServerConfig) {
	rules, err := tunnel.LoadPACFile(cfg.PACFile)
	if err != nil {
		log.Printf("load server pac failed %s: %v", cfg.PACFile, err)
		const resp500 = "HTTP/1.1 500 Internal Server Error\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: 21\r\nConnection: close\r\n\r\nInternal Server Error"
		_, _ = io.WriteString(conn, resp500)
		return
	}
	body, err := json.Marshal(rules)
	if err != nil {
		log.Printf("marshal server pac failed: %v", err)
		return
	}
	header := fmt.Sprintf(
		"HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		len(body),
	)
	if _, err := io.WriteString(conn, header); err != nil {
		return
	}
	_, _ = conn.Write(body)
}

