package uri

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// SubscriptionUsage holds parsed RFC/airport Subscription-Userinfo header values.
type SubscriptionUsage struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

// ParseSubscriptionUserinfo parses headers like:
// "upload=1234; download=5678; total=107374182400; expire=1799999999".
func ParseSubscriptionUserinfo(header string) *SubscriptionUsage {
	header = strings.TrimSpace(header)
	if header == "" {
		return nil
	}
	var u SubscriptionUsage
	found := false
	for _, part := range strings.Split(header, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v, err := strconv.ParseInt(strings.TrimSpace(kv[1]), 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "upload":
			u.Upload = v
			found = true
		case "download":
			u.Download = v
			found = true
		case "total":
			u.Total = v
			found = true
		case "expire":
			u.Expire = v
			found = true
		}
	}
	if !found {
		return nil
	}
	return &u
}

// ParseSubscription auto-detects and parses a subscription payload in any of:
//  1. sing-box JSON (full config with "outbounds" or bare outbound array)
//  2. Clash / Mihomo YAML ("proxies:" flow-style or block-style)
//  3. Base64-encoded or plaintext newline-separated proxy share URIs (Shadowrocket / V2Board / XBoard)
//
// Returns parsed nodes, detected format ("singbox-json", "clash-yaml", "base64-uri", "uri-list"), and warnings.
func ParseSubscription(raw string) ([]ParsedNode, string, []string) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if trimmed == "" {
		return nil, "", []string{"订阅内容为空"}
	}

	// 1. sing-box JSON (preferred native format — preserves AnyTLS & 1.14+ fields losslessly)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		nodes, warns, ok := parseSingBoxJSONSubscription(trimmed)
		if ok {
			return nodes, "singbox-json", warns
		}
	}

	// 2. Clash / Mihomo YAML
	if looksLikeClashYAML(trimmed) {
		nodes, warns := parseClashYAMLSubscription(trimmed)
		if len(nodes) > 0 || len(warns) > 0 {
			return nodes, "clash-yaml", warns
		}
	}

	// 3. Plaintext URI list (if already contains scheme://)
	if containsShareURI(trimmed) {
		nodes, errs := ParseLinksEx(trimmed)
		return nodes, "uri-list", errs
	}

	// 4. Base64-encoded URI list (Shadowrocket / standard airport subscription)
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, trimmed)
	if dec, err := decodeBase64Flexible(compact); err == nil {
		decodedStr := strings.TrimSpace(string(dec))
		if strings.HasPrefix(decodedStr, "{") || strings.HasPrefix(decodedStr, "[") {
			if nodes, warns, ok := parseSingBoxJSONSubscription(decodedStr); ok {
				return nodes, "singbox-json", warns
			}
		}
		if looksLikeClashYAML(decodedStr) {
			nodes, warns := parseClashYAMLSubscription(decodedStr)
			if len(nodes) > 0 {
				return nodes, "clash-yaml", warns
			}
		}
		if containsShareURI(decodedStr) {
			nodes, errs := ParseLinksEx(decodedStr)
			return nodes, "base64-uri", errs
		}
	}

	// Fallback: try line-by-line URI parsing to surface exact parse errors
	nodes, errs := ParseLinksEx(trimmed)
	return nodes, "uri-list", errs
}

