package uri

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ParsedNode represents a parsed share URI with optional Xray sidecar outbound (for xhttp).
type ParsedNode struct {
	Outbound     map[string]any `json:"outbound"`
	XrayOutbound map[string]any `json:"xray_outbound,omitempty"`
	Protocol     string         `json:"protocol"`
	Server       string         `json:"server"`
	ServerPort   int            `json:"server_port"`
}

// ParseLinks parses one or more proxy share URIs (newline-separated) into sing-box outbound maps.
func ParseLinks(raw string) ([]map[string]any, []string) {
	nodes, errs := ParseLinksEx(raw)
	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Outbound)
	}
	return out, errs
}

// ParseLinksEx parses newline-separated share URIs, preserving Xray-only transports such as vless-xhttp.
func ParseLinksEx(raw string) ([]ParsedNode, []string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []ParsedNode
	var errs []string
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		n, err := ParseLinkEx(line)
		if err != nil {
			errs = append(errs, fmt.Sprintf("第 %d 行: %v", i+1, err))
			continue
		}
		out = append(out, n)
	}
	return out, errs
}

// ParseLink parses a single vless://, vmess://, trojan://, ss://, hysteria2://, hy2://, tuic://, http://, https://, socks://, socks5://, or socks5h:// link.
func ParseLink(link string) (map[string]any, error) {
	n, err := ParseLinkEx(link)
	if err != nil {
		return nil, err
	}
	return n.Outbound, nil
}

// ParseLinkEx parses a single share URI into a ParsedNode supporting both sing-box and xray-xhttp.
func ParseLinkEx(link string) (ParsedNode, error) {
	link = strings.TrimSpace(link)
	lower := strings.ToLower(link)
	switch {
	case strings.HasPrefix(lower, "vless://"):
		return parseVLESS(link)
	case strings.HasPrefix(lower, "vmess://"):
		return parseVMess(link)
	case strings.HasPrefix(lower, "trojan://"):
		return parseTrojan(link)
	case strings.HasPrefix(lower, "ss://"):
		return parseSS(link)
	case strings.HasPrefix(lower, "hysteria2://"), strings.HasPrefix(lower, "hy2://"):
		return parseHysteria2(link)
	case strings.HasPrefix(lower, "tuic://"):
		return parseTUIC(link)
	case strings.HasPrefix(lower, "anytls://"):
		return parseAnyTLS(link)
	case strings.HasPrefix(lower, "http://"):
		return parseHTTP(link, false)
	case strings.HasPrefix(lower, "https://"):
		return parseHTTP(link, true)
	case strings.HasPrefix(lower, "socks://"), strings.HasPrefix(lower, "socks5://"), strings.HasPrefix(lower, "socks5h://"):
		return parseSOCKS(link)
	default:
		return ParsedNode{}, fmt.Errorf("不支持的协议链接")
	}
}

func parsePort(raw string, def int) (int, error) {
	if raw == "" {
		return def, nil
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("无效端口: %q", raw)
	}
	return p, nil
}

func decodeFrag(u *url.URL, fallback string) string {
	name := strings.TrimSpace(u.Fragment)
	if name == "" {
		return fallback
	}
	if dec, err := url.PathUnescape(name); err == nil && dec != "" {
		return dec
	}
	return name
}

func splitList(raw string) []string {
	var res []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			res = append(res, p)
		}
	}
	return res
}

func isTruthy(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "1" || v == "true" || v == "yes"
}

