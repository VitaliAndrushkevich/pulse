-- Per-check phase timings (dns_ms, connect_ms, tls_ms, ttfb_ms, transfer_ms), NULL when not measured.
ALTER TABLE check_results ADD COLUMN timings JSONB;