func containsShareURI(s string) bool {
	lower := strings.ToLower(s)
	for _, p := range []string{"vless://", "vmess://", "trojan://", "ss://", "hysteria2://", "hy2://", "tuic://", "anytls://", "http://", "https://", "socks://", "socks5://", "socks5h://"} {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// supportedSingBoxProxyTypes lists real proxy outbound types accepted from sing-box JSON subscriptions.
var supportedSingBoxProxyTypes = map[string]bool{
	"vless":       true,
	"vmess":       true,
	"trojan":      true,
	"shadowsocks": true,
	"hysteria":    true,
	"hysteria2":   true,
	"tuic":        true,
	"anytls":      true,
	"http":        true,
	"socks":       true,
	"shadowtls":   true,
	"wireguard":   true,
	"ssh":         true,
}

func parseSingBoxJSONSubscription(trimmed string) ([]ParsedNode, []string, bool) {
	var rawObs []map[string]any
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &rawObs); err != nil {
			return nil, nil, false
		}
	} else {
		var doc map[string]any
		if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
			return nil, nil, false
		}
		arr, ok := doc["outbounds"].([]any)
		if !ok {
			// Also accept single outbound object
			if tp, _ := doc["type"].(string); supportedSingBoxProxyTypes[strings.ToLower(tp)] {
				rawObs = []map[string]any{doc}
			} else {
				return nil, nil, false
			}
		} else {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					rawObs = append(rawObs, m)
				}
			}
		}
	}

	// Collect kept proxy tags first so intra-subscription detour references can be preserved when valid.
	keptTags := map[string]bool{}
	var candidates []map[string]any
	for _, ob := range rawObs {
		tp := strings.ToLower(strings.TrimSpace(fmt.Sprint(ob["type"])))
		tag, _ := ob["tag"].(string)
		tag = strings.TrimSpace(tag)
		if tag == "" || !supportedSingBoxProxyTypes[tp] {
			continue
		}
		keptTags[tag] = true
		candidates = append(candidates, ob)
	}

	var nodes []ParsedNode
	var warns []string
	for _, src := range candidates {
		ob := deepCloneMap(src)
		tp := strings.ToLower(strings.TrimSpace(fmt.Sprint(ob["type"])))
		tag := strings.TrimSpace(fmt.Sprint(ob["tag"]))
		ob["type"] = tp
		ob["tag"] = tag

		// Sanitize gateway-incompatible or subscription-local fields so sing-box check succeeds cleanly.
		delete(ob, "bind_interface")
		delete(ob, "routing_mark")
		delete(ob, "domain_resolver")
		delete(ob, "domain_strategy")
		if d, _ := ob["detour"].(string); d != "" {
			if !keptTags[strings.TrimSpace(d)] {
				delete(ob, "detour")
			}
		}
		if sp, ok := ob["server_port"]; ok {
			if p := subAnyInt(sp); p > 0 {
				ob["server_port"] = p
			}
		}

		srv, _ := ob["server"].(string)
		port := subAnyInt(ob["server_port"])
		if srv == "" && tp != "wireguard" {
			warns = append(warns, fmt.Sprintf("跳过无效节点 %s: 缺少 server", tag))
			continue
		}
		nodes = append(nodes, ParsedNode{
			Outbound:   ob,
			Protocol:   tp,
			Server:     srv,
			ServerPort: port,
		})
	}
	return nodes, warns, true
}

func deepCloneMap(in map[string]any) map[string]any {
	raw, err := json.Marshal(in)
	if err != nil {
		out := make(map[string]any, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return in
	}
	return out
}

func subAnyInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		p, _ := strconv.Atoi(strings.TrimSpace(n))
		return p
	default:
		return 0
	}
}

func anyToBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return isTruthy(b)
	case int:
		return b != 0
	case float64:
		return b != 0
	default:
		return false
	}
}