func applyQueryTLSAndTransport(ob map[string]any, q url.Values, forceTLS bool) {
	sec := strings.ToLower(q.Get("security"))
	if sec == "tls" || sec == "reality" || (forceTLS && sec != "none") {
		tls := map[string]any{"enabled": true}
		if sni := q.Get("sni"); sni != "" {
			tls["server_name"] = sni
		}
		if fp := q.Get("fp"); fp != "" {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
			tls["alpn"] = alpn
		}
		if isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")) {
			tls["insecure"] = true
		}
		if sec == "reality" {
			reality := map[string]any{
				"enabled":    true,
				"public_key": q.Get("pbk"),
			}
			if sid := q.Get("sid"); sid != "" {
				reality["short_id"] = sid
			}
			tls["reality"] = reality
		}
		ob["tls"] = tls
	}

	netType := strings.ToLower(q.Get("type"))
	switch netType {
	case "ws", "httpupgrade":
		if netType == "httpupgrade" {
			tr := map[string]any{"type": "httpupgrade"}
			if p := q.Get("path"); p != "" {
				tr["path"] = p
			}
			if h := strings.TrimSpace(q.Get("host")); h != "" {
				tr["host"] = h
			}
			ob["transport"] = tr
		} else {
			ob["transport"] = buildWSTransport(q.Get("path"), q.Get("host"))
		}
	case "grpc":
		tr := map[string]any{"type": "grpc"}
		if sn := q.Get("serviceName"); sn != "" {
			tr["service_name"] = sn
		}
		ob["transport"] = tr
	case "http", "h2":
		tr := map[string]any{"type": "http"}
		if p := q.Get("path"); p != "" {
			tr["path"] = p
		}
		if h := splitList(q.Get("host")); len(h) > 0 {
			tr["host"] = h
		}
		ob["transport"] = tr
	}
}

func parseVLESS(link string) (ParsedNode, error) {
	u, err := url.Parse(link)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("VLESS URL 解析失败: %w", err)
	}
	uuid := u.User.Username()
	if uuid == "" {
		return ParsedNode{}, fmt.Errorf("VLESS 缺少 UUID")
	}
	host := u.Hostname()
	port, err := parsePort(u.Port(), 443)
	if err != nil || host == "" {
		return ParsedNode{}, fmt.Errorf("VLESS 地址或端口无效")
	}
	q := u.Query()
	netType := strings.ToLower(q.Get("type"))
	if netType == "xhttp" || netType == "splithttp" {
		return parseVLESSXhttp(u, q, host, port, uuid), nil
	}
	tag := decodeFrag(u, fmt.Sprintf("VLESS-%s:%d", host, port))

	ob := map[string]any{
		"type":        "vless",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"uuid":        uuid,
	}
	if flow := q.Get("flow"); flow != "" {
		ob["flow"] = flow
	}
	applyQueryTLSAndTransport(ob, q, false)
	return ParsedNode{Outbound: ob, Protocol: "vless", Server: host, ServerPort: port}, nil
}

func parseVLESSXhttp(u *url.URL, q url.Values, host string, port int, uuid string) ParsedNode {
	tag := decodeFrag(u, fmt.Sprintf("VLESS-xhttp-%s:%d", host, port))
	xhttpSettings := map[string]any{}
	if path := q.Get("path"); path != "" {
		xhttpSettings["path"] = path
	}
	if xhost := q.Get("host"); xhost != "" {
		xhttpSettings["host"] = xhost
	}
	if mode := q.Get("mode"); mode != "" && mode != "auto" {
		xhttpSettings["mode"] = mode
	}
	stream := map[string]any{
		"network":       "xhttp",
		"xhttpSettings": xhttpSettings,
		"sockopt":       map[string]any{"domainStrategy": "UseIPv4"},
	}

	sni := q.Get("sni")
	if sni == "" {
		sni = q.Get("host")
	}
	if sni == "" {
		sni = host
	}
	fp := q.Get("fp")
	if fp == "" {
		fp = "chrome"
	}
	switch strings.ToLower(q.Get("security")) {
	case "tls":
		stream["security"] = "tls"
		tls := map[string]any{
			"serverName":  sni,
			"fingerprint": fp,
		}
		if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
			tls["alpn"] = alpn
		}
		if isTruthy(q.Get("allowInsecure")) || isTruthy(q.Get("insecure")) {
			tls["allowInsecure"] = true
		}
		stream["tlsSettings"] = tls
	case "reality":
		stream["security"] = "reality"
		stream["realitySettings"] = map[string]any{
			"serverName":  sni,
			"fingerprint": fp,
			"publicKey":   q.Get("pbk"),
			"shortId":     q.Get("sid"),
			"spiderX":     q.Get("spx"),
		}
	}

	user := map[string]any{
		"id":         uuid,
		"encryption": "none",
	}
	if flow := q.Get("flow"); flow != "" {
		user["flow"] = flow
	}
	xrayOut := map[string]any{
		"protocol": "vless",
		"settings": map[string]any{
			"vnext": []any{map[string]any{
				"address": host,
				"port":    port,
				"users":   []any{user},
			}},
		},
		"streamSettings": stream,
	}
	singOut := map[string]any{
		"type":        "socks",
		"tag":         tag,
		"server":      "127.0.0.1",
		"server_port": 30000,
	}
	return ParsedNode{
		Outbound:     singOut,
		XrayOutbound: xrayOut,
		Protocol:     "vless-xhttp",
		Server:       host,
		ServerPort:   port,
	}
}

