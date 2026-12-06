#!/system/bin/sh
MODDIR=${0%/*}
LOG=/data/local/tmp/s8-gateway-service.log
WLOG=/data/local/tmp/s8-watchdog.log
PIDFILE=/data/local/tmp/s8-gateway.pid
PANELPID=/data/local/tmp/s8-panel.pid
XRAYPID=/data/local/tmp/s8-xray.pid
WATCHPID=/data/local/tmp/s8-watchdog.pid
USBIFFILE=/data/local/tmp/s8-usb-if
BIN=/data/local/tmp/s8-sing-box
PANELBIN=/data/local/tmp/s8-panel
XRAYBIN=/data/local/tmp/s8-xray
XRAYCFG="$MODDIR/s8-xray.json"
EXEMPT_FILE="$MODDIR/exempt-packages.txt"

# Gateway network settings
RNDIS_GW_IP="192.168.42.129"
RNDIS_CIDR="192.168.42.0/24"
RNDIS_DEV_MAC="02:42:42:00:00:01"
RNDIS_HOST_MAC="02:42:42:00:00:02"
# Optional secondary routed subnet behind the USB host (e.g. VMware VMnet)
EXTRA_SUBNET="192.168.101.0/24"
EXTRA_NEXTHOP="192.168.42.252"

SDK=$(getprop ro.build.version.sdk 2>/dev/null)
case "$SDK" in
  ''|*[!0-9]*) SDK=28 ;;
esac
USE_CONFIGFS=$(getprop sys.usb.configfs 2>/dev/null)
USB_IF="rndis0"

exec >>"$LOG" 2>&1
echo "[s8-gateway] service start $(date) sdk=$SDK configfs=${USE_CONFIGFS:-0}"

# Wait for Android boot completion (up to 45s)
i=0
while [ $i -lt 45 ]; do
  if [ "$(getprop sys.boot_completed)" = "1" ]; then
    break
  fi
  sleep 1
  i=$((i + 1))
done
sleep 3

# On Android 11+ (SDK >= 30), disable BPF tethering offload so USB client traffic always hits iptables TPROXY
if [ "$SDK" -ge 30 ]; then
  settings put global tether_offload_disabled 1 >/dev/null 2>&1 || true
fi

# Copy binaries into /data/local/tmp so upgrades never collide with running binaries
if [ -f "$MODDIR/sing-box" ]; then
  rm -f "$BIN"
  cp "$MODDIR/sing-box" "$BIN"
  chmod 755 "$BIN"
fi
[ -f "$MODDIR/s8-gateway.json" ] && chmod 600 "$MODDIR/s8-gateway.json"

if [ -f "$MODDIR/s8-panel" ]; then
  rm -f "$PANELBIN"
  cp "$MODDIR/s8-panel" "$PANELBIN"
  chmod 755 "$PANELBIN"
fi

if [ -f "$MODDIR/xray" ]; then
  rm -f "$XRAYBIN"
  cp "$MODDIR/xray" "$XRAYBIN"
  chmod 755 "$XRAYBIN"
fi

killall dnsmasq 2>/dev/null || true

run_svc() {
  ASH_STANDALONE= /system/bin/sh /system/bin/svc "$@"
}

# Wait up to 2s on xtables lock to avoid contention with netd on Android 10-15
ipt() {
  iptables -w 2 "$@"
}

# Detect active USB tethering interface across Android 9 (rndis0) and Android 10-15 (rndis0 / usb0 / ncm0)
detect_usb_if() {
  for cand in rndis0 usb0 ncm0; do
    if [ -d "/sys/class/net/$cand" ]; then
      USB_IF="$cand"
      echo "$USB_IF" > "$USBIFFILE" 2>/dev/null || true
      return 0
    fi
  done
  return 1
}

# Detect active WAN upstream interfaces (always include wlan0 plus current default-route cellular/ethernet dev)
detect_wan_ifs() {
  wans="wlan0"
  defdev=$(ip route get 8.8.8.8 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1); exit}}')
  if [ -n "$defdev" ] && [ "$defdev" != "lo" ] && [ "$defdev" != "$USB_IF" ] && [ "$defdev" != "wlan0" ]; then
    case "$defdev" in
      tun*|dummy*|rndis*|usb*|ncm*) ;;
      *) wans="$wans $defdev" ;;
    esac
  fi
  echo "$wans"
}

# Pin USB gadget MAC address on both Android 9 legacy sysfs and Android 10-15 ConfigFS
set_usb_gadget_mac() {
  # Android 9 legacy android_usb sysfs (e.g. Samsung Galaxy S8 / Snapdragon 835)
  if [ -w /sys/devices/virtual/android_usb/android0/f_rndis/ethaddr ]; then
    echo "$RNDIS_HOST_MAC" > /sys/devices/virtual/android_usb/android0/f_rndis/ethaddr 2>/dev/null || true
  fi
  # Android 10-15 ConfigFS usb_gadget (g1: rndis.* and ncm.*)
  for fn in /config/usb_gadget/g1/functions/rndis.* /config/usb_gadget/g1/functions/ncm.*; do
    [ -d "$fn" ] || continue
    [ -w "$fn/host_addr" ] && echo "$RNDIS_HOST_MAC" > "$fn/host_addr" 2>/dev/null || true
    [ -w "$fn/dev_addr" ] && echo "$RNDIS_DEV_MAC" > "$fn/dev_addr" 2>/dev/null || true
  done
}

# Read USB physical connection state across legacy android_usb and Android 10-15 UDC sysfs
get_usb_hw_state() {
  hw=$(cat /sys/devices/virtual/android_usb/android0/state 2>/dev/null)
  if [ -n "$hw" ]; then
    echo "$hw"
    return
  fi
  for udc in /sys/class/udc/*/state; do
    [ -r "$udc" ] || continue
    st=$(cat "$udc" 2>/dev/null)
    case "$st" in
      configured) echo "CONFIGURED"; return ;;
      "not attached") hw="DISCONNECTED" ;;
      *) [ -z "$hw" ] && hw="$st" ;;
    esac
  done
  echo "$hw"
}

