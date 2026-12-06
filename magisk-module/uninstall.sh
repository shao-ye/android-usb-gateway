#!/system/bin/sh
if [ -w /sys/class/power_supply/battery/store_mode ]; then
  echo 0 > /sys/class/power_supply/battery/store_mode 2>/dev/null || true
fi
for pf in /data/local/tmp/s8-watchdog.pid /data/local/tmp/s8-gateway.pid /data/local/tmp/s8-panel.pid /data/local/tmp/s8-xray.pid; do
  if [ -f "$pf" ]; then
    kill "$(cat "$pf")" 2>/dev/null || true
  fi
done
