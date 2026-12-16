package sysinfo

import (
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type BatteryInfo struct {
	Available  bool    `json:"available"`
	Capacity   int     `json:"capacity"`
	Status     string  `json:"status"`
	ChargeType string  `json:"charge_type,omitempty"`
	TempC      float64 `json:"temp_c"`
	VoltageMV  int     `json:"voltage_mv"`
	CurrentMA  int     `json:"current_ma"`
	StoreMode  bool    `json:"store_mode"`
	SlateMode  bool    `json:"slate_mode"`
	HealthPct  int     `json:"health_pct,omitempty"`
}

func readTrimmed(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ReadBatteryInfo reads Android / Samsung power_supply sysfs metrics from dir.
func ReadBatteryInfo(dir string) BatteryInfo {
	var info BatteryInfo
	capStr, err := readTrimmed(filepath.Join(dir, "capacity"))
	if err != nil {
		return info
	}
	info.Available = true
	info.Capacity, _ = strconv.Atoi(capStr)
	info.Status, _ = readTrimmed(filepath.Join(dir, "status"))
	info.ChargeType, _ = readTrimmed(filepath.Join(dir, "charge_type"))
	if s, err := readTrimmed(filepath.Join(dir, "temp")); err == nil {
		if t, err := strconv.Atoi(s); err == nil {
			info.TempC = float64(t) / 10.0
		}
	}
	if s, err := readTrimmed(filepath.Join(dir, "voltage_now")); err == nil {
		if v, err := strconv.Atoi(s); err == nil {
			if v > 10000 {
				v /= 1000
			}
			info.VoltageMV = v
		}
	}
	if s, err := readTrimmed(filepath.Join(dir, "current_now")); err == nil {
		if c, err := strconv.Atoi(s); err == nil {
			if c >= 20000 || c <= -20000 {
				c /= 1000
			}
			info.CurrentMA = c
		}
	}
	if s, err := readTrimmed(filepath.Join(dir, "store_mode")); err == nil {
		info.StoreMode = s == "1"
	}
	if s, err := readTrimmed(filepath.Join(dir, "batt_slate_mode")); err == nil {
		info.SlateMode = s == "1"
	}
	if s, err := readTrimmed(filepath.Join(dir, "fg_asoc")); err == nil {
		info.HealthPct, _ = strconv.Atoi(s)
	}
	return info
}

type Device struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Iface    string `json:"iface"`
	Source   string `json:"source,omitempty"`
	State    string `json:"state"`
	Hostname string `json:"hostname,omitempty"`
	Alias    string `json:"alias,omitempty"`
	Outbound string `json:"outbound,omitempty"`
}

type HotspotInfo struct {
	Active bool   `json:"active"`
	Iface  string `json:"iface,omitempty"`
	IP     string `json:"ip,omitempty"`
	Subnet string `json:"subnet,omitempty"`
	SSID   string `json:"ssid,omitempty"`
}

type DHCPLease struct {
	IP       string
	MAC      string
	Hostname string
}

// ReadDHCPLeases parses dnsmasq lease files and returns a map keyed by IPv4 address.
func ReadDHCPLeases(paths ...string) map[string]DHCPLease {
	res := map[string]DHCPLease{}
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			mac, ip, host := strings.ToLower(fields[1]), fields[2], fields[3]
			ipObj := net.ParseIP(ip)
			if ipObj == nil || ipObj.To4() == nil {
				continue
			}
			if host == "*" {
				host = ""
			}
			prev := res[ip]
			prev.IP = ip
			if mac != "" && mac != "00:00:00:00:00:00" {
				prev.MAC = mac
			}
			if host != "" {
				prev.Hostname = host
			}
			res[ip] = prev
		}
	}
	return res
}

type CellularInfo struct {
	Active   bool   `json:"active"`
	Iface    string `json:"iface,omitempty"`
	IP       string `json:"ip,omitempty"`
	Operator string `json:"operator,omitempty"`
}

