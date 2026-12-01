package routing

import (
	"strings"
	"testing"
	"time"
)

func mustRouter(t *testing.T, routes []Route) *SNIRouter {
	t.Helper()
	router, err := NewSNIRouter(routes)
	if err != nil {
		t.Fatal(err)
	}
	return router
}

func TestRoute(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: "prom.example.com", Host: "10.0.0.1", Port: 8443, UseProxy: true},
		{Domain: `.*\.internal\.example\.com`, Host: "10.0.0.2", Port: 443, UseRegex: true},
		{Domain: "blocked.example.com", Host: "10.0.0.3", Port: 9, ReverseMatch: true, UseProxy: true},
		{Domain: "non-tls", Port: 8080, UseProxy: false},
		{Domain: "no-sni", Port: 8444},
		{Domain: "default", Host: "10.0.0.9", Port: 443},
	})

	tests := []struct {
		name      string
		sni       string
		isTLS     bool
		wantProxy bool
		wantAddr  string
	}{
		{
			name:      "exact domain match",
			sni:       "prom.example.com",
			isTLS:     true,
			wantProxy: true,
			wantAddr:  "10.0.0.1:8443",
		},
		{
			name:      "regex match",
			sni:       "api.internal.example.com",
			isTLS:     true,
			wantProxy: false,
			wantAddr:  "10.0.0.2:443",
		},
		{
			name:      "reverse match hits first non-blocked name",
			sni:       "other.example.com",
			isTLS:     true,
			wantProxy: true,
			wantAddr:  "10.0.0.3:9",
		},
		{
			name:      "default fallback when reverse match excludes the name",
			sni:       "blocked.example.com",
			isTLS:     true,
			wantProxy: false,
			wantAddr:  "10.0.0.9:443",
		},
		{
			name: "no-sni overrides reverse match", isTLS: true, wantAddr: "127.0.0.1:8444",
		},
		{
			name:      "non-tls route",
			sni:       "",
			isTLS:     false,
			wantProxy: false,
			wantAddr:  "127.0.0.1:8080",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, err := router.Match(tt.sni, tt.isTLS)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			useProxy, addr, _ := route.Destination()
			if useProxy != tt.wantProxy {
				t.Fatalf("useProxy = %v, want %v", useProxy, tt.wantProxy)
			}
			if addr != tt.wantAddr {
				t.Fatalf("addr = %q, want %q", addr, tt.wantAddr)
			}
		})
	}
}

func TestRouteFirstMatchWins(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: "app.example.com", Host: "10.0.0.1", Port: 1},
		{Domain: "app.example.com", Host: "10.0.0.2", Port: 2},
		{Domain: "default", Host: "10.0.0.9", Port: 443},
	})
	route, err := router.Match("app.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	_, addr, _ := route.Destination()
	if addr != "10.0.0.1:1" {
		t.Fatalf("addr = %q, want first matching route", addr)
	}
}

func TestEmptyHostDefaultsToLocalhost(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: "app.example.com", Port: 9443},
		{Domain: "default", Port: 443},
	})
	route, err := router.Match("app.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	_, addr, _ := route.Destination()
	if addr != "127.0.0.1:9443" {
		t.Fatalf("addr = %q, want 127.0.0.1:9443", addr)
	}
}

func TestNonTLSMissingRoute(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: "default", Host: "10.0.0.9", Port: 443},
	})
	_, err := router.Match("", false)
	if err == nil {
		t.Fatal("expected error when non-tls route is missing")
	}
}

func TestMissingDefaultRoute(t *testing.T) {
	_, err := NewSNIRouter(nil)
	if err == nil {
		t.Fatal("expected error when default route is missing")
	}
}

func TestInvalidRegex(t *testing.T) {
	_, err := NewSNIRouter([]Route{
		{Domain: "(", UseRegex: true, Port: 443},
		{Domain: "default", Port: 443},
	})
	if err == nil {
		t.Fatal("expected error for invalid regex")
	}
	if !strings.Contains(err.Error(), "invalid regex") {
		t.Fatalf("error = %q, want invalid regex", err)
	}
}