# Resolve optional per-package proxy exemptions (one package name per line in exempt-packages.txt)
resolve_exempt_uids() {
  [ -f "$EXEMPT_FILE" ] || return 0
  while IFS= read -r pkg || [ -n "$pkg" ]; do
    pkg=$(echo "$pkg" | tr -d '\r' | sed 's/#.*//;s/^[[:space:]]*//;s/[[:space:]]*$//')
    [ -n "$pkg" ] || continue
    uid=$(awk -v p="$pkg" '$1==p{print $2; exit}' /data/system/packages.list 2>/dev/null)
    [ -n "$uid" ] && echo "$uid"
  done < "$EXEMPT_FILE"
}

ensure_rules() {
  detect_usb_if || true
  sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true
  sysctl -w net.ipv4.conf.all.rp_filter=0 >/dev/null 2>&1 || true
  sysctl -w "net.ipv4.conf.${USB_IF}.rp_filter=0" >/dev/null 2>&1 || true

  # Insert FORWARD rules at top (-I FORWARD 1) so they run before Android 10-15 tetherctrl_FORWARD / bw_FORWARD DROP
  for wan in $(detect_wan_ifs); do
    ipt -C FORWARD -i "$USB_IF" -o "$wan" -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$USB_IF" -o "$wan" -j ACCEPT 2>/dev/null || true
    ipt -C FORWARD -i "$wan" -o "$USB_IF" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$wan" -o "$USB_IF" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true
    ipt -t nat -C POSTROUTING -s "$RNDIS_CIDR" -o "$wan" -j MASQUERADE 2>/dev/null || ipt -t nat -A POSTROUTING -s "$RNDIS_CIDR" -o "$wan" -j MASQUERADE 2>/dev/null || true
    if [ -n "$EXTRA_SUBNET" ]; then
      ipt -t nat -C POSTROUTING -s "$EXTRA_SUBNET" -o "$wan" -j MASQUERADE 2>/dev/null || ipt -t nat -A POSTROUTING -s "$EXTRA_SUBNET" -o "$wan" -j MASQUERADE 2>/dev/null || true
    fi
  done

  # Block external access to Web panel, DNS, and local mixed proxy ports on all WAN interfaces
  for extif in wlan+ rmnet_data+ ccmni+ eth+; do
    ipt -C INPUT -i "$extif" -p tcp --dport 8090 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p tcp --dport 8090 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p udp --dport 15353 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p udp --dport 15353 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p tcp --dport 15353 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p tcp --dport 15353 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p tcp --dport 20000:29999 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p tcp --dport 20000:29999 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p udp --dport 20000:29999 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p udp --dport 20000:29999 -j DROP 2>/dev/null || true
  done

  # Redirect DNS from USB clients into sing-box dns-in (port 15353)
  ipt -t nat -C PREROUTING -i "$USB_IF" -p udp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || ipt -t nat -A PREROUTING -i "$USB_IF" -p udp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || true
  ipt -t nat -C PREROUTING -i "$USB_IF" -p tcp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || ipt -t nat -A PREROUTING -i "$USB_IF" -p tcp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || true

  # Policy routing table 100 -> local loopback for TPROXY (marks 0x1, 0x2, 0x4)
  # Priority 9000-9999 stays strictly ahead of Android netd rules (10000+)
  ip rule list | grep -q "to $RNDIS_CIDR lookup main" || ip rule add to "$RNDIS_CIDR" lookup main pref 9000 2>/dev/null || true
  if [ -n "$EXTRA_SUBNET" ]; then
    ip rule list | grep -q "to $EXTRA_SUBNET lookup main" || ip rule add to "$EXTRA_SUBNET" lookup main pref 9001 2>/dev/null || true
  fi
  ip rule list | grep -q "fwmark 0x4.*lookup 100" || ip rule add fwmark 4 table 100 pref 9997 2>/dev/null || true
  ip rule list | grep -q "fwmark 0x2.*lookup 100" || ip rule add fwmark 2 table 100 pref 9998 2>/dev/null || true
  ip rule list | grep -q "fwmark 0x1.*lookup 100" || ip rule add fwmark 1 table 100 pref 9999 2>/dev/null || true
  ip route replace local 0.0.0.0/0 dev lo table 100 2>/dev/null || true

  # USB client TPROXY chain (port 12345, mark 0x1)
  if ! ipt -t mangle -L S8_TPROXY -n >/dev/null 2>&1; then
    ipt -t mangle -N S8_TPROXY 2>/dev/null || true
    ipt -t mangle -F S8_TPROXY
    ipt -t mangle -A S8_TPROXY -p tcp --dport 53 -j RETURN
    ipt -t mangle -A S8_TPROXY -p udp --dport 53 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 0.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 10.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 100.64.0.0/10 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 127.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 169.254.0.0/16 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 172.16.0.0/12 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 192.168.0.0/16 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 224.0.0.0/4 -j RETURN
    ipt -t mangle -A S8_TPROXY -d 240.0.0.0/4 -j RETURN
    ipt -t mangle -A S8_TPROXY -p tcp -j TPROXY --on-port 12345 --tproxy-mark 0x1/0x1
    ipt -t mangle -A S8_TPROXY -p udp -j TPROXY --on-port 12345 --tproxy-mark 0x1/0x1
  fi
  ipt -t mangle -C PREROUTING -i "$USB_IF" -p tcp -j S8_TPROXY 2>/dev/null || ipt -t mangle -A PREROUTING -i "$USB_IF" -p tcp -j S8_TPROXY
  ipt -t mangle -C PREROUTING -i "$USB_IF" -p udp -j S8_TPROXY 2>/dev/null || ipt -t mangle -A PREROUTING -i "$USB_IF" -p udp -j S8_TPROXY

  # On-device Android apps transparent proxy (port 12346, mark 0x2 -> 0x4)
  # Exempts sing-box mark 0xff, root/system UIDs (<10000), VPN tun+, and packages in exempt-packages.txt
  exempt_uids=$(resolve_exempt_uids)
  need_rebuild_local=0
  if ! ipt -t mangle -S S8_LOCAL_OUT 2>/dev/null | grep -q -- "--dport 53 -j MARK"; then
    need_rebuild_local=1
  else
    for uid in $exempt_uids; do
      if ! ipt -t mangle -S S8_LOCAL_OUT 2>/dev/null | grep -q -- "--uid-owner ${uid} -j RETURN"; then
        need_rebuild_local=1
        break
      fi
    done
  fi
  if [ "$need_rebuild_local" = "1" ]; then
    ipt -t mangle -N S8_LOCAL_OUT 2>/dev/null || true
    ipt -t mangle -F S8_LOCAL_OUT
    ipt -t mangle -A S8_LOCAL_OUT -m mark --mark 0xff/0xffff -j RETURN
    for uid in $exempt_uids; do
      ipt -t mangle -A S8_LOCAL_OUT -m owner --uid-owner "$uid" -j RETURN
    done
    ipt -t mangle -A S8_LOCAL_OUT -o lo -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -o rndis+ -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -o usb+ -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -o ncm+ -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -o tun+ -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -o dummy+ -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -p udp --dport 53 -j MARK --set-mark 0x2
    ipt -t mangle -A S8_LOCAL_OUT -p tcp --dport 53 -j MARK --set-mark 0x2
    ipt -t mangle -A S8_LOCAL_OUT -d 0.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 10.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 100.64.0.0/10 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 127.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 169.254.0.0/16 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 172.16.0.0/12 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 192.168.0.0/16 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 224.0.0.0/4 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -d 240.0.0.0/4 -j RETURN
    ipt -t mangle -A S8_LOCAL_OUT -p tcp -m owner --uid-owner 10000-99999 -j MARK --set-mark 0x2
    ipt -t mangle -A S8_LOCAL_OUT -p udp -m owner --uid-owner 10000-99999 -j MARK --set-mark 0x2
  fi

  # Use 0x2 -> 0x4/0xffffffff so tcp_fwmark_accept replies (mark 0x4) never re-match mark 0x2 on lo
  ipt -t mangle -C PREROUTING -i lo -m mark --mark 0x2 -p tcp -j TPROXY --on-port 12346 --tproxy-mark 0x4/0xffffffff 2>/dev/null || ipt -t mangle -A PREROUTING -i lo -m mark --mark 0x2 -p tcp -j TPROXY --on-port 12346 --tproxy-mark 0x4/0xffffffff
  ipt -t mangle -C PREROUTING -i lo -m mark --mark 0x2 -p udp -j TPROXY --on-port 12346 --tproxy-mark 0x4/0xffffffff 2>/dev/null || ipt -t mangle -A PREROUTING -i lo -m mark --mark 0x2 -p udp -j TPROXY --on-port 12346 --tproxy-mark 0x4/0xffffffff

  if pidof s8-sing-box >/dev/null 2>&1; then
    ipt -t mangle -C OUTPUT -j S8_LOCAL_OUT 2>/dev/null || ipt -t mangle -A OUTPUT -j S8_LOCAL_OUT
  else
    ipt -t mangle -D OUTPUT -j S8_LOCAL_OUT 2>/dev/null || true
  fi
}