type vmessPayload struct {
	V        any    `json:"v"`
	PS       string `json:"ps"`
	Add      string `json:"add"`
	Port     any    `json:"port"`
	ID       string `json:"id"`
	Aid      any    `json:"aid"`
	Scy      string `json:"scy"`
	Net      string `json:"net"`
	Type     string `json:"type"`
	Host     string `json:"host"`
	Path     string `json:"path"`
	TLS      string `json:"tls"`
	SNI      string `json:"sni"`
	ALPN     string `json:"alpn"`
	FP       string `json:"fp"`
	Insecure any    `json:"insecure"`
}

func anyToInt(v any, def int) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		if x == "" {
			return def
		}
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err == nil {
			return n
		}
	}
	return def
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.StdEncoding.DecodeString(s)
}

// NormalizeVMessSecurity maps empty or "auto" VMess security to "aes-128-gcm"
// because sing-box downgrades "auto" over TLS to zero/none, which Argo/Xray backends often reject with EOF.
func NormalizeVMessSecurity(scy string) string {
	scy = strings.TrimSpace(scy)
	if scy == "" || strings.EqualFold(scy, "auto") {
		return "aes-128-gcm"
	}
	return scy
}

func parseVMess(link string) (ParsedNode, error) {
	b64 := strings.TrimPrefix(link, "vmess://")
	raw, err := decodeBase64Flexible(b64)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("VMess Base64 解码失败: %w", err)
	}
	var p vmessPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return ParsedNode{}, fmt.Errorf("VMess JSON 解析失败: %w", err)
	}
	port := anyToInt(p.Port, 443)
	if p.Add == "" || p.ID == "" || port < 1 || port > 65535 {
		return ParsedNode{}, fmt.Errorf("VMess 缺少必要字段 (add/port/id)")
	}
	tag := strings.TrimSpace(p.PS)
	if tag == "" {
		tag = fmt.Sprintf("VMess-%s:%d", p.Add, port)
	}
	scy := NormalizeVMessSecurity(p.Scy)
	ob := map[string]any{
		"type":        "vmess",
		"tag":         tag,
		"server":      p.Add,
		"server_port": port,
		"uuid":        p.ID,
		"security":    scy,
		"alter_id":    anyToInt(p.Aid, 0),
	}
	if strings.EqualFold(p.TLS, "tls") {
		tls := map[string]any{"enabled": true}
		sni := strings.TrimSpace(p.SNI)
		if sni == "" {
			sni = strings.TrimSpace(p.Host)
		}
		if sni != "" {
			tls["server_name"] = sni
		}
		if p.FP != "" {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": p.FP}
		}
		if alpn := splitList(p.ALPN); len(alpn) > 0 {
			tls["alpn"] = alpn
		}
		if ins, ok := p.Insecure.(string); ok && isTruthy(ins) {
			tls["insecure"] = true
		} else if insB, ok := p.Insecure.(bool); ok && insB {
			tls["insecure"] = true
		}
		ob["tls"] = tls
	}
	if strings.EqualFold(p.Net, "ws") {
		ob["transport"] = buildWSTransport(p.Path, p.Host)
	} else if strings.EqualFold(p.Net, "grpc") {
		tr := map[string]any{"type": "grpc"}
		if p.Path != "" {
			tr["service_name"] = p.Path
		}
		ob["transport"] = tr
	}
	return ParsedNode{Outbound: ob, Protocol: "vmess", Server: p.Add, ServerPort: port}, nil
}

