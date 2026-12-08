package uri

import "testing"

func TestParseFourProtocols(t *testing.T) {
	input := `
vless://00000000-0000-4000-8000-000000000001@203.0.113.20:34401?encryption=none&flow=xtls-rprx-vision&security=reality&sni=www.example.com&fp=firefox&pbk=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&type=tcp&headerType=none#Test_VLESS
vmess://eyJ2IjoiMiIsInBzIjoiVGVzdF9WTWVzcyIsImFkZCI6ImNkbi5leGFtcGxlLmNvbSIsInBvcnQiOiI0NDMiLCJpZCI6IjAwMDAwMDAwLTAwMDAtNDAwMC04MDAwLTAwMDAwMDAwMDAwMSIsImFpZCI6IjAiLCJzY3kiOiJhdXRvIiwibmV0Ijoid3MiLCJ0eXBlIjoibm9uZSIsImhvc3QiOiJ3cy5leGFtcGxlLmNvbSIsInBhdGgiOiIvdm1lc3MtYXJnbz9lZD0yNTYwIiwidGxzIjoidGxzIiwic25pIjoid3MuZXhhbXBsZS5jb20iLCJhbHBuIjoiIiwiZnAiOiJmaXJlZm94IiwiaW5zZWN1cmUiOiIwIn0=
hysteria2://00000000-0000-4000-8000-000000000001@203.0.113.20:34404?sni=www.bing.com&alpn=h3&insecure=1&allowInsecure=1#Test_Hy2
tuic://00000000-0000-4000-8000-000000000001%3A00000000-0000-4000-8000-000000000001@203.0.113.20:34403?sni=www.bing.com&alpn=h3&insecure=1&congestion_control=bbr#Test_TUIC
`
	obs, errs := ParseLinks(input)
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if len(obs) != 4 {
		t.Fatalf("expected 4 outbounds, got %d", len(obs))
	}
	if obs[0]["type"] != "vless" || obs[0]["flow"] != "xtls-rprx-vision" {
		t.Fatalf("bad vless outbound: %#v", obs[0])
	}
	tr, _ := obs[1]["transport"].(map[string]any)
	if obs[1]["type"] != "vmess" || obs[1]["security"] != "aes-128-gcm" || tr["path"] != "/vmess-argo" || tr["max_early_data"] != 2560 {
		t.Fatalf("bad vmess outbound: %#v", obs[1])
	}
	if obs[2]["type"] != "hysteria2" || obs[2]["server_port"] != 34404 {
		t.Fatalf("bad hy2 outbound: %#v", obs[2])
	}
	if obs[3]["type"] != "tuic" || obs[3]["congestion_control"] != "bbr" {
		t.Fatalf("bad tuic outbound: %#v", obs[3])
	}
}

func TestParseXhttpTrojanSSAndPinSHA256(t *testing.T) {
	input := `
vless://00000000-0000-4000-8000-000000000002@cdn.example.com:443?encryption=none&security=tls&type=xhttp&host=xhttp.example.com&path=%2Ftestpath&mode=auto#Test-xhttp
trojan://pass123@example.com:443?sni=example.com&type=ws&host=example.com&path=%2Ftr#Trojan-WS
ss://YWVzLTI1Ni1nY206c2VjcmV0@9.9.9.9:8388#SS-Node
hysteria2://pw@203.0.113.10:6583?sni=www.bing.com&alpn=h3&insecure=0&pinSHA256=abc123#Hy2-Pin
`
	nodes, errs := ParseLinksEx(input)
	if len(errs) != 0 || len(nodes) != 4 {
		t.Fatalf("unexpected parse result nodes=%d errs=%v", len(nodes), errs)
	}
	if nodes[0].Protocol != "vless-xhttp" || nodes[0].XrayOutbound == nil || nodes[0].Outbound["type"] != "socks" {
		t.Fatalf("bad xhttp node: %#v", nodes[0])
	}
	if nodes[1].Outbound["type"] != "trojan" || nodes[2].Outbound["type"] != "shadowsocks" {
		t.Fatalf("bad trojan/ss: %#v %#v", nodes[1], nodes[2])
	}
	tlsMap, _ := nodes[3].Outbound["tls"].(map[string]any)
	if tlsMap["insecure"] != true {
		t.Fatalf("expected pinSHA256 to enable insecure fallback, got %#v", tlsMap)
	}
}

func TestParseHTTPHTTPSAndSOCKS(t *testing.T) {
	input := `
http://TOKEN123456@by-us-fmt-5-edge-3.bringyour.com:7154#UR-ATT-OklahomaCity
https://alice:secret@proxy.example.com:8443?sni=edge.example.com&insecure=1#HTTPS-Edge
socks5://bob:pw99@socks.example.com:1080#S5-Direct
socks://dXNlcjE6cGFzczE=@socks2.example.com:1081#S5-B64User
`
	nodes, errs := ParseLinksEx(input)
	if len(errs) != 0 || len(nodes) != 4 {
		t.Fatalf("unexpected parse result nodes=%d errs=%v", len(nodes), errs)
	}
	if nodes[0].Outbound["type"] != "http" || nodes[0].Outbound["tag"] != "UR-ATT-OklahomaCity" ||
		nodes[0].Outbound["server"] != "by-us-fmt-5-edge-3.bringyour.com" || nodes[0].Outbound["server_port"] != 7154 ||
		nodes[0].Outbound["username"] != "TOKEN123456" || nodes[0].Outbound["password"] != "" {
		t.Fatalf("bad token-only http outbound: %#v", nodes[0].Outbound)
	}
	tlsMap, _ := nodes[1].Outbound["tls"].(map[string]any)
	if nodes[1].Outbound["type"] != "http" || tlsMap["enabled"] != true || tlsMap["server_name"] != "edge.example.com" || tlsMap["insecure"] != true {
		t.Fatalf("bad https outbound: %#v", nodes[1].Outbound)
	}
	if nodes[2].Outbound["type"] != "socks" || nodes[2].Outbound["username"] != "bob" || nodes[2].Outbound["password"] != "pw99" || nodes[2].Outbound["server_port"] != 1080 {
		t.Fatalf("bad socks5 outbound: %#v", nodes[2].Outbound)
	}
	if nodes[3].Outbound["type"] != "socks" || nodes[3].Outbound["username"] != "user1" || nodes[3].Outbound["password"] != "pass1" || nodes[3].Outbound["server_port"] != 1081 {
		t.Fatalf("bad base64 socks outbound: %#v", nodes[3].Outbound)
	}
}
