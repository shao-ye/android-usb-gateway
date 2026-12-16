#!/system/bin/sh
MODDIR=${0%/*}
LOG=/data/local/tmp/s8-gateway-service.log
WLOG=/data/local/tmp/s8-watchdog.log
LOGCFG="$MODDIR/s8-debug.conf"
# The two optional core writers share the 5 GiB total budget.
# Leave headroom for panel/service logs under the aggregate 5 GiB budget.
DEBUG_LOG_MAX_BYTES=2147483648
LOG_TOTAL_MAX_BYTES=5368709120
LOG_DAYFILE=/data/local/tmp/s8-log-day
PIDFILE=/data/local/tmp/s8-gateway.pid
PANELPID=/data/local/tmp/s8-panel.pid
XRAYPID=/data/local/tmp/s8-xray.pid
FRPCPID=/data/local/tmp/s8-frpc.pid
WATCHPID=/data/local/tmp/s8-watchdog.pid
USBIFFILE=/data/local/tmp/s8-usb-if
HOTSPOTIFFILE=/data/local/tmp/s8-hotspot-if
CELLIFFILE=/data/local/tmp/s8-cellular-if
CELLSYSFLAG=/data/local/tmp/s8-cell-sys-applied
CELLCONF="$MODDIR/s8-cellular.conf"
BLOCKMACFILE="$MODDIR/s8-blocked-macs.txt"
BIN=/data/local/tmp/s8-sing-box
PANELBIN=/data/local/tmp/s8-panel
XRAYBIN=/data/local/tmp/s8-xray
FRPCBIN=/data/local/tmp/s8-frpc
XRAYCFG="$MODDIR/s8-xray.json"
FRPCCFG="$MODDIR/frpc.toml"
EXEMPT_FILE="$MODDIR/exempt-packages.txt"

export ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER=true

# Gateway network settings
RNDIS_GW_IP="192.168.42.129"
RNDIS_CIDR="192.168.42.0/24"
RNDIS_DEV_MAC="02:42:42:00:00:01"
RNDIS_HOST_MAC="02:42:42:00:00:02"
# Optional secondary routed subnet behind the USB host (e.g. VMware VMnet)
EXTRA_SUBNET="192.168.101.0/24"
EXTRA_NEXTHOP="192.168.42.252"
# Optional LAN port forward: wlan0:<port> -> USB host ($EXTRA_NEXTHOP:<port>)
LAN_FWD_PORT="9080"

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

# Disable Wi-Fi suspend optimizations so screen-off DOZE_SUSPEND never sends SETSUSPENDMODE 1
# to Broadcom bcmdhd (which drops WPA2 EAPOL M2 handshakes on swlan0 Wi-Fi Sharing hotspot)
settings put global wifi_suspend_optimizations_enabled 0 >/dev/null 2>&1 || true
settings put global wifi_sleep_policy 2 >/dev/null 2>&1 || true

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

if [ -f "$MODDIR/frpc" ]; then
  rm -f "$FRPCBIN"
  cp "$MODDIR/frpc" "$FRPCBIN"
  chmod 755 "$FRPCBIN"
fi

killall dnsmasq 2>/dev/null || true

run_svc() {
  ASH_STANDALONE= /system/bin/sh /system/bin/svc "$@"
}

load_log_settings() {
  DEBUG_LOG_ENABLED=0
  if [ -f "$LOGCFG" ]; then
    while IFS='=' read -r k v; do
      k=$(echo "$k" | tr -d '\r ')
      v=$(echo "$v" | tr -d '\r ')
      [ "$k" = "ENABLED" ] && [ "$v" = "1" ] && DEBUG_LOG_ENABLED=1
    done < "$LOGCFG"
  fi
}

start_core_with_log() {
  bin="$1"
  cfg="$2"
  outfile="$3"
  pidfile="$4"
  load_log_settings
  if [ "$DEBUG_LOG_ENABLED" = "1" ]; then
    pipe="${outfile}.$$.$RANDOM.pipe"
    rm -f "$pipe"
    if mkfifo "$pipe" 2>/dev/null; then
      (
        /system/bin/head -c "$DEBUG_LOG_MAX_BYTES" "$pipe" > "$outfile"
        /system/bin/cat "$pipe" >/dev/null
        rm -f "$pipe"
      ) &
      "$bin" run -c "$cfg" >"$pipe" 2>&1 &
    else
      "$bin" run -c "$cfg" >/dev/null 2>&1 &
    fi
  else
    "$bin" run -c "$cfg" >/dev/null 2>&1 &
  fi
  echo $! > "$pidfile"
}

cleanup_logs() {
  today=$(date +%Y%m%d)
  previous=$(cat "$LOG_DAYFILE" 2>/dev/null)
  if [ -z "$previous" ]; then
    echo "$today" > "$LOG_DAYFILE"
  elif [ "$previous" != "$today" ]; then
    # Close writers before moving active files, so no old inode keeps receiving data.
    killall s8-sing-box s8-xray s8-panel 2>/dev/null || true
    sleep 1
    for f in /data/local/tmp/s8-gateway.log /data/local/tmp/s8-xray.log /data/local/tmp/s8-panel.log /data/local/tmp/s8-watchdog.log; do
      if [ -f "$f" ] && [ -s "$f" ]; then
        mv "$f" "$f.$previous" 2>/dev/null || : > "$f"
      fi
    done
    [ -f /data/local/tmp/s8-gateway-service.log ] && : > /data/local/tmp/s8-gateway-service.log
    echo "$today" > "$LOG_DAYFILE"
  fi

  # Rotated files older than three days are removed regardless of the debug switch.
  find /data/local/tmp -type f -name 's8-*.log.*' -mtime +3 -delete 2>/dev/null || true

  total=0
  for f in /data/local/tmp/s8-*.log /data/local/tmp/s8-*.log.*; do
    if [ -f "$f" ]; then
      size=$(stat -c %s "$f" 2>/dev/null || echo 0)
      case "$size" in ''|*[!0-9]*) size=0 ;; esac
      total=$((total + size))
    fi
  done
  if [ "$total" -gt "$LOG_TOTAL_MAX_BYTES" ]; then
    # The Go panel writer normally enforces this budget before every write.
    # This fallback also covers logs produced while the service is starting.
    for f in /data/local/tmp/s8-*.log /data/local/tmp/s8-*.log.*; do
      [ -f "$f" ] && : > "$f"
    done
  fi
}

# Wait up to 2s on xtables lock to avoid contention with netd on Android 10-15
ipt() {
  iptables -w 2 "$@"
}
ipt6() {
  ip6tables -w 2 "$@"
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

# Read optional dual-WAN cellular settings managed by s8-panel (ENABLED=1, LOCK_WIFI=1)
read_cellular_conf() {
  CELL_ENABLED=0
  CELL_LOCK_WIFI=0
  if [ -f "$CELLCONF" ]; then
    while IFS='=' read -r k v; do
      k=$(echo "$k" | tr -d '\r ')
      v=$(echo "$v" | tr -d '\r ')
      case "$k" in
        ENABLED) [ "$v" = "1" ] && CELL_ENABLED=1 ;;
        LOCK_WIFI) [ "$v" = "1" ] && CELL_LOCK_WIFI=1 ;;
      esac
    done < "$CELLCONF"
  fi
}

# Detect active cellular interface (rmnet_data0..7 / ccmni0..3) with an IPv4 address
detect_cellular_if() {
  for path in /sys/class/net/rmnet_data* /sys/class/net/ccmni*; do
    [ -d "$path" ] || continue
    cand=${path##*/}
    if ip link show dev "$cand" 2>/dev/null | grep -q "<.*UP"; then
      if ip -4 addr show dev "$cand" 2>/dev/null | grep -q "inet "; then
        echo "$cand"
        return 0
      fi
    fi
  done
  return 1
}