func parseTrojan(link string) (ParsedNode, error) {
	u, err := url.Parse(link)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("Trojan URL 解析失败: %w", err)
	}
	password := u.User.Username()
	if pw, ok := u.User.Password(); ok {
		password += ":" + pw
	}
	host := u.Hostname()
	port, err := parsePort(u.Port(), 443)
	if err != nil || host == "" || password == "" {
		return ParsedNode{}, fmt.Errorf("Trojan 参数不完整")
	}
	q := u.Query()
	tag := decodeFrag(u, fmt.Sprintf("Trojan-%s:%d", host, port))
	ob := map[string]any{
		"type":        "trojan",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    password,
	}
	applyQueryTLSAndTransport(ob, q, true)
	return ParsedNode{Outbound: ob, Protocol: "trojan", Server: host, ServerPort: port}, nil
}

func parseSS(link string) (ParsedNode, error) {
	body := strings.TrimPrefix(link, "ss://")
	fragment := ""
	if i := strings.Index(body, "#"); i >= 0 {
		fragment = body[i+1:]
		body = body[:i]
	}
	if i := strings.Index(body, "?"); i >= 0 {
		if q, _ := url.ParseQuery(body[i+1:]); q.Get("plugin") != "" {
			return ParsedNode{}, fmt.Errorf("暂不支持带 plugin 插件的 ss 节点")
		}
		body = body[:i]
	}
	var method, password, server string
	var port int
	if i := strings.LastIndex(body, "@"); i >= 0 {
		userinfo, _ := url.QueryUnescape(body[:i])
		decoded, err := decodeBase64Flexible(userinfo)
		if err != nil {
			decoded = []byte(userinfo)
		}
		mp := strings.SplitN(string(decoded), ":", 2)
		if len(mp) != 2 {
			return ParsedNode{}, fmt.Errorf("ss 用户信息格式错误")
		}
		method, password = mp[0], mp[1]
		hostport := body[i+1:]
		j := strings.LastIndex(hostport, ":")
		if j < 0 {
			return ParsedNode{}, fmt.Errorf("ss 缺少端口")
		}
		server = strings.Trim(hostport[:j], "[]")
		port, _ = strconv.Atoi(hostport[j+1:])
	} else {
		decoded, err := decodeBase64Flexible(body)
		if err != nil {
			return ParsedNode{}, fmt.Errorf("ss Base64 解码失败: %w", err)
		}
		s := string(decoded)
		i := strings.LastIndex(s, "@")
		if i < 0 {
			return ParsedNode{}, fmt.Errorf("ss 链接格式错误")
		}
		mp := strings.SplitN(s[:i], ":", 2)
		if len(mp) != 2 {
			return ParsedNode{}, fmt.Errorf("ss 用户信息格式错误")
		}
		method, password = mp[0], mp[1]
		hostport := s[i+1:]
		j := strings.LastIndex(hostport, ":")
		if j < 0 {
			return ParsedNode{}, fmt.Errorf("ss 缺少端口")
		}
		server = strings.Trim(hostport[:j], "[]")
		port, _ = strconv.Atoi(hostport[j+1:])
	}
	if server == "" || port < 1 || port > 65535 || method == "" {
		return ParsedNode{}, fmt.Errorf("ss 参数不完整")
	}
	tag := strings.TrimSpace(fragment)
	if dec, err := url.PathUnescape(tag); err == nil && dec != "" {
		tag = dec
	}
	if tag == "" {
		tag = fmt.Sprintf("SS-%s:%d", server, port)
	}
	ob := map[string]any{
		"type":        "shadowsocks",
		"tag":         tag,
		"server":      server,
		"server_port": port,
		"method":      method,
		"password":    password,
	}
	return ParsedNode{Outbound: ob, Protocol: "shadowsocks", Server: server, ServerPort: port}, nil
}