type StatusSnapshot struct {
	SingBoxRunning bool     `json:"sing_box_running"`
	SingBoxPID     int      `json:"sing_box_pid"`
	RndisIP        string   `json:"rndis_ip"`
	WlanIP         string   `json:"wlan_ip"`
	Devices        []Device `json:"devices"`
}

// IsUSBIface reports whether name is a Linux/Android USB tethering interface
// across Android 9 (rndis0) and Android 10-15 ConfigFS (rndis0 / usb0 / ncm0).
func IsUSBIface(name string) bool {
	return strings.HasPrefix(name, "rndis") || strings.HasPrefix(name, "usb") || strings.HasPrefix(name, "ncm")
}

// IsHotspotIface reports whether name is an Android Wi-Fi Sharing / SoftAP hotspot interface
// across Android 9-15 (Samsung swlan0, Qualcomm/MTK ap0/softap0, AOSP dual-STA/AP wlan1/wlan2).
func IsHotspotIface(name string) bool {
	if name == "" || name == "wlan0" || IsUSBIface(name) {
		return false
	}
	return strings.HasPrefix(name, "swlan") ||
		strings.HasPrefix(name, "ap") ||
		strings.HasPrefix(name, "softap") ||
		name == "wlan1" ||
		name == "wlan2"
}

func readIfaceIPv4Net(name string) (ipCIDR string, subnetCIDR string, ipOnly string) {
	iface, err := net.InterfaceByName(name)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return "", "", ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return "", "", ""
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok {
			ip4 := ipnet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			ones, _ := ipnet.Mask.Size()
			netIP := ip4.Mask(ipnet.Mask)
			return a.String(), netIP.String() + "/" + strconv.Itoa(ones), ip4.String()
		}
	}
	return "", "", ""
}

// DetectHotspot returns the currently active Android Wi-Fi Sharing / SoftAP hotspot interface and subnet.
func DetectHotspot() HotspotInfo {
	var candidates []string
	seen := map[string]bool{}
	addCand := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" && IsHotspotIface(name) && !seen[name] {
			seen[name] = true
			candidates = append(candidates, name)
		}
	}
	if b, err := os.ReadFile("/data/local/tmp/s8-hotspot-if"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 1 {
				addCand(fields[0])
			}
		}
	}
	for _, c := range []string{"swlan0", "swlan1", "ap0", "ap1", "softap0", "wlan1", "wlan2"} {
		addCand(c)
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, ifc := range ifaces {
			addCand(ifc.Name)
		}
	}
	for _, c := range candidates {
		if ipCIDR, subnet, _ := readIfaceIPv4Net(c); ipCIDR != "" {
			return HotspotInfo{
				Active: true,
				Iface:  c,
				IP:     ipCIDR,
				Subnet: subnet,
				SSID:   ReadHotspotSSID(),
			}
		}
	}
	return HotspotInfo{SSID: ReadHotspotSSID()}
}

// ReadHotspotSSID reads the configured SoftAP SSID from Android hostapd config files when readable.
func ReadHotspotSSID() string {
	for _, p := range []string{
		"/data/vendor/wifi/hostapd/hostapd_swlan0.conf",
		"/data/vendor/wifi/hostapd/hostapd.conf",
		"/data/misc/wifi/hostapd.conf",
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if ssid := parseHostapdSSID(string(b)); ssid != "" {
			return ssid
		}
	}
	return ""
}

func parseHostapdSSID(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ssid2=") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "ssid2="))
			raw = strings.Trim(raw, "\"")
			if dec, err := hex.DecodeString(raw); err == nil && len(dec) > 0 {
				return string(dec)
			}
		}
		if strings.HasPrefix(line, "ssid=") {
			if s := strings.TrimSpace(strings.TrimPrefix(line, "ssid=")); s != "" {
				return s
			}
		}
	}
	return ""
}

type tetherBinderMeta struct {
	startCode    int
	startHasPkg  bool
	stopCode     int
	stopHasPkg   bool
	resolved     bool
}

var (
	tetherBinderMu   sync.Mutex
	tetherBinderInfo tetherBinderMeta
)

var (
	reConst16 = regexp.MustCompile(`const/(?:16|4)\s+v\d+,\s+#\+(\d+)`)
)