# Detect active WAN upstream interfaces (always include wlan0 plus current default-route cellular/ethernet dev)
detect_wan_ifs() {
  read_cellular_conf
  wans="wlan0"
  if [ "$CELL_ENABLED" = "1" ] && [ "$CELL_LOCK_WIFI" = "1" ]; then
    echo "$wans"
    return
  fi
  defdev=$(ip route get 8.8.8.8 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1); exit}}')
  if [ -n "$defdev" ] && [ "$defdev" != "lo" ] && [ "$defdev" != "$USB_IF" ] && [ "$defdev" != "wlan0" ]; then
    case "$defdev" in
      tun*|dummy*|rndis*|usb*|ncm*|swlan*|ap*|softap*) ;;
      *) wans="$wans $defdev" ;;
    esac
  fi
  echo "$wans"
}

# Detect active Wi-Fi Sharing / SoftAP hotspot interfaces across Android 9-15 (swlan0, ap0, softap0, wlan1/wlan2)
detect_hotspot_ifs() {
  wans=" $(detect_wan_ifs) "
  found=""
  for path in /sys/class/net/swlan* /sys/class/net/ap* /sys/class/net/softap* /sys/class/net/wlan1 /sys/class/net/wlan2; do
    [ -d "$path" ] || continue
    cand=${path##*/}
    [ "$cand" = "$USB_IF" ] && continue
    case "$wans" in
      *" $cand "*) continue ;;
    esac
    if ip link show dev "$cand" 2>/dev/null | grep -q "<.*UP"; then
      if ip -4 addr show dev "$cand" 2>/dev/null | grep -q "inet "; then
        found="$found $cand"
      fi
    fi
  done
  echo "$found"
}

