package monitor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"github.com/quic-go/quic-go/http3"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func val(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

func assertNonNegative(t *testing.T, tm *Timings) {
	t.Helper()
	for name, p := range map[string]*int32{"dns": tm.DNSMs, "connect": tm.ConnectMs, "tls": tm.TLSMs, "ttfb": tm.TTFBMs, "transfer": tm.TransferMs} {
		if p != nil && *p < 0 {
			t.Errorf("%s_ms negative: %d", name, *p)
		}
	}
}

func slowHandler(w http.ResponseWriter, _ *http.Request) {
	time.Sleep(30 * time.Millisecond)
	w.WriteHeader(200)
	w.(http.Flusher).Flush()
	time.Sleep(30 * time.Millisecond)
	_, _ = w.Write([]byte(strings.Repeat("x", 1024)))
}

func TestHTTPCheckerTimingsPlain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(slowHandler))
	defer srv.Close()

	res := (&HTTPChecker{}).Check(context.Background(), srv.URL, nil)
	if res.State != "up" || res.Timings == nil {
		t.Fatalf("state=%s err=%s timings=%v", res.State, res.Error, res.Timings)
	}
	tm := res.Timings
	assertNonNegative(t, tm)
	if tm.ConnectMs == nil || tm.TTFBMs == nil || tm.TransferMs == nil {
		t.Fatalf("missing phase: %+v", tm)
	}
	if tm.TLSMs != nil {
		t.Errorf("tls must be absent for plain http")
	}
	if *tm.TTFBMs < 25 || *tm.TransferMs < 25 {
		t.Errorf("ttfb=%d transfer=%d, want >=25 each", *tm.TTFBMs, *tm.TransferMs)
	}
	if sum := val(tm.DNSMs) + val(tm.ConnectMs) + val(tm.TLSMs) + val(tm.TTFBMs); sum > res.LatencyMs+1 {
		t.Errorf("phases %d exceed latency %d", sum, res.LatencyMs)
	}
	// Latency stays time-to-headers: it must not include the 30ms body delay.
	if res.LatencyMs >= 60 {
		t.Errorf("latency %d includes body transfer", res.LatencyMs)
	}
}

func TestHTTPCheckerTimingsTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(slowHandler))
	defer srv.Close()

	res := (&HTTPChecker{}).Check(context.Background(), srv.URL, json.RawMessage(`{"skip_tls_verify":true}`))
	if res.State != "up" || res.Timings == nil || res.Timings.TLSMs == nil {
		t.Fatalf("state=%s err=%s timings=%+v", res.State, res.Error, res.Timings)
	}
	assertNonNegative(t, res.Timings)
	tm := res.Timings
	if sum := val(tm.DNSMs) + val(tm.ConnectMs) + val(tm.TLSMs) + val(tm.TTFBMs); sum > res.LatencyMs+1 {
		t.Errorf("phases %d exceed latency %d", sum, res.LatencyMs)
	}
}

func TestHTTPCheckerTimingsDNS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(slowHandler))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	res := (&HTTPChecker{}).Check(context.Background(), "http://localhost:"+port, nil)
	if res.State != "up" || res.Timings == nil || res.Timings.DNSMs == nil {
		t.Fatalf("state=%s err=%s timings=%+v", res.State, res.Error, res.Timings)
	}
	assertNonNegative(t, res.Timings)
}

func TestTCPCheckerTimings(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	res := (&TCPChecker{}).Check(context.Background(), ln.Addr().String(), nil)
	if res.State != "up" || res.Timings == nil || res.Timings.ConnectMs == nil {
		t.Fatalf("%+v", res)
	}
	if res.Timings.TLSMs != nil || res.Timings.TTFBMs != nil || res.Timings.DNSMs != nil {
		t.Errorf("unexpected phases: %+v", res.Timings)
	}
	assertNonNegative(t, res.Timings)
}

func TestWebSocketCheckerTimings(t *testing.T) {
	up := websocket.Upgrader{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err == nil {
			defer c.Close()
		}
	})
	plain := httptest.NewServer(h)
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(h)
	defer tlsSrv.Close()

	res := (&WebSocketChecker{}).Check(context.Background(), "ws"+strings.TrimPrefix(plain.URL, "http"), nil)
	if res.State != "up" || res.Timings == nil || res.Timings.ConnectMs == nil || res.Timings.TTFBMs == nil {
		t.Fatalf("plain: %+v err=%s", res.Timings, res.Error)
	}
	if res.Timings.TLSMs != nil {
		t.Errorf("tls on ws://")
	}
	assertNonNegative(t, res.Timings)

	res = (&WebSocketChecker{}).Check(context.Background(), "wss"+strings.TrimPrefix(tlsSrv.URL, "https"), json.RawMessage(`{"skip_tls_verify":true}`))
	if res.State != "up" || res.Timings == nil || res.Timings.TLSMs == nil {
		t.Fatalf("tls: %+v err=%s", res.Timings, res.Error)
	}
	assertNonNegative(t, res.Timings)
}

func TestHTTP3CheckerTimings(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http3.Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{generateQUICTLSCert(t, time.Now().Add(48*time.Hour))}},
		Handler:   http.HandlerFunc(slowHandler),
	}
	go func() { _ = srv.Serve(pc) }()
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res := (&HTTP3Checker{}).Check(ctx, "https://"+pc.LocalAddr().String(), json.RawMessage(`{"skip_tls_verify":true}`))
	if res.State != "up" || res.Timings == nil || res.Timings.TTFBMs == nil {
		t.Fatalf("state=%s err=%s timings=%+v", res.State, res.Error, res.Timings)
	}
	if res.Timings.DNSMs != nil || res.Timings.ConnectMs != nil || res.Timings.TLSMs != nil {
		t.Errorf("http3 must not report unmeasurable phases: %+v", res.Timings)
	}
	assertNonNegative(t, res.Timings)
}