// parseConnectivityTetherMeta parses oatdump --no-disassemble output for IConnectivityManager$Stub$Proxy
// to discover exact startTethering / stopTethering Binder transaction codes and parameter counts across OEM ROMs.
func parseConnectivityTetherMeta(dump string) tetherBinderMeta {
	var meta tetherBinderMeta
	lines := strings.Split(dump, "\n")
	mode := ""
	for _, line := range lines {
		if strings.Contains(line, "Proxy.startTethering(") {
			mode = "start"
			meta.startHasPkg = strings.Contains(line, "java.lang.String")
			continue
		}
		if strings.Contains(line, "Proxy.stopTethering(") {
			mode = "stop"
			meta.stopHasPkg = strings.Contains(line, "java.lang.String")
			continue
		}
		if mode != "" && strings.Contains(line, "return-void") {
			mode = ""
			continue
		}
		if mode == "" {
			continue
		}
		if m := reConst16.FindStringSubmatch(line); len(m) == 2 {
			code, _ := strconv.Atoi(m[1])
			if code > 0 {
				if mode == "start" {
					meta.startCode = code
				} else if mode == "stop" {
					meta.stopCode = code
				}
			}
		}
		if strings.Contains(line, "IBinder.transact(") {
			mode = ""
		}
	}
	if meta.startCode > 0 && meta.stopCode > 0 {
		meta.resolved = true
	}
	return meta
}

func resolveTetherBinderMeta() tetherBinderMeta {
	tetherBinderMu.Lock()
	defer tetherBinderMu.Unlock()
	if tetherBinderInfo.resolved {
		return tetherBinderInfo
	}
	for _, oat := range []string{
		"/system/framework/arm64/boot-framework.oat",
		"/system/framework/arm/boot-framework.oat",
	} {
		if _, err := os.Stat(oat); err != nil {
			continue
		}
		out, err := exec.Command("oatdump", "--oat-file="+oat, "--class-filter=IConnectivityManager", "--no-disassemble").Output()
		if err == nil {
			m := parseConnectivityTetherMeta(string(out))
			if m.resolved {
				tetherBinderInfo = m
				return tetherBinderInfo
			}
		}
	}
	return tetherBinderInfo
}

