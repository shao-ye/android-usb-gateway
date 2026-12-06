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