func buildWSTransport(rawPath, host string) map[string]any {
	path := rawPath
	maxED := 0
	if idx := strings.Index(rawPath, "?"); idx >= 0 {
		basePath := rawPath[:idx]
		queryStr := rawPath[idx+1:]
		if qv, err := url.ParseQuery(queryStr); err == nil {
			if edStr := qv.Get("ed"); edStr != "" {
				if n, err := strconv.Atoi(edStr); err == nil && n > 0 {
					maxED = n
				}
				qv.Del("ed")
			}
			enc := qv.Encode()
			if enc != "" {
				path = basePath + "?" + enc
			} else {
				path = basePath
			}
		}
	}
	if path == "" {
		path = "/"
	}
	tr := map[string]any{
		"type": "ws",
		"path": path,
	}
	if strings.TrimSpace(host) != "" {
		tr["headers"] = map[string]any{"Host": strings.TrimSpace(host)}
	}
	if maxED > 0 {
		tr["max_early_data"] = maxED
		tr["early_data_header_name"] = "Sec-WebSocket-Protocol"
	}
	return tr
}

func parseHysteria2(link string) (ParsedNode, error) {
	u, err := url.Parse(link)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("Hysteria2 URL 解析失败: %w", err)
	}
	password := u.User.Username()
	if password == "" {
		password = u.User.String()
	}
	host := u.Hostname()
	port, err := parsePort(u.Port(), 443)
	if err != nil || host == "" || password == "" {
		return ParsedNode{}, fmt.Errorf("Hysteria2 参数不完整")
	}
	q := u.Query()
	tag := decodeFrag(u, fmt.Sprintf("Hysteria2-%s:%d", host, port))
	tls := map[string]any{"enabled": true}
	if sni := q.Get("sni"); sni != "" {
		tls["server_name"] = sni
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		tls["alpn"] = alpn
	} else {
		tls["alpn"] = []string{"h3"}
	}
	if isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")) || strings.TrimSpace(q.Get("pinSHA256")) != "" {
		tls["insecure"] = true
	}
	ob := map[string]any{
		"type":        "hysteria2",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    password,
		"tls":         tls,
	}
	if obfs := q.Get("obfs"); obfs != "" {
		ob["obfs"] = map[string]any{
			"type":     obfs,
			"password": q.Get("obfs-password"),
		}
	}
	return ParsedNode{Outbound: ob, Protocol: "hysteria2", Server: host, ServerPort: port}, nil
}

func parseTUIC(link string) (ParsedNode, error) {
	u, err := url.Parse(link)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("TUIC URL 解析失败: %w", err)
	}
	uuid := u.User.Username()
	password, _ := u.User.Password()
	if password == "" && strings.Contains(uuid, ":") {
		parts := strings.SplitN(uuid, ":", 2)
		uuid, password = parts[0], parts[1]
	}
	host := u.Hostname()
	port, err := parsePort(u.Port(), 443)
	if err != nil || host == "" || uuid == "" {
		return ParsedNode{}, fmt.Errorf("TUIC 参数不完整")
	}
	q := u.Query()
	tag := decodeFrag(u, fmt.Sprintf("TUIC-%s:%d", host, port))
	tls := map[string]any{"enabled": true}
	if sni := q.Get("sni"); sni != "" {
		tls["server_name"] = sni
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		tls["alpn"] = alpn
	} else {
		tls["alpn"] = []string{"h3"}
	}
	if isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")) {
		tls["insecure"] = true
	}
	cc := q.Get("congestion_control")
	if cc == "" {
		cc = "bbr"
	}
	ob := map[string]any{
		"type":               "tuic",
		"tag":                tag,
		"server":             host,
		"server_port":        port,
		"uuid":               uuid,
		"password":           password,
		"congestion_control": cc,
		"tls":                tls,
	}
	return ParsedNode{Outbound: ob, Protocol: "tuic", Server: host, ServerPort: port}, nil
}

func parseAnyTLS(link string) (ParsedNode, error) {
	u, err := url.Parse(link)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("AnyTLS URL 解析失败: %w", err)
	}
	password := u.User.Username()
	if password == "" {
		password = u.User.String()
	}
	host := u.Hostname()
	port, err := parsePort(u.Port(), 443)
	if err != nil || host == "" || password == "" {
		return ParsedNode{}, fmt.Errorf("AnyTLS 参数不完整")
	}
	q := u.Query()
	tag := decodeFrag(u, fmt.Sprintf("AnyTLS-%s:%d", host, port))
	tls := map[string]any{"enabled": true}
	if sni := strings.TrimSpace(q.Get("sni")); sni != "" {
		tls["server_name"] = sni
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		tls["alpn"] = alpn
	}
	if fp := strings.TrimSpace(q.Get("fp")); fp != "" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
	}
	if isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")) {
		tls["insecure"] = true
	}
	ob := map[string]any{
		"type":        "anytls",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"password":    password,
		"tls":         tls,
	}
	return ParsedNode{Outbound: ob, Protocol: "anytls", Server: host, ServerPort: port}, nil
}