// ToggleHotspot turns Android Wi-Fi Sharing / SoftAP hotspot ON or OFF cleanly without disconnecting wlan0.
func ToggleHotspot(enable bool) (HotspotInfo, error) {
	sdk := 28
	if out, err := exec.Command("getprop", "ro.build.version.sdk").Output(); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil && v > 0 {
			sdk = v
		}
	}
	if enable {
		// Keep Samsung Wi-Fi Sharing enabled so turning on hotspot preserves wlan0 upstream Wi-Fi,
		// and disable Wi-Fi suspend optimizations so screen-off DOZE_SUSPEND never triggers
		// SETSUSPENDMODE 1 (which causes Broadcom bcmdhd swlan0 to drop WPA2 EAPOL handshakes).
		_ = exec.Command("settings", "put", "secure", "wifi_ap_wifi_sharing", "1").Run()
		_ = exec.Command("settings", "put", "global", "wifi_ap_wifi_sharing", "1").Run()
		_ = exec.Command("settings", "put", "global", "wifi_suspend_optimizations_enabled", "0").Run()
		_ = exec.Command("settings", "put", "global", "wifi_sleep_policy", "2").Run()
	}

	called := false
	// Android 11+ (SDK >= 30): prefer standard cmd tethering / cmd wifi
	if sdk >= 30 {
		if enable {
			if err := exec.Command("cmd", "tethering", "start-tethering", "wifi").Run(); err == nil {
				called = true
			}
		} else {
			if err := exec.Command("cmd", "tethering", "stop-tethering", "wifi").Run(); err == nil {
				called = true
			} else if err := exec.Command("cmd", "wifi", "stop-softap").Run(); err == nil {
				called = true
			}
		}
	}

	// Android 9-10 (or fallback): invoke IConnectivityManager.startTethering / stopTethering via resolved Binder code
	if !called {
		meta := resolveTetherBinderMeta()
		if !meta.resolved {
			return DetectHotspot(), fmt.Errorf("未能在当前系统框架中解析热点控制接口 (SDK=%d)", sdk)
		}
		var args []string
		if enable {
			args = []string{"call", "connectivity", strconv.Itoa(meta.startCode), "i32", "0", "i32", "0", "i32", "0"}
			if meta.startHasPkg {
				args = append(args, "s16", "com.android.settings")
			}
		} else {
			args = []string{"call", "connectivity", strconv.Itoa(meta.stopCode), "i32", "0"}
			if meta.stopHasPkg {
				args = append(args, "s16", "com.android.settings")
			}
		}
		if out, err := exec.Command("service", args...).CombinedOutput(); err != nil {
			return DetectHotspot(), fmt.Errorf("调用系统热点服务失败: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}

	// Wait up to 8s for swlan0/ap0 to reach the target state
	var hs HotspotInfo
	for i := 0; i < 20; i++ {
		time.Sleep(400 * time.Millisecond)
		hs = DetectHotspot()
		if hs.Active == enable {
			return hs, nil
		}
	}
	return hs, nil
}

// sendHostapdCmd sends a single control command to Android hostapd's Unix datagram socket (best-effort, <1s).
func sendHostapdCmd(iface, cmd string) (string, error) {
	ctrlDirs := []string{
		"/data/vendor/wifi/hostapd/ctrl",
		"/data/misc/wifi/hostapd",
	}
	ctrlPath := ""
	ctrlDir := ""
	for _, d := range ctrlDirs {
		p := filepath.Join(d, iface)
		if _, err := os.Stat(p); err == nil {
			ctrlPath = p
			ctrlDir = d
			break
		}
	}
	if ctrlPath == "" {
		return "", fmt.Errorf("hostapd ctrl socket not found for %s", iface)
	}
	localPath := filepath.Join(ctrlDir, fmt.Sprintf("s8_cli_%d_%d", os.Getpid(), time.Now().UnixNano()%100000))
	_ = os.Remove(localPath)
	defer os.Remove(localPath)

	laddr := &net.UnixAddr{Name: localPath, Net: "unixgram"}
	raddr := &net.UnixAddr{Name: ctrlPath, Net: "unixgram"}
	conn, err := net.DialUnix("unixgram", laddr, raddr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = os.Chmod(localPath, 0666)
	_ = os.Chown(localPath, 1010, 1010)
	_ = conn.SetDeadline(time.Now().Add(800 * time.Millisecond))
	if _, err := conn.Write([]byte(cmd)); err != nil {
		return "", err
	}
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(buf[:n])), nil
}

// ApplyHotspotMACBlock immediately applies or removes a hotspot MAC block using kernel raw PREROUTING
// plus best-effort hostapd 802.11 DENY_ACL / DEAUTHENTICATE so blocked devices are kicked immediately.
func ApplyHotspotMACBlock(mac, ip string, block bool) (deauthed bool) {
	mac = strings.ToLower(strings.TrimSpace(mac))
	if mac == "" {
		return false
	}
	hs := DetectHotspot()
	_ = exec.Command("iptables", "-w", "2", "-t", "raw", "-N", "S8_AP_BLOCK").Run()
	if hs.Active && hs.Iface != "" {
		if err := exec.Command("iptables", "-w", "2", "-t", "raw", "-C", "PREROUTING", "-i", hs.Iface, "-j", "S8_AP_BLOCK").Run(); err != nil {
			_ = exec.Command("iptables", "-w", "2", "-t", "raw", "-I", "PREROUTING", "1", "-i", hs.Iface, "-j", "S8_AP_BLOCK").Run()
		}
	}
	if block {
		if err := exec.Command("iptables", "-w", "2", "-t", "raw", "-C", "S8_AP_BLOCK", "-m", "mac", "--mac-source", mac, "-j", "DROP").Run(); err != nil {
			_ = exec.Command("iptables", "-w", "2", "-t", "raw", "-A", "S8_AP_BLOCK", "-m", "mac", "--mac-source", mac, "-j", "DROP").Run()
		}
		if hs.Active && hs.Iface != "" {
			if resp, err := sendHostapdCmd(hs.Iface, "DENY_ACL ADD_MAC "+mac); err == nil && strings.Contains(resp, "OK") {
				deauthed = true
			}
			if resp, err := sendHostapdCmd(hs.Iface, "DEAUTHENTICATE "+mac); err == nil && strings.Contains(resp, "OK") {
				deauthed = true
			}
			_, _ = sendHostapdCmd(hs.Iface, "DISASSOCIATE "+mac)
			if ip != "" {
				_ = exec.Command("ip", "neigh", "del", ip, "dev", hs.Iface).Run()
			}
		}
	} else {
		for i := 0; i < 5; i++ {
			if err := exec.Command("iptables", "-w", "2", "-t", "raw", "-D", "S8_AP_BLOCK", "-m", "mac", "--mac-source", mac, "-j", "DROP").Run(); err != nil {
				break
			}
		}
		if hs.Active && hs.Iface != "" {
			_, _ = sendHostapdCmd(hs.Iface, "DENY_ACL DEL_MAC "+mac)
		}
	}
	return deauthed
}

// DetectUSBIface returns the active USB tethering interface name (preferring
// one with an IPv4 address), falling back to "rndis0".
func DetectUSBIface() string {
	candidates := []string{"rndis0", "usb0", "ncm0"}
	if b, err := os.ReadFile("/data/local/tmp/s8-usb-if"); err == nil {
		if saved := strings.TrimSpace(string(b)); saved != "" && IsUSBIface(saved) {
			candidates = append([]string{saved}, candidates...)
		}
	}
	firstFound := ""
	for _, c := range candidates {
		if ip := ReadIfaceIP(c); ip != "" {
			return c
		}
		if firstFound == "" {
			if _, err := net.InterfaceByName(c); err == nil {
				firstFound = c
			}
		}
	}
	if firstFound != "" {
		return firstFound
	}
	return "rndis0"
}

// IsCellularIface reports whether name is an Android cellular data interface (rmnet_data*, ccmni*).
func IsCellularIface(name string) bool {
	return strings.HasPrefix(name, "rmnet_data") || strings.HasPrefix(name, "ccmni")
}

var (
	cellOpMu       sync.Mutex
	cellOpCached   string
	cellOpCachedAt time.Time
)

func readCellularOperator() string {
	cellOpMu.Lock()
	if !cellOpCachedAt.IsZero() && time.Since(cellOpCachedAt) < 60*time.Second {
		op := cellOpCached
		cellOpMu.Unlock()
		return op
	}
	cellOpMu.Unlock()

	var result string
	if out, err := exec.Command("getprop", "gsm.operator.alpha").Output(); err == nil {
		op := strings.Trim(strings.TrimSpace(string(out)), ",")
		for _, p := range strings.Split(op, ",") {
			if p = strings.TrimSpace(p); p != "" {
				result = p
				break
			}
		}
	}
	cellOpMu.Lock()
	cellOpCached = result
	cellOpCachedAt = time.Now()
	cellOpMu.Unlock()
	return result
}

// DetectCellular returns the currently active Android cellular interface and IPv4 address.
func DetectCellular() CellularInfo {
	var candidates []string
	seen := map[string]bool{}
	addCand := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" && IsCellularIface(name) && !seen[name] {
			seen[name] = true
			candidates = append(candidates, name)
		}
	}
	if b, err := os.ReadFile("/data/local/tmp/s8-cellular-if"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 1 {
				addCand(fields[0])
			}
		}
	}
	for _, c := range []string{"rmnet_data0", "rmnet_data1", "rmnet_data2", "rmnet_data3", "ccmni0", "ccmni1"} {
		addCand(c)
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, ifc := range ifaces {
			addCand(ifc.Name)
		}
	}
	var info CellularInfo
	info.Operator = readCellularOperator()
	for _, c := range candidates {
		if ipCIDR, _, _ := readIfaceIPv4Net(c); ipCIDR != "" {
			info.Active = true
			info.Iface = c
			info.IP = ipCIDR
			return info
		}
	}
	return info
}

