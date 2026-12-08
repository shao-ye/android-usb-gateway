package uri

import (
	"encoding/base64"
	"testing"
)

func TestParseAnyTLSAndSingBoxSubscription(t *testing.T) {
	// 1. AnyTLS URI
	n, err := ParseLinkEx("anytls://pw123@jp.example.com:443?sni=jp.example.com&fp=chrome&alpn=h2,http/1.1#JP-AnyTLS")
	if err != nil {
		t.Fatalf("parseAnyTLS failed: %v", err)
	}
	if n.Protocol != "anytls" || n.Outbound["type"] != "anytls" || n.Outbound["password"] != "pw123" {
		t.Fatalf("unexpected anytls node: %#v", n.Outbound)
	}

	// 2. sing-box JSON subscription (GLaDOS style with AnyTLS + meta outbounds + domain_resolver)
	sbJSON := `{
  "outbounds": [
    {"type": "selector", "tag": "Proxy", "outbounds": ["US-01", "JP-AnyTLS"]},
    {"type": "direct", "tag": "direct"},
    {"type": "block", "tag": "block"},
    {
      "type": "anytls",
      "tag": "JP-Express-TLS-1",
      "server": "jp1.example.com",
      "server_port": 443,
      "password": "secret",
      "domain_resolver": "local",
      "bind_interface": "eth0",
      "detour": "Proxy",
      "tls": {"enabled": true, "server_name": "jp1.example.com"}
    },
    {
      "type": "vless",
      "tag": "US-01",
      "server": "us1.example.com",
      "server_port": 443,
      "uuid": "00000000-0000-4000-8000-000000000001"
    }
  ]
}`
	nodes, fmtName, warns := ParseSubscription(sbJSON)
	if fmtName != "singbox-json" || len(nodes) != 2 || len(warns) != 0 {
		t.Fatalf("unexpected sing-box parse: fmt=%s len=%d warns=%v", fmtName, len(nodes), warns)
	}
	if _, hasDR := nodes[0].Outbound["domain_resolver"]; hasDR {
		t.Fatalf("expected subscription-local domain_resolver stripped")
	}
	if _, hasBI := nodes[0].Outbound["bind_interface"]; hasBI {
		t.Fatalf("expected bind_interface stripped")
	}
	if _, hasDet := nodes[0].Outbound["detour"]; hasDet {
		t.Fatalf("expected detour to filtered selector stripped")
	}
	if nodes[0].Protocol != "anytls" || nodes[1].Protocol != "vless" {
		t.Fatalf("unexpected protocols: %+v %+v", nodes[0], nodes[1])
	}
}

func TestParseBase64AndClashYAMLSubscription(t *testing.T) {
	// 1. Base64 Shadowrocket subscription
	plain := "anytls://p1@sg.example.com:443?sni=sg.example.com#SG-AnyTLS\ntrojan://p2@us.example.com:443?sni=us.example.com#US-Trojan\n"
	b64 := base64.StdEncoding.EncodeToString([]byte(plain))
	nodes, fmtName, warns := ParseSubscription(b64)
	if fmtName != "base64-uri" || len(nodes) != 2 || len(warns) != 0 {
		t.Fatalf("unexpected base64 sub: fmt=%s len=%d warns=%v", fmtName, len(nodes), warns)
	}

	// 2. Clash / Mihomo YAML (both flow-style and block-style)
	clashYAML := `
port: 7890
proxies:
  - {name: "US-Flow", type: anytls, server: us.example.com, port: 443, password: "abc", sni: "us.example.com", skip-cert-verify: true}
  - name: "JP-Block"
    type: vmess
    server: jp.example.com
    port: 443
    uuid: 00000000-0000-4000-8000-000000000001
    alterId: 0
    cipher: auto
    tls: true
    network: ws
    ws-opts:
      path: /ws
      headers:
        Host: jp.example.com
proxy-groups:
  - name: Proxy
    type: select
`
	nodes, fmtName, warns = ParseSubscription(clashYAML)
	if fmtName != "clash-yaml" || len(nodes) != 2 || len(warns) != 0 {
		t.Fatalf("unexpected clash yaml sub: fmt=%s len=%d warns=%v", fmtName, len(nodes), warns)
	}
	if nodes[0].Outbound["type"] != "anytls" || nodes[1].Outbound["type"] != "vmess" {
		t.Fatalf("bad converted clash nodes: %#v %#v", nodes[0].Outbound, nodes[1].Outbound)
	}

	// 3. Subscription-Userinfo header
	u := ParseSubscriptionUserinfo("upload=1048576; download=2097152; total=107374182400; expire=1800000000")
	if u == nil || u.Upload != 1048576 || u.Download != 2097152 || u.Total != 107374182400 || u.Expire != 1800000000 {
		t.Fatalf("bad userinfo parse: %+v", u)
	}
}