is_usb_tether_state() {
  case "$1" in
    *rndis*|*ncm*) return 0 ;;
    *) return 1 ;;
  esac
}

enable_usb_tether_function() {
  set_usb_gadget_mac
  if [ "$SDK" -ge 30 ]; then
    # Android 11-15: svc usb setFunctions rndis preserves adb automatically
    run_svc usb setFunctions rndis >>"$WLOG" 2>&1 || \
      run_svc usb setFunctions rndis,adb >>"$WLOG" 2>&1 || \
      run_svc usb setFunctions ncm >>"$WLOG" 2>&1 || true
  else
    # Android 9-10: explicit rndis,adb keeps ADB active
    run_svc usb setFunctions rndis,adb >>"$WLOG" 2>&1 || \
      run_svc usb setFunctions rndis >>"$WLOG" 2>&1 || true
  fi
}

ensure_rndis() {
  usb_state=$(getprop sys.usb.state 2>/dev/null)
  usb_cfg=$(getprop sys.usb.config 2>/dev/null)
  usb_hw=$(get_usb_hw_state)

  if ! detect_usb_if || ! is_usb_tether_state "$usb_state"; then
    # Avoid spawning app_process every 5s while cable is physically unplugged
    if [ "$usb_hw" = "DISCONNECTED" ] && is_usb_tether_state "$usb_cfg"; then
      return 1
    fi
    funcs=$(run_svc usb getFunctions 2>&1 | tr -d '\r\n ')
    if ! is_usb_tether_state "$funcs"; then
      echo "[watchdog] $(date) sdk=$SDK hw=[$usb_hw] state=[$usb_state] cfg=[$usb_cfg] funcs=[$funcs], enabling USB tether" >>"$WLOG"
      enable_usb_tether_function
      sleep 3
    fi
  fi

  if ! detect_usb_if; then
    return 1
  fi

  set_usb_gadget_mac
  if ! ip addr show dev "$USB_IF" | grep -q "$RNDIS_GW_IP/24" || ! ip link show dev "$USB_IF" | grep -q "<.*UP"; then
    ip link set "$USB_IF" address "$RNDIS_DEV_MAC" 2>/dev/null || true
    ip link set "$USB_IF" up 2>/dev/null || true
    ip addr flush dev "$USB_IF" 2>/dev/null || true
    ip addr add "$RNDIS_GW_IP/24" dev "$USB_IF" 2>/dev/null || true
    ip route replace "$RNDIS_CIDR" dev "$USB_IF" src "$RNDIS_GW_IP" 2>/dev/null || true
    echo "[watchdog] $(date) $USB_IF configured $RNDIS_GW_IP/24" >>"$WLOG"
  fi
  if [ -n "$EXTRA_SUBNET" ] && [ -n "$EXTRA_NEXTHOP" ]; then
    if ! ip route show "$EXTRA_SUBNET" 2>/dev/null | grep -q "dev $USB_IF"; then
      ip route replace "$EXTRA_SUBNET" via "$EXTRA_NEXTHOP" dev "$USB_IF" 2>/dev/null || true
    fi
  fi
  return 0
}

