package fetch

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPProxy(t *testing.T) {
	var targetHits atomic.Int32
	targetSrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "target")
	})

	var proxyHits atomic.Int32
	var seenURL atomic.Value
	proxy := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		seenURL.Store(r.URL.String())
		_, _ = io.WriteString(w, "via-http-proxy")
	})

	client, err := NewClient(mustTarget(t, targetSrv.URL), "v0.1.0", Options{
		Proxy: proxy.URL,
		Clock: newFakeClock(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != "via-http-proxy" {
		t.Errorf("response = %d %q", resp.Status, resp.Body)
	}
	if proxyHits.Load() != 1 {
		t.Errorf("proxy got %d requests, want 1", proxyHits.Load())
	}
	if targetHits.Load() != 0 {
		t.Errorf("target got %d requests, want 0", targetHits.Load())
	}
	if got := seenURL.Load().(string); got != targetSrv.URL+"/" {
		t.Errorf("proxy saw URL %q, want %q", got, targetSrv.URL+"/")
	}
}

func TestSOCKS5Proxy(t *testing.T) {
	var targetHits atomic.Int32
	targetSrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "via-socks5")
	})
	proxy := startSOCKS5Proxy(t)

	client, err := NewClient(mustTarget(t, targetSrv.URL), "v0.1.0", Options{
		Proxy: proxy.URL(),
		Clock: newFakeClock(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.httpClient.CloseIdleConnections()

	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != "via-socks5" {
		t.Errorf("response = %d %q", resp.Status, resp.Body)
	}
	if targetHits.Load() != 1 {
		t.Errorf("target got %d requests, want 1", targetHits.Load())
	}
	if proxy.connections.Load() == 0 {
		t.Error("proxy was not used")
	}
}

func TestProxyValidation(t *testing.T) {
	tgt := mustTarget(t, "http://example.test/")
	invalid := []string{
		"127.0.0.1:8080",
		"ftp://proxy.test",
		"http://",
		"http://user:secret@bad host",
	}
	for _, raw := range invalid {
		_, err := NewClient(tgt, "v0.1.0", Options{Proxy: raw, Clock: newFakeClock()})
		if err == nil {
			t.Errorf("NewClient proxy %q succeeded, want error", raw)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("proxy error leaks credentials: %v", err)
		}
	}
}

type socks5Proxy struct {
	ln          net.Listener
	connections atomic.Int32
}

func startSOCKS5Proxy(t *testing.T) *socks5Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	p := &socks5Proxy{ln: ln}
	go p.serve()
	t.Cleanup(func() {
		_ = ln.Close()
	})
	return p
}

func (p *socks5Proxy) URL() string {
	return "socks5://" + p.ln.Addr().String()
}

func (p *socks5Proxy) serve() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.connections.Add(1)
		go handleSOCKS5(conn)
	}
}

func handleSOCKS5(client net.Conn) {
	defer func() { _ = client.Close() }()

	header := make([]byte, 2)
	if _, err := io.ReadFull(client, header); err != nil || header[0] != 5 {
		return
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(client, methods); err != nil {
		return
	}
	if _, err := client.Write([]byte{5, 0}); err != nil {
		return
	}

	request := make([]byte, 4)
	if _, err := io.ReadFull(client, request); err != nil || request[0] != 5 || request[1] != 1 {
		return
	}
	var host string
	switch request[3] {
	case 1:
		addr := make([]byte, 4)
		if _, err := io.ReadFull(client, addr); err != nil {
			return
		}
		host = net.IP(addr).String()
	case 3:
		length := make([]byte, 1)
		if _, err := io.ReadFull(client, length); err != nil {
			return
		}
		domain := make([]byte, int(length[0]))
		if _, err := io.ReadFull(client, domain); err != nil {
			return
		}
		host = string(domain)
	case 4:
		addr := make([]byte, 16)
		if _, err := io.ReadFull(client, addr); err != nil {
			return
		}
		host = net.IP(addr).String()
	default:
		return
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(client, portBytes); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(portBytes))

	remote, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 5*time.Second)
	if err != nil {
		_, _ = client.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer func() { _ = remote.Close() }()
	if _, err := client.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	copyConn := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if conn, ok := dst.(*net.TCPConn); ok {
			_ = conn.CloseWrite()
		}
	}
	go copyConn(remote, client)
	go copyConn(client, remote)
	wg.Wait()
}