func anyToStr(v any) string {
	if v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case float64:
		if s == float64(int64(s)) {
			return strconv.FormatInt(int64(s), 10)
		}
		return strconv.FormatFloat(s, 'f', -1, 64)
	case int:
		return strconv.Itoa(s)
	case bool:
		if s {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

// --- Lightweight Zero-Dependency Clash / Mihomo YAML Proxies Parser ---

func looksLikeClashYAML(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "proxies:" || strings.HasPrefix(t, "proxies:") {
			return true
		}
	}
	return false
}

func parseClashYAMLSubscription(raw string) ([]ParsedNode, []string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	inProxies := false
	proxiesIndent := -1

	var entries []map[string]any
	var cur map[string]any
	var curSubKey string
	var curSubIndent int
	var curSub2Key string
	var curSub2Indent int

	flushCur := func() {
		if len(cur) > 0 {
			entries = append(entries, cur)
			cur = nil
		}
		curSubKey = ""
		curSub2Key = ""
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := countLeadingSpaces(rawLine)
		if !inProxies {
			if trimmed == "proxies:" || strings.HasPrefix(trimmed, "proxies:") {
				inProxies = true
				proxiesIndent = indent
			}
			continue
		}
		// Exit proxies section once another top-level key starts at <= proxiesIndent
		if indent <= proxiesIndent && !strings.HasPrefix(trimmed, "-") {
			flushCur()
			break
		}

		// New list item inside proxies:
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			// Check if this is a list item belonging to a nested field (e.g. alpn:\n  - h2)
			if cur != nil && curSubKey != "" && indent > curSubIndent {
				val := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")))
				if existing, ok := cur[curSubKey].([]string); ok {
					cur[curSubKey] = append(existing, val)
				} else {
					cur[curSubKey] = []string{val}
				}
				continue
			}
			flushCur()
			body := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
			if strings.HasPrefix(body, "{") && strings.HasSuffix(body, "}") {
				if m := parseYAMLFlowMap(body); len(m) > 0 {
					entries = append(entries, m)
				}
				continue
			}
			cur = map[string]any{}
			if body != "" {
				if k, v, ok := splitYAMLKV(body); ok {
					cur[k] = parseYAMLScalarOrFlow(v)
				}
			}
			continue
		}

		if cur == nil {
			continue
		}
		k, v, ok := splitYAMLKV(trimmed)
		if !ok {
			continue
		}
		if curSubKey != "" && indent > curSubIndent {
			subMap, ok := cur[curSubKey].(map[string]any)
			if !ok {
				subMap = map[string]any{}
				cur[curSubKey] = subMap
			}
			if curSub2Key != "" && indent > curSub2Indent {
				sub2, ok := subMap[curSub2Key].(map[string]any)
				if !ok {
					sub2 = map[string]any{}
					subMap[curSub2Key] = sub2
				}
				sub2[k] = parseYAMLScalarOrFlow(v)
				continue
			}
			if v == "" {
				curSub2Key = k
				curSub2Indent = indent
				subMap[k] = map[string]any{}
			} else {
				curSub2Key = ""
				subMap[k] = parseYAMLScalarOrFlow(v)
			}
			continue
		}
		curSubKey = ""
		curSub2Key = ""
		if v == "" {
			curSubKey = k
			curSubIndent = indent
			cur[k] = map[string]any{}
		} else {
			cur[k] = parseYAMLScalarOrFlow(v)
		}
	}
	flushCur()

	var nodes []ParsedNode
	var warns []string
	for _, entry := range entries {
		n, err := convertClashProxyToSingBox(entry)
		if err != nil {
			warns = append(warns, err.Error())
			continue
		}
		nodes = append(nodes, n)
	}
	return nodes, warns
}

func countLeadingSpaces(s string) int {
	n := 0
	for _, r := range s {
		if r == ' ' {
			n++
		} else if r == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

func splitYAMLKV(s string) (string, string, bool) {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == ':' && !inSingle && !inDouble {
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				k := unquoteYAML(strings.TrimSpace(s[:i]))
				v := strings.TrimSpace(stripYAMLComment(s[i+1:]))
				return k, v, k != ""
			}
		}
	}
	return "", "", false
}