func TestCompiledRegexIsReused(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: `^prom\.example\.com$`, Host: "10.0.0.1", Port: 8443, UseRegex: true},
		{Domain: "default", Host: "10.0.0.9", Port: 443},
	})
	if router.Routes[0].compiled == nil {
		t.Fatal("expected regex to be compiled at construction")
	}
	route, err := router.Match("prom.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	_, addr, _ := route.Destination()
	if addr != "10.0.0.1:8443" {
		t.Fatalf("addr = %q", addr)
	}
}

func TestInvalidRouteConfig(t *testing.T) {
	tests := []struct {
		name   string
		routes []Route
		want   string
	}{
		{name: "empty domain", routes: []Route{{Domain: "", Port: 443}, {Domain: "default", Port: 443}}, want: "empty domain"},
		{name: "port zero", routes: []Route{{Domain: "app.example.com", Port: 0}, {Domain: "default", Port: 443}}, want: "invalid port"},
		{name: "duplicate default", routes: []Route{{Domain: "default", Port: 443}, {Domain: "default", Port: 8443}}, want: "duplicate default"},
		{name: "duplicate no-sni", routes: []Route{{Domain: "no-sni", Port: 80}, {Domain: "no-sni", Port: 8080}}, want: "duplicate no-sni"},
		{name: "duplicate non-tls", routes: []Route{{Domain: "non-tls", Port: 80}, {Domain: "non-tls", Port: 8080}, {Domain: "default", Port: 443}}, want: "duplicate non-tls"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewSNIRouter(tt.routes)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %q, want %q", err, tt.want)
			}
		})
	}
}

func TestDialTimeoutDefaultAndOverride(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: "slow.example.com", Host: "10.0.0.1", Port: 443, DialTimeout: 3},
		{Domain: "default", Host: "10.0.0.9", Port: 443},
	})
	route, err := router.Match("slow.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, timeout := route.Destination()
	if timeout != 3*time.Second {
		t.Fatalf("timeout = %s, want 3s", timeout)
	}
	route, err = router.Match("other.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, timeout = route.Destination()
	if timeout != DefaultDialTimeoutSeconds*time.Second {
		t.Fatalf("default timeout = %s, want %ds", timeout, DefaultDialTimeoutSeconds)
	}
}

func TestPreparedRoutesAreNotRecompiled(t *testing.T) {
	prepared, err := Prepare([]Route{
		{Domain: `.*\.example\.com`, Port: 443, UseRegex: true},
		{Domain: "default", Port: 443},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := mustRouter(t, prepared)
	b := mustRouter(t, append([]Route{{Domain: "api.example.com", Port: 8443}}, prepared...))
	if a.Routes[0].compiled != prepared[0].compiled || b.Routes[1].compiled != prepared[0].compiled {
		t.Fatal("NewSNIRouter recompiled a prepared regex")
	}
}

func TestPrepareRejectsDuplicateSpecialsWithoutRequiringDefault(t *testing.T) {
	if _, err := Prepare([]Route{{Domain: "api.example.com", Port: 443}}); err != nil {
		t.Fatalf("default should be optional: %v", err)
	}
	if _, err := Prepare([]Route{{Domain: "default", Port: 443}, {Domain: "default", Port: 444}}); err == nil {
		t.Fatal("expected duplicate default error")
	}
}

// Match hands the server the route itself; its domain becomes the outbound metrics' route label.
func TestMatchReturnsRoute(t *testing.T) {
	router := mustRouter(t, []Route{
		{Domain: "prom.example.com", Port: 8443},
		{Domain: `.*\.internal\.example\.com`, Port: 443, UseRegex: true},
		{Domain: "blocked.example.com", Port: 9, ReverseMatch: true},
		{Domain: "non-tls", Port: 8080},
		{Domain: "default", Port: 444},
	})
	tests := []struct {
		sni   string
		isTLS bool
		want  string
	}{
		{"prom.example.com", true, "prom.example.com"},
		{"api.internal.example.com", true, `.*\.internal\.example\.com`},
		{"other.example.com", true, "blocked.example.com"},
		{"blocked.example.com", true, "default"},
		{"", false, "non-tls"},
	}
	for _, tt := range tests {
		route, err := router.Match(tt.sni, tt.isTLS)
		if err != nil {
			t.Fatalf("Match(%q) error: %v", tt.sni, err)
		}
		if route.Domain != tt.want {
			t.Errorf("Match(%q, %v) = %q, want %q", tt.sni, tt.isTLS, route.Domain, tt.want)
		}
	}
}
