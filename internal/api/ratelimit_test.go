package api

import (
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func mustTrustedProxies(t *testing.T, value string) []netip.Prefix {
	t.Helper()
	prefixes, err := ParseTrustedProxies(value)
	if err != nil {
		t.Fatalf("не удалось разобрать доверенные прокси: %v", err)
	}
	return prefixes
}

func TestRateLimiterWindowAndCleanup(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	limiter := newRateLimiter(2, time.Minute, func() time.Time { return now })

	if allowed, _ := limiter.allow("a"); !allowed {
		t.Fatal("первый запрос должен быть разрешён")
	}
	if allowed, _ := limiter.allow("b"); !allowed {
		t.Fatal("первый запрос другого IP должен быть разрешён")
	}
	if allowed, _ := limiter.allow("a"); !allowed {
		t.Fatal("второй запрос должен быть разрешён")
	}

	allowed, retryAfter := limiter.allow("a")
	if allowed {
		t.Fatal("третий запрос должен быть отклонён")
	}
	if retryAfter != time.Minute {
		t.Errorf("retryAfter = %v, ожидалось 1m", retryAfter)
	}

	now = now.Add(30 * time.Second)
	allowed, retryAfter = limiter.allow("a")
	if allowed {
		t.Fatal("до конца окна запрос должен быть отклонён")
	}
	if retryAfter != 30*time.Second {
		t.Errorf("retryAfter = %v, ожидалось 30s", retryAfter)
	}

	now = now.Add(30 * time.Second)
	if allowed, _ := limiter.allow("a"); !allowed {
		t.Fatal("после окна запрос должен быть разрешён")
	}

	now = now.Add(2 * time.Minute)
	if allowed, _ := limiter.allow("c"); !allowed {
		t.Fatal("новый IP должен быть разрешён")
	}
	if len(limiter.entries) != 1 {
		t.Errorf("после очистки ожидалась 1 запись, получено %d", len(limiter.entries))
	}
}

func TestRateLimiterConcurrent(t *testing.T) {
	limiter := newRateLimiter(100, time.Minute, func() time.Time {
		return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	})

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 500; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := limiter.allow("same-ip"); ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := allowed.Load(); got != 100 {
		t.Errorf("разрешено %d запросов, ожидалось 100", got)
	}
}

func TestParseTrustedProxies(t *testing.T) {
	prefixes, err := ParseTrustedProxies(" 127.0.0.1, 10.0.0.0/8 , ::1 ")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(prefixes) != 3 {
		t.Fatalf("ожидалось 3 префикса, получено %d", len(prefixes))
	}
	if !isTrusted(netip.MustParseAddr("127.0.0.1"), prefixes) {
		t.Error("127.0.0.1 должен быть доверенным")
	}
	if !isTrusted(netip.MustParseAddr("10.2.3.4"), prefixes) {
		t.Error("10.2.3.4 должен входить в 10.0.0.0/8")
	}
	if isTrusted(netip.MustParseAddr("192.168.1.1"), prefixes) {
		t.Error("192.168.1.1 не должен быть доверенным")
	}

	empty, err := ParseTrustedProxies("")
	if err != nil || len(empty) != 0 {
		t.Errorf("пустой список: %v, %v", empty, err)
	}
	if _, err := ParseTrustedProxies("not-an-ip"); err == nil {
		t.Error("ожидалась ошибка для некорректного IP")
	}
	if _, err := ParseTrustedProxies("10.0.0.0/99"); err == nil {
		t.Error("ожидалась ошибка для некорректного CIDR")
	}
}

func TestClientIP(t *testing.T) {
	localProxy := mustTrustedProxies(t, "127.0.0.1/32, ::1/128")
	localAndPrivate := mustTrustedProxies(t, "127.0.0.1/32, ::1/128, 10.0.0.0/8")

	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		trusted    []netip.Prefix
		want       string
	}{
		{
			name:       "внешний клиент без XFF",
			remoteAddr: "203.0.113.10:1234",
			want:       "203.0.113.10",
		},
		{
			name:       "внешний клиент с XFF не доверяем",
			remoteAddr: "203.0.113.10:1234",
			xff:        "198.51.100.7",
			trusted:    localProxy,
			want:       "203.0.113.10",
		},
		{
			name:       "без настроенных прокси XFF игнорируется",
			remoteAddr: "127.0.0.1:1234",
			xff:        "198.51.100.7",
			want:       "127.0.0.1",
		},
		{
			name:       "доверенный локальный прокси передал один адрес",
			remoteAddr: "127.0.0.1:1234",
			xff:        "198.51.100.7",
			trusted:    localProxy,
			want:       "198.51.100.7",
		},
		{
			name:       "правый недоверенный адрес в цепочке",
			remoteAddr: "127.0.0.1:1234",
			xff:        "10.0.0.1, 198.51.100.7",
			trusted:    localProxy,
			want:       "198.51.100.7",
		},
		{
			name:       "несколько доверенных прокси пропускаются справа налево",
			remoteAddr: "127.0.0.1:1234",
			xff:        "198.51.100.9, 10.0.0.5",
			trusted:    localAndPrivate,
			want:       "198.51.100.9",
		},
		{
			name:       "IPv6 loopback",
			remoteAddr: "[::1]:1234",
			xff:        "198.51.100.8",
			trusted:    localProxy,
			want:       "198.51.100.8",
		},
		{
			name:       "IPv4-mapped адрес нормализуется",
			remoteAddr: "[::ffff:127.0.0.1]:1234",
			xff:        "198.51.100.10",
			trusted:    localProxy,
			want:       "198.51.100.10",
		},
		{
			name:       "некорректный XFF от доверенного прокси",
			remoteAddr: "127.0.0.1:1234",
			xff:        "not-an-ip",
			trusted:    localProxy,
			want:       "127.0.0.1",
		},
		{
			name:       "RemoteAddr без порта",
			remoteAddr: "127.0.0.1",
			xff:        "198.51.100.11",
			trusted:    localProxy,
			want:       "198.51.100.11",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/analyze", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}
			if got := clientIP(req, tt.trusted); got != tt.want {
				t.Errorf("clientIP = %q, ожидалось %q", got, tt.want)
			}
		})
	}
}