func stripYAMLComment(s string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '#' && !inSingle && !inDouble && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func parseYAMLScalarOrFlow(v string) any {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
		return parseYAMLFlowMap(v)
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		inner := strings.TrimSpace(v[1 : len(v)-1])
		if inner == "" {
			return []string{}
		}
		var out []string
		for _, item := range splitFlowTopLevel(inner) {
			u := unquoteYAML(item)
			if u != "" {
				out = append(out, u)
			}
		}
		return out
	}
	if v == "true" {
		return true
	}
	if v == "false" {
		return false
	}
	if !(strings.HasPrefix(v, "\"") || strings.HasPrefix(v, "'")) {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return unquoteYAML(v)
}

func parseYAMLFlowMap(s string) map[string]any {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	res := map[string]any{}
	for _, pair := range splitFlowTopLevel(inner) {
		k, v, ok := splitYAMLKV(pair)
		if ok {
			res[k] = parseYAMLScalarOrFlow(v)
		}
	}
	return res
}

func splitFlowTopLevel(s string) []string {
	var parts []string
	depth := 0
	inSingle, inDouble := false, false
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if !inSingle && !inDouble {
			switch c {
			case '{', '[':
				depth++
			case '}', ']':
				if depth > 0 {
					depth--
				}
			case ',':
				if depth == 0 {
					parts = append(parts, strings.TrimSpace(s[start:i]))
					start = i + 1
				}
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func convertClashProxyToSingBox(m map[string]any) (ParsedNode, error) {
	name := anyToStr(m["name"])
	tp := strings.ToLower(anyToStr(m["type"]))
	srv := anyToStr(m["server"])
	port := subAnyInt(m["port"])
	if name == "" || srv == "" || port < 1 || port > 65535 {
		return ParsedNode{}, fmt.Errorf("跳过无效 Clash 节点: name=%q type=%q", name, tp)
	}
	sni := anyToStr(m["servername"])
	if sni == "" {
		sni = anyToStr(m["sni"])
	}
	insecure := anyToBool(m["skip-cert-verify"])
	fp := anyToStr(m["client-fingerprint"])

	buildTLS := func(enabled bool) map[string]any {
		if !enabled {
			return nil
		}
		tls := map[string]any{"enabled": true}
		if sni != "" {
			tls["server_name"] = sni
		}
		if insecure {
			tls["insecure"] = true
		}
		if fp != "" {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if alpn, ok := m["alpn"].([]string); ok && len(alpn) > 0 {
			tls["alpn"] = alpn
		}
		if ro, ok := m["reality-opts"].(map[string]any); ok {
			pbk := anyToStr(ro["public-key"])
			if pbk != "" {
				reality := map[string]any{"enabled": true, "public_key": pbk}
				if sid := anyToStr(ro["short-id"]); sid != "" {
					reality["short_id"] = sid
				}
				tls["reality"] = reality
				if tls["utls"] == nil {
					tls["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
				}
			}
		}
		return tls
	}

	applyClashTransport := func(ob map[string]any) {
		netType := strings.ToLower(anyToStr(m["network"]))
		switch netType {
		case "ws":
			wsPath := "/"
			wsHost := ""
			if wo, ok := m["ws-opts"].(map[string]any); ok {
				if p := anyToStr(wo["path"]); p != "" {
					wsPath = p
				}
				if hdrs, ok := wo["headers"].(map[string]any); ok {
					wsHost = anyToStr(hdrs["Host"])
					if wsHost == "" {
						wsHost = anyToStr(hdrs["host"])
					}
				}
			}
			ob["transport"] = buildWSTransport(wsPath, wsHost)
		case "grpc":
			tr := map[string]any{"type": "grpc"}
			if goOpts, ok := m["grpc-opts"].(map[string]any); ok {
				if sn := anyToStr(goOpts["grpc-service-name"]); sn != "" {
					tr["service_name"] = sn
				}
			}
			ob["transport"] = tr
		case "h2", "http":
			tr := map[string]any{"type": "http"}
			if ho, ok := m["h2-opts"].(map[string]any); ok {
				if p := anyToStr(ho["path"]); p != "" {
					tr["path"] = p
				}
				if hs, ok := ho["host"].([]string); ok && len(hs) > 0 {
					tr["host"] = hs
				}
			}
			ob["transport"] = tr
		}
	}

	switch tp {
	case "ss", "shadowsocks":
		ob := map[string]any{
			"type":        "shadowsocks",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"method":      anyToStr(m["cipher"]),
			"password":    anyToStr(m["password"]),
		}
		return ParsedNode{Outbound: ob, Protocol: "shadowsocks", Server: srv, ServerPort: port}, nil

	case "vmess":
		sec := strings.ToLower(anyToStr(m["cipher"]))
		if sec == "" || sec == "auto" {
			sec = "aes-128-gcm"
		}
		ob := map[string]any{
			"type":        "vmess",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"uuid":        anyToStr(m["uuid"]),
			"security":    sec,
			"alter_id":    subAnyInt(m["alterId"]),
		}
		if tls := buildTLS(anyToBool(m["tls"])); tls != nil {
			ob["tls"] = tls
		}
		applyClashTransport(ob)
		return ParsedNode{Outbound: ob, Protocol: "vmess", Server: srv, ServerPort: port}, nil

	case "vless":
		ob := map[string]any{
			"type":        "vless",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"uuid":        anyToStr(m["uuid"]),
		}
		if flow := anyToStr(m["flow"]); flow != "" {
			ob["flow"] = flow
		}
		if tls := buildTLS(anyToBool(m["tls"]) || m["reality-opts"] != nil); tls != nil {
			ob["tls"] = tls
		}
		applyClashTransport(ob)
		return ParsedNode{Outbound: ob, Protocol: "vless", Server: srv, ServerPort: port}, nil

	case "trojan":
		ob := map[string]any{
			"type":        "trojan",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"password":    anyToStr(m["password"]),
			"tls":         buildTLS(true),
		}
		applyClashTransport(ob)
		return ParsedNode{Outbound: ob, Protocol: "trojan", Server: srv, ServerPort: port}, nil

	case "hysteria2":
		ob := map[string]any{
			"type":        "hysteria2",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"password":    anyToStr(m["password"]),
			"tls":         buildTLS(true),
		}
		if obfs := anyToStr(m["obfs"]); obfs != "" {
			ob["obfs"] = map[string]any{"type": obfs, "password": anyToStr(m["obfs-password"])}
		}
		return ParsedNode{Outbound: ob, Protocol: "hysteria2", Server: srv, ServerPort: port}, nil

	case "tuic":
		cc := anyToStr(m["congestion-controller"])
		if cc == "" {
			cc = "bbr"
		}
		ob := map[string]any{
			"type":               "tuic",
			"tag":                name,
			"server":             srv,
			"server_port":        port,
			"uuid":               anyToStr(m["uuid"]),
			"password":           anyToStr(m["password"]),
			"congestion_control": cc,
			"tls":                buildTLS(true),
		}
		return ParsedNode{Outbound: ob, Protocol: "tuic", Server: srv, ServerPort: port}, nil

	case "anytls":
		ob := map[string]any{
			"type":        "anytls",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"password":    anyToStr(m["password"]),
			"tls":         buildTLS(true),
		}
		return ParsedNode{Outbound: ob, Protocol: "anytls", Server: srv, ServerPort: port}, nil

	case "http":
		ob := map[string]any{
			"type":        "http",
			"tag":         name,
			"server":      srv,
			"server_port": port,
		}
		if u := anyToStr(m["username"]); u != "" {
			ob["username"] = u
			ob["password"] = anyToStr(m["password"])
		}
		if tls := buildTLS(anyToBool(m["tls"])); tls != nil {
			ob["tls"] = tls
		}
		return ParsedNode{Outbound: ob, Protocol: "http", Server: srv, ServerPort: port}, nil

	case "socks5":
		ob := map[string]any{
			"type":        "socks",
			"tag":         name,
			"server":      srv,
			"server_port": port,
			"version":     "5",
		}
		if u := anyToStr(m["username"]); u != "" {
			ob["username"] = u
			ob["password"] = anyToStr(m["password"])
		}
		return ParsedNode{Outbound: ob, Protocol: "socks", Server: srv, ServerPort: port}, nil

	default:
		return ParsedNode{}, fmt.Errorf("暂不支持的 Clash 节点协议 %q (%s)", tp, name)
	}
}
