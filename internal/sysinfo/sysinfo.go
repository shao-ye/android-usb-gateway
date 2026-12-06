package sysinfo

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	State    string `json:"state"`
	Hostname string `json:"hostname,omitempty"`
	Alias    string `json:"alias,omitempty"`
	Outbound string `json:"outbound,omitempty"`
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
			if !IsUSBIface(iface) && !strings.HasPrefix(ip, "192.168.42.") {
				continue
			}
			byIP[ip] = Device{IP: ip, MAC: mac, Iface: iface, State: "ARP"}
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
			if host != "*" {
				d.Hostname = host
			}
			if d.State == "" {
				d.State = "DHCP"
			}
			byIP[ip] = d
		}
	}
	// Supplement with `ip neigh show dev <usbIf>` on Android if /proc/net/arp misses state
	if out, err := exec.Command("ip", "neigh", "show", "dev", usbIf).Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			ip := fields[0]
			ipObj := net.ParseIP(ip)
			if ipObj == nil || ipObj.To4() == nil {
				continue
			}
			d := byIP[ip]
			d.IP = ip
			d.Iface = usbIf
			for idx, f := range fields {
				if f == "lladdr" && idx+1 < len(fields) {
					d.MAC = fields[idx+1]
				}
			}
			d.State = fields[len(fields)-1]
			byIP[ip] = d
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
