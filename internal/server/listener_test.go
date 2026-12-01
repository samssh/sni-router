package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"sni-router/internal/config"
	"sni-router/internal/routing"
)

func startTLSBackend(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func backendRoute(t *testing.T, server *httptest.Server) (string, int) {
	t.Helper()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

func startTestRouter(t *testing.T, routes []routing.Route) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go newTestListener(t, routes).serve(ln)
	return ln.Addr().String()
}

func startTestRouterLimited(t *testing.T, routes []routing.Route, maxConns int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	m, _ := newTestManager(0)
	listener := m.newListener(testSpec(t, netip.MustParseAddrPort("127.0.0.1:0"), maxConns, routes))
	go listener.serve(ln)
	return ln.Addr().String()
}

func routerHTTPClient(routerAddr, serverName string) *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Dial: func(network, _ string) (net.Conn, error) {
				return net.Dial(network, routerAddr)
			},
			TLSClientConfig: &tls.Config{
				ServerName:         serverName,
				InsecureSkipVerify: true,
			},
		},
	}
}

func TestListenerRoutesBySNI(t *testing.T) {
	prom := startTLSBackend(t, "prom")
	fallback := startTLSBackend(t, "default")
	promHost, promPort := backendRoute(t, prom)
	defHost, defPort := backendRoute(t, fallback)

	routerAddr := startTestRouter(t, []routing.Route{
		{Domain: "prom.example.com", Host: promHost, Port: promPort},
		{Domain: "default", Host: defHost, Port: defPort},
	})

	t.Run("known sni", func(t *testing.T) {
		client := routerHTTPClient(routerAddr, "prom.example.com")
		resp, err := client.Get("https://prom.example.com/health")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "prom" {
			t.Fatalf("body = %q, want prom", body)
		}
	})

	t.Run("unknown sni uses default", func(t *testing.T) {
		client := routerHTTPClient(routerAddr, "unknown.example.com")
		resp, err := client.Get("https://unknown.example.com/health")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "default" {
			t.Fatalf("body = %q, want default", body)
		}
	})
}

func TestListenerRoutesWithoutSNI(t *testing.T) {
	backend := startTLSBackend(t, "no-sni")
	host, port := backendRoute(t, backend)
	addr := startTestRouter(t, []routing.Route{
		{Domain: "no-sni", Host: host, Port: port},
		{Domain: "default", Port: 1},
	})
	client := routerHTTPClient(addr, "")
	defer client.CloseIdleConnections()
	// TLS clients omit SNI for an IP address.
	resp, err := client.Get("https://127.0.0.1/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "no-sni" {
		t.Fatalf("body = %q, err = %v", body, err)
	}
}

