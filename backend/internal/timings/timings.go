// Package timings holds the per-check phase timing model shared by the
// monitor checkers, the store, the hub and the API.
package timings

import (
	"context"
	"crypto/tls"
	"net"
	"net/http/httptrace"
	"sync"
	"time"
)

// Timings are the phases of a single check, in whole milliseconds.
// A nil field means the phase does not apply to (or was not observed for)
// the check; it is omitted from JSON.
type Timings struct {
	DNSMs      *int32 `json:"dns_ms,omitempty"`
	ConnectMs  *int32 `json:"connect_ms,omitempty"`
	TLSMs      *int32 `json:"tls_ms,omitempty"`
	TTFBMs     *int32 `json:"ttfb_ms,omitempty"`
	TransferMs *int32 `json:"transfer_ms,omitempty"`
}

// Ms converts a duration to a non-negative whole-millisecond pointer.
func Ms(d time.Duration) *int32 {
	if d < 0 {
		d = 0
	}
	v := int32(d.Milliseconds())
	return &v
}

// IsEmpty reports whether no phase is set.
func (t *Timings) IsEmpty() bool {
	return t == nil || (t.DNSMs == nil && t.ConnectMs == nil && t.TLSMs == nil && t.TTFBMs == nil && t.TransferMs == nil)
}

// Trace accumulates phase start/end instants. Each phase is recorded only
// when both ends were observed, so unmeasured phases stay nil.
type Trace struct {
	mu sync.Mutex
	instants
}

type instants struct {
	DNSStart, DNSEnd         time.Time
	ConnStart, ConnEnd       time.Time
	TLSStart, TLSEnd         time.Time
	Start, FirstByte, Finish time.Time
}

// ClientTrace returns an httptrace hook that fills the trace. It restarts on
// each GetConn, so after redirects the phases describe the final request only.
// Callbacks can run on dialer goroutines, hence the mutex.
func (t *Trace) ClientTrace() *httptrace.ClientTrace {
	locked := func(f func()) { t.mu.Lock(); f(); t.mu.Unlock() }
	return &httptrace.ClientTrace{
		GetConn: func(string) {
			locked(func() { t.instants = instants{Start: time.Now()} })
		},
		DNSStart: func(httptrace.DNSStartInfo) { locked(func() { t.DNSStart = time.Now() }) },
		DNSDone: func(i httptrace.DNSDoneInfo) {
			locked(func() {
				if i.Err == nil {
					t.DNSEnd = time.Now()
				}
			})
		},
		ConnectStart: func(_, _ string) {
			locked(func() {
				if t.ConnStart.IsZero() {
					t.ConnStart = time.Now()
				}
			})
		},
		ConnectDone: func(_, _ string, err error) {
			locked(func() {
				if err == nil {
					t.ConnEnd = time.Now()
				}
			})
		},
		TLSHandshakeStart: func() { locked(func() { t.TLSStart = time.Now() }) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			locked(func() {
				if err == nil {
					t.TLSEnd = time.Now()
				}
			})
		},
		GotFirstResponseByte: func() { locked(func() { t.FirstByte = time.Now() }) },
	}
}

// Reset clears all phases and sets the reference start instant.
func (t *Trace) Reset(start time.Time) {
	t.mu.Lock()
	t.instants = instants{Start: start}
	t.mu.Unlock()
}

// MarkFinish records the end of the body transfer.
func (t *Trace) MarkFinish() { t.mu.Lock(); t.Finish = time.Now(); t.mu.Unlock() }

// Snapshot builds Timings under the lock.
func (t *Trace) Snapshot() *Timings { t.mu.Lock(); defer t.mu.Unlock(); return t.Build() }

func span(a, b time.Time) *int32 {
	if a.IsZero() || b.IsZero() {
		return nil
	}
	return Ms(b.Sub(a))
}

// Build derives Timings from the recorded instants. Returns nil if nothing was measured.
// Connect excludes DNS and TLS (they have their own fields); TTFB is measured from
// the end of the last connection phase (or Start when none) to the first response byte.
func (t *Trace) Build() *Timings {
	out := &Timings{
		DNSMs:      span(t.DNSStart, t.DNSEnd),
		ConnectMs:  span(t.ConnStart, t.ConnEnd),
		TLSMs:      span(t.TLSStart, t.TLSEnd),
		TransferMs: span(t.FirstByte, t.Finish),
	}
	// TTFB: time from request ready (after connect/TLS) to first byte.
	ref := t.Start
	for _, e := range []time.Time{t.DNSEnd, t.ConnEnd, t.TLSEnd} {
		if e.After(ref) && !e.After(t.FirstByte) {
			ref = e
		}
	}
	out.TTFBMs = span(ref, t.FirstByte)
	if out.IsEmpty() {
		return nil
	}
	return out
}

// DialTimed resolves addr itself (so DNS is timed separately from the TCP
// connect), then dials each resolved IP in order until one succeeds.
// DNS fields stay unset when addr already holds an IP literal.
func DialTimed(ctx context.Context, d *net.Dialer, network, addr string, t *Trace) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.Start = time.Now()
	t.mu.Unlock()

	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		t.mu.Lock()
		t.DNSStart = time.Now()
		t.mu.Unlock()
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		t.mu.Lock()
		t.DNSEnd = time.Now()
		t.mu.Unlock()
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	if len(ips) == 0 {
		return nil, &net.DNSError{Err: "no addresses", Name: host}
	}

	t.mu.Lock()
	t.ConnStart = time.Now()
	t.mu.Unlock()
	var lastErr error
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			t.mu.Lock()
			t.ConnEnd = time.Now()
			t.mu.Unlock()
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// MarkFirstByte records the first response byte instant.
func (t *Trace) MarkFirstByte() { t.mu.Lock(); t.FirstByte = time.Now(); t.mu.Unlock() }

// MarkTLS records a TLS handshake that ran from start to now.
func (t *Trace) MarkTLS(start time.Time) {
	t.mu.Lock()
	t.TLSStart, t.TLSEnd = start, time.Now()
	t.mu.Unlock()
}