ensure_services() {
  if [ -f "$XRAYCFG" ] && [ -x "$XRAYBIN" ] && ! pidof s8-xray >/dev/null 2>&1; then
    sleep 1
    if ! pidof s8-xray >/dev/null 2>&1; then
      "$XRAYBIN" run -c "$XRAYCFG" > /data/local/tmp/s8-xray.log 2>&1 &
      echo $! > "$XRAYPID"
      echo "[watchdog] $(date) xray pid $! started" >>"$WLOG"
    fi
  fi
  if [ -x "$BIN" ] && [ -f "$MODDIR/s8-gateway.json" ] && ! pidof s8-sing-box >/dev/null 2>&1; then
    sleep 2
    if ! pidof s8-sing-box >/dev/null 2>&1; then
      "$BIN" run -c "$MODDIR/s8-gateway.json" > /data/local/tmp/s8-gateway.log 2>&1 &
      echo $! > "$PIDFILE"
      echo "[watchdog] $(date) sing-box pid $! started" >>"$WLOG"
    fi
  fi
  if [ -x "$PANELBIN" ] && ! pidof s8-panel >/dev/null 2>&1; then
    "$PANELBIN" -listen 0.0.0.0:8090 -config "$MODDIR/s8-gateway.json" -bin "$BIN" -pid "$PIDFILE" -log /data/local/tmp/s8-gateway.log -meta "$MODDIR/s8-panel-meta.json" -clash 127.0.0.1:9090 -xray-bin "$XRAYBIN" -xray-config "$XRAYCFG" -xray-pid "$XRAYPID" -xray-log /data/local/tmp/s8-xray.log </dev/null >/data/local/tmp/s8-panel.log 2>&1 &
    echo $! > "$PANELPID"
    echo "[watchdog] $(date) s8-panel pid $! started" >>"$WLOG"
  fi
}

ensure_battery() {
  # Samsung Retail Store Mode caps charge around 60%-70% on USB power to prevent Li-ion swelling during 24/7 operation
  if [ -w /sys/class/power_supply/battery/store_mode ]; then
    sm=$(cat /sys/class/power_supply/battery/store_mode 2>/dev/null)
    if [ "$sm" != "1" ]; then
      echo 1 > /sys/class/power_supply/battery/store_mode 2>/dev/null || true
      echo "[watchdog] $(date) battery store_mode=1 enabled" >>"$WLOG"
    fi
  fi
}

: > "$WLOG"
ensure_rules
ensure_rndis || true
ensure_services
ensure_rules
ensure_battery

if [ -f "$WATCHPID" ]; then
  oldpid=$(cat "$WATCHPID" 2>/dev/null)
  if [ -n "$oldpid" ] && [ "$oldpid" != "$$" ]; then
    kill "$oldpid" 2>/dev/null || true
  fi
fi

(
  while true; do
    sleep 5
    ensure_rndis || true
    ensure_rules
    ensure_services
    ensure_battery
  done
) </dev/null >/dev/null 2>&1 &
echo $! > "$WATCHPID"