func TestListenerConcurrentClients(t *testing.T) {
	backend := startTLSBackend(t, "ok")
	host, port := backendRoute(t, backend)
	routerAddr := startTestRouter(t, []routing.Route{
		{Domain: "prom.example.com", Host: host, Port: port},
		{Domain: "default", Host: host, Port: port},
	})

	const clients = 8
	var wg sync.WaitGroup
	errs := make(chan error, clients)
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := routerHTTPClient(routerAddr, "prom.example.com")
			resp, err := client.Get("https://prom.example.com/health")
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				errs <- err
				return
			}
			if string(body) != "ok" {
				errs <- fmt.Errorf("body = %q, want ok", body)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestListenerMaxConnections(t *testing.T) {
	backend := startTLSBackend(t, "ok")
	host, port := backendRoute(t, backend)
	routerAddr := startTestRouterLimited(t, []routing.Route{
		{Domain: "prom.example.com", Host: host, Port: port},
		{Domain: "default", Host: host, Port: port},
	}, 1)

	client := routerHTTPClient(routerAddr, "prom.example.com")
	resp, err := client.Get("https://prom.example.com/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}

	resp, err = client.Get("https://prom.example.com/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Fatalf("second request body = %q, want ok", body)
	}
}

func TestListenerMaxConnectionsRejects(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := backend.Accept()
		if err != nil {
			return
		}
		accepted <- c
	}()
	host, port := backendHostPort(t, backend.Addr())
	routerAddr := startTestRouterLimited(t, []routing.Route{
		{Domain: "prom.example.com", Host: host, Port: port},
		{Domain: "default", Host: host, Port: port},
	}, 1)

	held, err := net.Dial("tcp", routerAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if _, err := held.Write(clientHelloWithSNI(t, "prom.example.com")); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-accepted:
		defer c.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not accept held connection")
	}

	extra, err := net.Dial("tcp", routerAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	if err := extra.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := extra.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected extra connection to be closed")
	}
}

func TestListenerSetRouter(t *testing.T) {
	prom := startTLSBackend(t, "prom")
	other := startTLSBackend(t, "other")
	fallback := startTLSBackend(t, "default")
	promHost, promPort := backendRoute(t, prom)
	otherHost, otherPort := backendRoute(t, other)
	defHost, defPort := backendRoute(t, fallback)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	listener := newTestListener(t, []routing.Route{
		{Domain: "prom.example.com", Host: promHost, Port: promPort},
		{Domain: "default", Host: defHost, Port: defPort},
	})
	go listener.serve(ln)
	routerAddr := ln.Addr().String()

	client := routerHTTPClient(routerAddr, "prom.example.com")
	resp, err := client.Get("https://prom.example.com/health")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "prom" {
		t.Fatalf("body = %q, want prom", body)
	}

	listener.update(testSpec(t, listener.addr, 0, []routing.Route{
		{Domain: "prom.example.com", Host: otherHost, Port: otherPort},
		{Domain: "default", Host: defHost, Port: defPort},
	}))

	client = routerHTTPClient(routerAddr, "prom.example.com")
	resp, err = client.Get("https://prom.example.com/health")
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "other" {
		t.Fatalf("body after reload = %q, want other", body)
	}
}

func TestManagerShutdownForceCloses(t *testing.T) {
	m, reg := newTestManager(0)
	addr := freeAddr(t, "127.0.0.1")
	m.Apply([]config.Listener{testSpec(t, addr, 0, []routing.Route{
		{Domain: "default", Host: "127.0.0.1", Port: 9},
	})})
	waitUp(t, reg, addr)

	client, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := m.Shutdown(ctx); err == nil {
		t.Fatal("expected shutdown timeout")
	}

	if err := client.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = client.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("expected connection to be closed")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatal("connection still open after shutdown")
	}
}

func TestManagerShutdown(t *testing.T) {
	m, reg := newTestManager(0)
	addr := freeAddr(t, "127.0.0.1")
	m.Apply([]config.Listener{testSpec(t, addr, 0, []routing.Route{
		{Domain: "default", Host: "127.0.0.1", Port: 9},
	})})
	waitUp(t, reg, addr)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "listener to stop accepting", func() bool {
		c, err := net.Dial("tcp", addr.String())
		if err != nil {
			return true
		}
		_ = c.Close()
		return false
	})
}

// Outbound series carry the matched route's domain, so a config's names can be told apart
// without a label per arbitrary SNI.
func TestListenerLabelsOutboundByRoute(t *testing.T) {
	prom := startTLSBackend(t, "prom")
	fallback := startTLSBackend(t, "default")
	promHost, promPort := backendRoute(t, prom)
	defHost, defPort := backendRoute(t, fallback)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	m, reg := newTestManager(0)
	// hold the reference a live listener holds, or its series go away with each last connection
	m.acquireSeries("127.0.0.1:0")
	go m.newListener(testSpec(t, netip.MustParseAddrPort("127.0.0.1:0"), 0, []routing.Route{
		{Domain: "prom.example.com", Host: promHost, Port: promPort},
		{Domain: "default", Host: defHost, Port: defPort},
	})).serve(ln)

	for _, name := range []string{"prom.example.com", "unknown.example.com"} {
		resp, err := routerHTTPClient(ln.Addr().String(), name).Get("https://" + name + "/health")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}

	outboundTotal := func(route string) float64 {
		families, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		for _, family := range families {
			if family.GetName() != "sni_router_outbound_connections_total" {
				continue
			}
			for _, metric := range family.GetMetric() {
				if hasLabel(metric.GetLabel(), "route", route) {
					sum += metric.GetCounter().GetValue()
				}
			}
		}
		return sum
	}
	for _, route := range []string{"prom.example.com", "default"} {
		if got := outboundTotal(route); got < 1 {
			t.Errorf("outbound connections with route=%q = %v, want at least 1", route, got)
		}
	}
	if got := outboundTotal("unknown.example.com"); got != 0 {
		t.Errorf("an unrouted sni got its own route label (%v connections)", got)
	}
}
