#!/system/bin/sh
ui_print "- Installing Android USB RNDIS Transparent Gateway"

OLD_MOD="/data/adb/modules/s8_gateway"

# Preserve existing user configs on upgrade
for cfg in s8-gateway.json s8-xray.json s8-panel-meta.json s8-sync.json s8-debug.conf exempt-packages.txt s8-cellular.conf s8-blocked-macs.txt; do
  if [ -f "$OLD_MOD/$cfg" ] && [ ! -f "$MODPATH/$cfg" ]; then
    ui_print "- Preserving existing $cfg"
    cp -af "$OLD_MOD/$cfg" "$MODPATH/$cfg"
  fi
done

# Initialize default starter config on fresh install
if [ ! -f "$MODPATH/s8-gateway.json" ] && [ -f "$MODPATH/s8-gateway.example.json" ]; then
  ui_print "- Initializing starter s8-gateway.json"
  cp -af "$MODPATH/s8-gateway.example.json" "$MODPATH/s8-gateway.json"
fi

set_perm_recursive "$MODPATH" 0 0 0755 0644
for bin in service.sh uninstall.sh s8-panel sing-box xray; do
  [ -f "$MODPATH/$bin" ] && set_perm "$MODPATH/$bin" 0 0 0755
done
for sec in s8-gateway.json s8-xray.json s8-panel-meta.json s8-sync.json s8-debug.conf; do
  [ -f "$MODPATH/$sec" ] && set_perm "$MODPATH/$sec" 0 0 0600
done

ui_print "- Installation complete. Reboot and open http://192.168.42.129:8090"
