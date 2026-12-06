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