# Resolve IPv4 subnet CIDR (e.g. 192.168.43.0/24) for a hotspot interface across main and netd tables
get_iface_subnet() {
  ifname="$1"
  sub=$(ip -4 route show dev "$ifname" proto kernel 2>/dev/null | awk '$1 ~ /\//{print $1; exit}')
  if [ -z "$sub" ]; then
    sub=$(ip -4 route show table all dev "$ifname" proto kernel 2>/dev/null | awk '$1 ~ /\//{print $1; exit}')
  fi
  if [ -z "$sub" ]; then
    ip_only=$(ip -4 addr show dev "$ifname" 2>/dev/null | awk '/inet /{print $2; exit}' | cut -d/ -f1)
    if [ -n "$ip_only" ]; then
      sub=$(echo "$ip_only" | awk -F. '{print $1"."$2"."$3".0/24"}')
    fi
  fi
  echo "$sub"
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

ensure_listener_guard() {
  set -- -o lo -m mark --mark 0xff/0xffff "$@"
  ipt -C OUTPUT "$@" 2>/dev/null || ipt -I OUTPUT 1 "$@"
}

ensure_rules() {
  ensure_listener_guard -p tcp --syn -m multiport --dports 12345:12347,15353:15354 -j REJECT --reject-with tcp-reset
  ensure_listener_guard -p udp -m multiport --dports 12345:12347,15353:15354 -j DROP
  detect_usb_if || true
  sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true
  sysctl -w net.ipv4.conf.all.rp_filter=0 >/dev/null 2>&1 || true
  sysctl -w "net.ipv4.conf.${USB_IF}.rp_filter=0" >/dev/null 2>&1 || true

  # Insert FORWARD rules at top (-I FORWARD 1) so they run before Android 10-15 tetherctrl_FORWARD / bw_FORWARD DROP
  read_cellular_conf
  for wan in $(detect_wan_ifs); do
    ipt -C FORWARD -i "$USB_IF" -o "$wan" -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$USB_IF" -o "$wan" -j ACCEPT 2>/dev/null || true
    ipt -C FORWARD -i "$wan" -o "$USB_IF" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$wan" -o "$USB_IF" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true
    ipt -t nat -C POSTROUTING -s "$RNDIS_CIDR" -o "$wan" -j MASQUERADE 2>/dev/null || ipt -t nat -A POSTROUTING -s "$RNDIS_CIDR" -o "$wan" -j MASQUERADE 2>/dev/null || true
    if [ -n "$EXTRA_SUBNET" ]; then
      ipt -t nat -C POSTROUTING -s "$EXTRA_SUBNET" -o "$wan" -j MASQUERADE 2>/dev/null || ipt -t nat -A POSTROUTING -s "$EXTRA_SUBNET" -o "$wan" -j MASQUERADE 2>/dev/null || true
    fi
  done

  # Optional LAN port forward: wlan0:$LAN_FWD_PORT -> USB host ($EXTRA_NEXTHOP:$LAN_FWD_PORT)
  # SNAT to $RNDIS_GW_IP avoids LAN/VPN subnet conflicts; inserted at top of FORWARD before tetherctrl_FORWARD DROP.
  if [ -n "$LAN_FWD_PORT" ] && [ -n "$EXTRA_NEXTHOP" ]; then
    ipt -t nat -C PREROUTING -i wlan0 -p tcp --dport "$LAN_FWD_PORT" -j DNAT --to-destination "${EXTRA_NEXTHOP}:${LAN_FWD_PORT}" 2>/dev/null || ipt -t nat -I PREROUTING 1 -i wlan0 -p tcp --dport "$LAN_FWD_PORT" -j DNAT --to-destination "${EXTRA_NEXTHOP}:${LAN_FWD_PORT}" 2>/dev/null || true
    ipt -t nat -C POSTROUTING -o "$USB_IF" -p tcp -d "$EXTRA_NEXTHOP" --dport "$LAN_FWD_PORT" -j SNAT --to-source "$RNDIS_GW_IP" 2>/dev/null || ipt -t nat -I POSTROUTING 1 -o "$USB_IF" -p tcp -d "$EXTRA_NEXTHOP" --dport "$LAN_FWD_PORT" -j SNAT --to-source "$RNDIS_GW_IP" 2>/dev/null || true
    ipt -C FORWARD -i wlan0 -o "$USB_IF" -p tcp -d "$EXTRA_NEXTHOP" --dport "$LAN_FWD_PORT" -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i wlan0 -o "$USB_IF" -p tcp -d "$EXTRA_NEXTHOP" --dport "$LAN_FWD_PORT" -j ACCEPT 2>/dev/null || true
    ipt -C FORWARD -i "$USB_IF" -o wlan0 -p tcp -s "$EXTRA_NEXTHOP" --sport "$LAN_FWD_PORT" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$USB_IF" -o wlan0 -p tcp -s "$EXTRA_NEXTHOP" --sport "$LAN_FWD_PORT" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true
  fi

  # Dual-WAN cellular support & strict anti-leak firewall when LOCK_WIFI=1
  if [ "$CELL_ENABLED" = "1" ]; then
    # Apply global Android cellular settings once per enable/boot to avoid spawning Java app_process every 5s
    if [ ! -f "$CELLSYSFLAG" ]; then
      if [ "$(settings get global mobile_data_always_on 2>/dev/null)" != "1" ]; then
        settings put global mobile_data_always_on 1 >/dev/null 2>&1 || true
      fi
      if [ "$(settings get global wifi_watchdog_poor_network_test_enabled 2>/dev/null)" != "0" ]; then
        settings put global wifi_watchdog_poor_network_test_enabled 0 >/dev/null 2>&1 || true
      fi
      touch "$CELLSYSFLAG" 2>/dev/null || true
    fi
    cell_if=$(detect_cellular_if 2>/dev/null || true)
    if [ -n "$cell_if" ]; then
      cell_ip=$(ip -4 addr show dev "$cell_if" 2>/dev/null | awk '/inet /{print $2; exit}')
      echo "$cell_if $cell_ip" > "$CELLIFFILE" 2>/dev/null || true
    else
      rm -f "$CELLIFFILE" 2>/dev/null || true
    fi
    if [ "$CELL_LOCK_WIFI" = "1" ]; then
      for cif in rmnet_data+ ccmni+; do
        ipt -D FORWARD -i "$USB_IF" -o "$cif" -j ACCEPT 2>/dev/null || true
        ipt -C FORWARD -i "$USB_IF" -o "$cif" -j DROP 2>/dev/null || ipt -I FORWARD 1 -i "$USB_IF" -o "$cif" -j DROP 2>/dev/null || true
      done
    else
      for cif in rmnet_data+ ccmni+; do
        ipt -D FORWARD -i "$USB_IF" -o "$cif" -j DROP 2>/dev/null || true
      done
    fi
  else
    rm -f "$CELLIFFILE" "$CELLSYSFLAG" 2>/dev/null || true
    for cif in rmnet_data+ ccmni+; do
      ipt -D FORWARD -i "$USB_IF" -o "$cif" -j DROP 2>/dev/null || true
    done
  fi

  # Block external access to Web panel, DNS, and local mixed proxy ports on all WAN interfaces
  for extif in wlan+ rmnet_data+ ccmni+ eth+; do
    ipt -C INPUT -i "$extif" -p tcp --dport 8090 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p tcp --dport 8090 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p udp --dport 15353 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p udp --dport 15353 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p tcp --dport 15353 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p tcp --dport 15353 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p tcp --dport 20000:29999 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p tcp --dport 20000:29999 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$extif" -p udp --dport 20000:29999 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$extif" -p udp --dport 20000:29999 -j DROP 2>/dev/null || true
  done
  for wanif in wlan0 rmnet_data+ ccmni+ eth+; do
    ipt -C INPUT -i "$wanif" -p udp --dport 15354 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$wanif" -p udp --dport 15354 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$wanif" -p tcp --dport 15354 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$wanif" -p tcp --dport 15354 -j DROP 2>/dev/null || true
  done

  # Redirect DNS from USB clients into sing-box dns-in (port 15353)
  ipt -t nat -C PREROUTING -i "$USB_IF" -p udp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || ipt -t nat -A PREROUTING -i "$USB_IF" -p udp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || true
  ipt -t nat -C PREROUTING -i "$USB_IF" -p tcp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || ipt -t nat -A PREROUTING -i "$USB_IF" -p tcp --dport 53 -j REDIRECT --to-ports 15353 2>/dev/null || true
  # Fail-closed DNS & IPv6 anti-leak shield on USB interface (redirected IPv4 DNS enters INPUT, never FORWARD)
  ipt -C FORWARD -i "$USB_IF" -p udp --dport 53 -j DROP 2>/dev/null || ipt -I FORWARD 1 -i "$USB_IF" -p udp --dport 53 -j DROP 2>/dev/null || true
  ipt -C FORWARD -i "$USB_IF" -p tcp --dport 53 -j DROP 2>/dev/null || ipt -I FORWARD 1 -i "$USB_IF" -p tcp --dport 53 -j DROP 2>/dev/null || true
  ipt6 -C FORWARD -i "$USB_IF" -j DROP 2>/dev/null || ipt6 -I FORWARD 1 -i "$USB_IF" -j DROP 2>/dev/null || true
  ipt6 -C INPUT -i "$USB_IF" -p udp --dport 53 -j DROP 2>/dev/null || ipt6 -I INPUT 1 -i "$USB_IF" -p udp --dport 53 -j DROP 2>/dev/null || true
  ipt6 -C INPUT -i "$USB_IF" -p tcp --dport 53 -j DROP 2>/dev/null || ipt6 -I INPUT 1 -i "$USB_IF" -p tcp --dport 53 -j DROP 2>/dev/null || true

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

  # Wi-Fi Sharing / SoftAP hotspot TPROXY chain (port 12347, mark 0x1) & DNS hijack (port 15354)
  if ! ipt -t mangle -L S8_AP_TPROXY -n >/dev/null 2>&1; then
    ipt -t mangle -N S8_AP_TPROXY 2>/dev/null || true
    ipt -t mangle -F S8_AP_TPROXY
    ipt -t mangle -A S8_AP_TPROXY -p tcp --dport 53 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -p udp --dport 53 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 0.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 10.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 100.64.0.0/10 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 127.0.0.0/8 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 169.254.0.0/16 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 172.16.0.0/12 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 192.168.0.0/16 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 224.0.0.0/4 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -d 240.0.0.0/4 -j RETURN
    ipt -t mangle -A S8_AP_TPROXY -p tcp -j TPROXY --on-port 12347 --tproxy-mark 0x1/0x1
    ipt -t mangle -A S8_AP_TPROXY -p udp -j TPROXY --on-port 12347 --tproxy-mark 0x1/0x1
  fi

  # Sync hotspot MAC blacklist chain (raw PREROUTING drops blocked devices before DHCP/DNS/TPROXY)
  ipt -t raw -N S8_AP_BLOCK 2>/dev/null || true
  ipt -t raw -F S8_AP_BLOCK 2>/dev/null || true
  if [ -f "$BLOCKMACFILE" ]; then
    while IFS= read -r bmac || [ -n "$bmac" ]; do
      bmac=$(echo "$bmac" | tr -d '\r ' | tr 'A-Z' 'a-z')
      [ -n "$bmac" ] || continue
      ipt -t raw -A S8_AP_BLOCK -m mac --mac-source "$bmac" -j DROP 2>/dev/null || true
    done < "$BLOCKMACFILE"
  fi

  ap_ifs=$(detect_hotspot_ifs)
  ap_state=""
  for apif in $ap_ifs; do
    ap_cidr_ip=$(ip -4 addr show dev "$apif" 2>/dev/null | awk '/inet /{print $2; exit}')
    ap_ip=$(echo "$ap_cidr_ip" | cut -d/ -f1)
    ap_sub=$(get_iface_subnet "$apif")
    [ -n "$ap_ip" ] && [ -n "$ap_sub" ] || continue
    ap_state="${ap_state}${apif} ${ap_cidr_ip} ${ap_sub}\n"

    ipt -t raw -C PREROUTING -i "$apif" -j S8_AP_BLOCK 2>/dev/null || ipt -t raw -I PREROUTING 1 -i "$apif" -j S8_AP_BLOCK 2>/dev/null || true

    sysctl -w "net.ipv4.conf.${apif}.rp_filter=0" >/dev/null 2>&1 || true
    ip route replace "$ap_sub" dev "$apif" src "$ap_ip" 2>/dev/null || true
    ip rule list | grep -q "to $ap_sub lookup main" || ip rule add to "$ap_sub" lookup main pref 9002 2>/dev/null || true

    for wan in $(detect_wan_ifs); do
      ipt -C FORWARD -i "$apif" -o "$wan" -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$apif" -o "$wan" -j ACCEPT 2>/dev/null || true
      ipt -C FORWARD -i "$wan" -o "$apif" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || ipt -I FORWARD 1 -i "$wan" -o "$apif" -m state --state RELATED,ESTABLISHED -j ACCEPT 2>/dev/null || true
      ipt -t nat -C POSTROUTING -s "$ap_sub" -o "$wan" -j MASQUERADE 2>/dev/null || ipt -t nat -A POSTROUTING -s "$ap_sub" -o "$wan" -j MASQUERADE 2>/dev/null || true
    done
    if [ "$CELL_ENABLED" = "1" ] && [ "$CELL_LOCK_WIFI" = "1" ]; then
      for cif in rmnet_data+ ccmni+; do
        ipt -D FORWARD -i "$apif" -o "$cif" -j ACCEPT 2>/dev/null || true
        ipt -C FORWARD -i "$apif" -o "$cif" -j DROP 2>/dev/null || ipt -I FORWARD 1 -i "$apif" -o "$cif" -j DROP 2>/dev/null || true
      done
    else
      for cif in rmnet_data+ ccmni+; do
        ipt -D FORWARD -i "$apif" -o "$cif" -j DROP 2>/dev/null || true
      done
    fi

    # Protect Web panel and USB-only ports from hotspot guests, while allowing redirected hotspot DNS (15354)
    ipt -C INPUT -i "$apif" -p tcp --dport 8090 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p tcp --dport 8090 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$apif" -p udp --dport 15353 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p udp --dport 15353 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$apif" -p tcp --dport 15353 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p tcp --dport 15353 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$apif" -p tcp --dport 20000:29999 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p tcp --dport 20000:29999 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$apif" -p udp --dport 20000:29999 -j DROP 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p udp --dport 20000:29999 -j DROP 2>/dev/null || true
    ipt -C INPUT -i "$apif" -p udp --dport 15354 -j ACCEPT 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p udp --dport 15354 -j ACCEPT 2>/dev/null || true
    ipt -C INPUT -i "$apif" -p tcp --dport 15354 -j ACCEPT 2>/dev/null || ipt -I INPUT 1 -i "$apif" -p tcp --dport 15354 -j ACCEPT 2>/dev/null || true

    if pidof s8-sing-box >/dev/null 2>&1; then
      ipt -t nat -C PREROUTING -i "$apif" -p udp --dport 53 -j REDIRECT --to-ports 15354 2>/dev/null || ipt -t nat -I PREROUTING 1 -i "$apif" -p udp --dport 53 -j REDIRECT --to-ports 15354 2>/dev/null || true
      ipt -t nat -C PREROUTING -i "$apif" -p tcp --dport 53 -j REDIRECT --to-ports 15354 2>/dev/null || ipt -t nat -I PREROUTING 1 -i "$apif" -p tcp --dport 53 -j REDIRECT --to-ports 15354 2>/dev/null || true
      ipt -C FORWARD -i "$apif" -p udp --dport 53 -j DROP 2>/dev/null || ipt -I FORWARD 1 -i "$apif" -p udp --dport 53 -j DROP 2>/dev/null || true
      ipt -C FORWARD -i "$apif" -p tcp --dport 53 -j DROP 2>/dev/null || ipt -I FORWARD 1 -i "$apif" -p tcp --dport 53 -j DROP 2>/dev/null || true
      ipt6 -C FORWARD -i "$apif" -j DROP 2>/dev/null || ipt6 -I FORWARD 1 -i "$apif" -j DROP 2>/dev/null || true
      ipt6 -C INPUT -i "$apif" -p udp --dport 53 -j DROP 2>/dev/null || ipt6 -I INPUT 1 -i "$apif" -p udp --dport 53 -j DROP 2>/dev/null || true
      ipt6 -C INPUT -i "$apif" -p tcp --dport 53 -j DROP 2>/dev/null || ipt6 -I INPUT 1 -i "$apif" -p tcp --dport 53 -j DROP 2>/dev/null || true
      ipt -t mangle -C PREROUTING -i "$apif" -p tcp -j S8_AP_TPROXY 2>/dev/null || ipt -t mangle -A PREROUTING -i "$apif" -p tcp -j S8_AP_TPROXY 2>/dev/null || true
      ipt -t mangle -C PREROUTING -i "$apif" -p udp -j S8_AP_TPROXY 2>/dev/null || ipt -t mangle -A PREROUTING -i "$apif" -p udp -j S8_AP_TPROXY 2>/dev/null || true
    else
      ipt -t nat -D PREROUTING -i "$apif" -p udp --dport 53 -j REDIRECT --to-ports 15354 2>/dev/null || true
      ipt -t nat -D PREROUTING -i "$apif" -p tcp --dport 53 -j REDIRECT --to-ports 15354 2>/dev/null || true
      ipt -D FORWARD -i "$apif" -p udp --dport 53 -j DROP 2>/dev/null || true
      ipt -D FORWARD -i "$apif" -p tcp --dport 53 -j DROP 2>/dev/null || true
      ipt6 -D FORWARD -i "$apif" -j DROP 2>/dev/null || true
      ipt6 -D INPUT -i "$apif" -p udp --dport 53 -j DROP 2>/dev/null || true
      ipt6 -D INPUT -i "$apif" -p tcp --dport 53 -j DROP 2>/dev/null || true
      ipt -t mangle -D PREROUTING -i "$apif" -p tcp -j S8_AP_TPROXY 2>/dev/null || true
      ipt -t mangle -D PREROUTING -i "$apif" -p udp -j S8_AP_TPROXY 2>/dev/null || true
    fi
  done
  if [ -n "$ap_state" ]; then
    printf "%b" "$ap_state" > "$HOTSPOTIFFILE" 2>/dev/null || true
  else
    rm -f "$HOTSPOTIFFILE" 2>/dev/null || true
  fi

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
      start_core_with_log "$XRAYBIN" "$XRAYCFG" /data/local/tmp/s8-xray.log "$XRAYPID"
      echo "[watchdog] $(date) xray pid $(cat "$XRAYPID" 2>/dev/null) started" >>"$WLOG"
    fi
  fi
  if [ -x "$BIN" ] && [ -f "$MODDIR/s8-gateway.json" ] && ! pidof s8-sing-box >/dev/null 2>&1; then
    sleep 2
    if ! pidof s8-sing-box >/dev/null 2>&1; then
      start_core_with_log "$BIN" "$MODDIR/s8-gateway.json" /data/local/tmp/s8-gateway.log "$PIDFILE"
      echo "[watchdog] $(date) sing-box pid $(cat "$PIDFILE" 2>/dev/null) started" >>"$WLOG"
    fi
  fi
  if [ -x "$PANELBIN" ] && ! pidof s8-panel >/dev/null 2>&1; then
    "$PANELBIN" -listen 0.0.0.0:8090 -config "$MODDIR/s8-gateway.json" -bin "$BIN" -pid "$PIDFILE" -log /data/local/tmp/s8-gateway.log -meta "$MODDIR/s8-panel-meta.json" -clash 127.0.0.1:9090 -xray-bin "$XRAYBIN" -xray-config "$XRAYCFG" -xray-pid "$XRAYPID" -xray-log /data/local/tmp/s8-xray.log </dev/null >/data/local/tmp/s8-panel.log 2>&1 &
    echo $! > "$PANELPID"
    echo "[watchdog] $(date) s8-panel pid $! started" >>"$WLOG"
  fi
  # Optional encrypted reverse tunnel (frpc) + loopback-only ADB TCP 5555 when frpc.toml is present
  if [ -f "$FRPCCFG" ] && [ -x "$FRPCBIN" ]; then
    ipt -C INPUT ! -i lo -p tcp --dport 5555 -j DROP 2>/dev/null || ipt -I INPUT 1 ! -i lo -p tcp --dport 5555 -j DROP 2>/dev/null || true
    ipt6 -C INPUT ! -i lo -p tcp --dport 5555 -j DROP 2>/dev/null || ipt6 -I INPUT 1 ! -i lo -p tcp --dport 5555 -j DROP 2>/dev/null || true
    if [ "$(getprop service.adb.tcp.port 2>/dev/null)" != "5555" ]; then
      setprop service.adb.tcp.port 5555 2>/dev/null || true
      stop adbd 2>/dev/null || true
      start adbd 2>/dev/null || true
      echo "[watchdog] $(date) adbd tcp 5555 (loopback-only) enabled" >>"$WLOG"
    fi
    if ! pidof s8-frpc >/dev/null 2>&1; then
      "$FRPCBIN" -c "$FRPCCFG" </dev/null >/data/local/tmp/s8-frpc.log 2>&1 &
      echo $! > "$FRPCPID"
      echo "[watchdog] $(date) frpc pid $! started" >>"$WLOG"
    fi
    if [ -x "$MODDIR/frpc-guard.sh" ]; then
      gpid=$(cat /data/local/tmp/s8-frpc-guard.pid 2>/dev/null)
      if [ -z "$gpid" ] || ! kill -0 "$gpid" 2>/dev/null; then
        nohup "$MODDIR/frpc-guard.sh" </dev/null >/dev/null 2>&1 &
        echo "[watchdog] $(date) frpc-guard started" >>"$WLOG"
      fi
    fi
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
rm -f "$CELLSYSFLAG" 2>/dev/null || true
cleanup_logs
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
  cleanup_counter=0
  while true; do
    sleep 5
    cleanup_counter=$((cleanup_counter + 1))
    if [ "$cleanup_counter" -ge 60 ]; then
      cleanup_counter=0
      cleanup_logs
    fi
    ensure_rndis || true
    ensure_rules
    ensure_services
    ensure_battery
  done
) </dev/null >/dev/null 2>&1 &
echo $! > "$WATCHPID"