func parseHTTP(link string, useTLS bool) (ParsedNode, error) {
	u, err := url.Parse(link)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("HTTP 代理 URL 解析失败: %w", err)
	}
	host := u.Hostname()
	defPort := 80
	if useTLS {
		defPort = 443
	}
	port, err := parsePort(u.Port(), defPort)
	if err != nil || host == "" {
		return ParsedNode{}, fmt.Errorf("HTTP 代理参数不完整")
	}
	prefix := "HTTP"
	if useTLS {
		prefix = "HTTPS"
	}
	tag := decodeFrag(u, fmt.Sprintf("%s-%s:%d", prefix, host, port))
	ob := map[string]any{
		"type":        "http",
		"tag":         tag,
		"server":      host,
		"server_port": port,
	}
	if u.User != nil {
		user := u.User.Username()
		pass, hasPass := u.User.Password()
		if user != "" {
			ob["username"] = user
			if hasPass || pass != "" {
				ob["password"] = pass
			} else {
				ob["password"] = ""
			}
		}
	}
	if p := strings.TrimSpace(u.Path); p != "" && p != "/" {
		ob["path"] = p
	}
	q := u.Query()
	if useTLS || isTruthy(q.Get("tls")) {
		tls := map[string]any{"enabled": true}
		if sni := strings.TrimSpace(q.Get("sni")); sni != "" {
			tls["server_name"] = sni
		}
		if isTruthy(q.Get("insecure")) || isTruthy(q.Get("allowInsecure")) {
			tls["insecure"] = true
		}
		ob["tls"] = tls
	}
	return ParsedNode{Outbound: ob, Protocol: "http", Server: host, ServerPort: port}, nil
}

func parseSOCKS(link string) (ParsedNode, error) {
	raw := strings.TrimSpace(link)
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return ParsedNode{}, fmt.Errorf("SOCKS URL 格式错误")
	}
	rest := raw[idx+3:]
	fragment := ""
	if hIdx := strings.Index(rest, "#"); hIdx >= 0 {
		fragment = rest[hIdx+1:]
		rest = rest[:hIdx]
	}
	// Support socks://BASE64(user:pass@host:port)#tag format (used by some proxy providers).
	if !strings.Contains(rest, ":") && !strings.Contains(rest, "@") {
		if dec, err := decodeBase64Flexible(rest); err == nil && strings.Contains(string(dec), ":") {
			raw = "socks5://" + string(dec)
			if fragment != "" {
				raw += "#" + fragment
			}
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ParsedNode{}, fmt.Errorf("SOCKS URL 解析失败: %w", err)
	}
	host := u.Hostname()
	port, err := parsePort(u.Port(), 1080)
	if err != nil || host == "" {
		return ParsedNode{}, fmt.Errorf("SOCKS 参数不完整")
	}
	tag := decodeFrag(u, fmt.Sprintf("SOCKS5-%s:%d", host, port))
	ob := map[string]any{
		"type":        "socks",
		"tag":         tag,
		"server":      host,
		"server_port": port,
		"version":     "5",
	}
	if u.User != nil {
		user := u.User.Username()
		pass, hasPass := u.User.Password()
		// Support socks://BASE64(user:pass)@host:port#tag (v2rayN / Shadowrocket style).
		if !hasPass && user != "" {
			if dec, err := decodeBase64Flexible(user); err == nil {
				if parts := strings.SplitN(string(dec), ":", 2); len(parts) == 2 && parts[0] != "" {
					user, pass, hasPass = parts[0], parts[1], true
				}
			}
		}
		if user != "" {
			ob["username"] = user
			if hasPass || pass != "" {
				ob["password"] = pass
			} else {
				ob["password"] = ""
			}
		}
	}
	return ParsedNode{Outbound: ob, Protocol: "socks", Server: host, ServerPort: port}, nil
}
