package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadBatteryInfo(t *testing.T) {
	if got := ReadBatteryInfo(filepath.Join(t.TempDir(), "missing")); got.Available {
		t.Fatalf("expected missing battery dir to return Available=false")
	}

	dir := t.TempDir()
	files := map[string]string{
		"capacity":        "65\n",
		"status":          "Charging\n",
		"charge_type":     "Slow\n",
		"temp":            "325\n",
		"voltage_now":     "3950000\n",
		"current_now":     "-180\n",
		"store_mode":      "1\n",
		"batt_slate_mode": "0\n",
		"fg_asoc":         "82\n",
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0644); err != nil {
			t.Fatal(err)
		}
	}

	got := ReadBatteryInfo(dir)
	if !got.Available || got.Capacity != 65 || got.Status != "Charging" || got.ChargeType != "Slow" {
		t.Fatalf("unexpected basic fields: %+v", got)
	}
	if got.TempC != 32.5 || got.VoltageMV != 3950 || got.CurrentMA != -180 {
		t.Fatalf("unexpected electrical metrics: %+v", got)
	}
	if !got.StoreMode || got.SlateMode || got.HealthPct != 82 {
		t.Fatalf("unexpected protection/health fields: %+v", got)
	}
}

func TestIsUSBIfaceAndReadDevicesMultiAndroid(t *testing.T) {
	for _, okName := range []string{"rndis0", "usb0", "ncm0", "rndis1"} {
		if !IsUSBIface(okName) {
			t.Fatalf("expected %s to be recognized as USB iface", okName)
		}
	}
	for _, badName := range []string{"wlan0", "rmnet_data0", "eth0", "lo"} {
		if IsUSBIface(badName) {
			t.Fatalf("did not expect %s to be recognized as USB iface", badName)
		}
	}

	dir := t.TempDir()
	arpPath := filepath.Join(dir, "arp")
	arpData := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.42.252   0x1         0x2         02:42:42:00:00:02     *        ncm0\n" +
		"192.168.42.10    0x1         0x2         00:0c:29:00:00:01     *        usb0\n" +
		"192.168.43.18    0x1         0x2         12:34:56:78:9a:bc     *        swlan0\n" +
		"192.168.1.1      0x1         0x2         aa:bb:cc:dd:ee:ff     *        wlan0\n"
	if err := os.WriteFile(arpPath, []byte(arpData), 0644); err != nil {
		t.Fatal(err)
	}
	devs := ReadDevices(arpPath, filepath.Join(dir, "no-leases"))
	if len(devs) != 3 {
		t.Fatalf("expected 3 devices (ncm0 + usb0 + swlan0), got %d: %+v", len(devs), devs)
	}
	srcByIP := map[string]string{}
	for _, d := range devs {
		srcByIP[d.IP] = d.Source
	}
	if srcByIP["192.168.42.252"] != "usb" || srcByIP["192.168.42.10"] != "usb" || srcByIP["192.168.43.18"] != "hotspot" {
		t.Fatalf("unexpected device sources: %+v", srcByIP)
	}

	for _, hsName := range []string{"swlan0", "swlan1", "ap0", "softap0", "wlan1", "wlan2"} {
		if !IsHotspotIface(hsName) {
			t.Fatalf("expected %s to be recognized as hotspot iface", hsName)
		}
	}
	for _, nonHS := range []string{"wlan0", "rndis0", "usb0", "ncm0", "rmnet_data0", "eth0", "lo", ""} {
		if IsHotspotIface(nonHS) {
			t.Fatalf("did not expect %s to be recognized as hotspot iface", nonHS)
		}
	}
}

func TestParseHostapdSSIDAndBinderMeta(t *testing.T) {
	if got := parseHostapdSSID("interface=swlan0\nssid2=416e64726f6964415038656432\nchannel=0\n"); got != "AndroidAP8ed2" {
		t.Fatalf("expected AndroidAP8ed2, got %q", got)
	}
	if got := parseHostapdSSID("interface=ap0\nssid=MyHotspot\n"); got != "MyHotspot" {
		t.Fatalf("expected MyHotspot, got %q", got)
	}
	sampleDump := `
  100: void android.net.IConnectivityManager$Stub$Proxy.startTethering(int, android.os.ResultReceiver, boolean, java.lang.String)
      0x0026: 1304 1e00 | const/16 v4, #+30
      0x0028: 7252 0036 | invoke-interface {v3, v4, v0, v1, v2}, boolean android.os.IBinder.transact(int, android.os.Parcel, android.os.Parcel, int)
  102: void android.net.IConnectivityManager$Stub$Proxy.stopTethering(int, java.lang.String)
      0x0015: 1303 1f00 | const/16 v3, #+31
      0x0018: 7254 0036 | invoke-interface {v2, v3, v0, v1, v4}, boolean android.os.IBinder.transact(int, android.os.Parcel, android.os.Parcel, int)
`
	meta := parseConnectivityTetherMeta(sampleDump)
	if !meta.resolved || meta.startCode != 30 || !meta.startHasPkg || meta.stopCode != 31 || !meta.stopHasPkg {
		t.Fatalf("unexpected binder meta: %+v", meta)
	}
}
