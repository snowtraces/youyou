package settings

import (
	"net"
	"testing"
	"time"
)

func TestDetectLocalProxiesFindsListeningPortAndDeduplicates(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	candidates := []proxyProbeCandidate{
		{Port: port, Scheme: "http", Label: "测试代理 A"},
		{Port: port, Scheme: "http", Label: "重复代理 B"},
	}
	found := detectLocalProxies(candidates, 200*time.Millisecond, nil, nil)
	matched := 0
	for _, item := range found {
		if item.Source == "port" && item.Label == "测试代理 A" {
			matched++
		}
		if item.Label == "重复代理 B" {
			t.Fatalf("duplicate proxy URL should be deduplicated: %+v", found)
		}
	}
	if matched != 1 {
		t.Fatalf("expected 1 listening proxy candidate, got %d (%+v)", matched, found)
	}
}

func TestParseWindowsProxyServer(t *testing.T) {
	single := parseWindowsProxyServer("127.0.0.1:7890")
	if len(single) != 1 || single[0].URL != "http://127.0.0.1:7890" {
		t.Fatalf("single proxy mismatch: %+v", single)
	}
	multi := parseWindowsProxyServer("http=127.0.0.1:7890;socks=127.0.0.1:7891")
	if len(multi) != 2 || multi[0].URL != "http://127.0.0.1:7890" || multi[1].URL != "socks5://127.0.0.1:7891" {
		t.Fatalf("multi proxy mismatch: %+v", multi)
	}
}

func TestParseProcessListeners(t *testing.T) {
	sample := "node|1001|8080\n" +
		"verge-mihomo|4242|17890\n" +
		"v2rayN|8888|10808\n" +
		"clash-verge|4243|17890\n"
	got := parseProcessListeners(sample)
	if len(got) != 2 {
		t.Fatalf("expected 2 proxy process listeners (excluding node and duplicate port), got %+v", got)
	}
	if got[0].URL != "http://127.0.0.1:17890" || got[0].Source != "process" {
		t.Fatalf("unexpected first process proxy: %+v", got[0])
	}
	if got[1].URL != "socks5://127.0.0.1:10808" || got[1].Source != "process" {
		t.Fatalf("unexpected second process proxy: %+v", got[1])
	}
}