// DetectWANIface returns the active upstream WAN interface (Wi-Fi, Ethernet, or cellular).
func DetectWANIface() string {
	for _, c := range []string{"wlan0", "eth0", "rmnet_data0", "rmnet_data1", "rmnet_data2", "ccmni0", "ccmni1"} {
		if ReadIfaceIP(c) != "" {
			return c
		}
	}
	return "wlan0"
}

func ReadDevices(arpPath, leasePath string) []Device {
	usbIf := DetectUSBIface()
	hs := DetectHotspot()
	hsGWIP := strings.SplitN(hs.IP, "/", 2)[0]
	byIP := map[string]Device{}
	if b, err := os.ReadFile(arpPath); err == nil {
		lines := strings.Split(string(b), "\n")
		for i, line := range lines {
			if i == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 6 {
				continue
			}
			ip, flags, mac, iface := fields[0], fields[2], fields[3], fields[5]
			ipObj := net.ParseIP(ip)
			if ipObj == nil || ipObj.To4() == nil || mac == "00:00:00:00:00:00" || flags == "0x0" {
				continue
			}
			if ip == hsGWIP {
				continue
			}
			source := ""
			if IsHotspotIface(iface) {
				source = "hotspot"
			} else if IsUSBIface(iface) || strings.HasPrefix(ip, "192.168.42.") {
				source = "usb"
			} else {
				continue
			}
			byIP[ip] = Device{IP: ip, MAC: mac, Iface: iface, Source: source, State: "ARP"}
		}
	}
	if b, err := os.ReadFile(leasePath); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			mac, ip, host := fields[1], fields[2], fields[3]
			d := byIP[ip]
			d.IP = ip
			if d.MAC == "" {
				d.MAC = mac
			}
			if d.Iface == "" {
				d.Iface = usbIf
			}
			if d.Source == "" {
				if IsHotspotIface(d.Iface) {
					d.Source = "hotspot"
				} else {
					d.Source = "usb"
				}
			}
			if host != "*" {
				d.Hostname = host
			}
			if d.State == "" {
				d.State = "DHCP"
			}
			byIP[ip] = d
		}
	}
	// Supplement with `ip neigh show dev <iface>` on Android for USB and active Wi-Fi hotspot interfaces
	readNeigh := func(ifName, source, skipIP string) {
		if ifName == "" {
			return
		}
		if out, err := exec.Command("ip", "neigh", "show", "dev", ifName).Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 4 {
					continue
				}
				ip := fields[0]
				if ip == skipIP {
					continue
				}
				ipObj := net.ParseIP(ip)
				if ipObj == nil || ipObj.To4() == nil {
					continue
				}
				d := byIP[ip]
				d.IP = ip
				d.Iface = ifName
				d.Source = source
				for idx, f := range fields {
					if f == "lladdr" && idx+1 < len(fields) {
						d.MAC = fields[idx+1]
					}
				}
				d.State = fields[len(fields)-1]
				byIP[ip] = d
			}
		}
	}
	readNeigh(usbIf, "usb", "")
	if hs.Active && hs.Iface != "" {
		readNeigh(hs.Iface, "hotspot", hsGWIP)
		// Enrich hotspot clients with hostnames/MACs from Android's dnsmasq.leases (without adding offline ghosts)
		leases := ReadDHCPLeases("/data/misc/dhcp/dnsmasq.leases")
		for ip, l := range leases {
			if d, exists := byIP[ip]; exists && d.Source == "hotspot" {
				if d.MAC == "" {
					d.MAC = l.MAC
				}
				if d.Hostname == "" && l.Hostname != "" {
					d.Hostname = l.Hostname
				}
				byIP[ip] = d
			}
		}
	}
	var list []Device
	for _, d := range byIP {
		list = append(list, d)
	}
	return list
}

func ReadIfaceIP(name string) string {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
			return a.String()
		}
	}
	return ""
}

func CheckPIDAlive(pidFile string) (int, bool) {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return 0, false
	}
	if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err == nil {
		return pid, true
	}
	return pid, false
}

func ReadTail(path string, maxLines int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}
