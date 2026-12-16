package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"

	"s8-panel/internal/balancer"
	"s8-panel/internal/config"
	"s8-panel/internal/server"
	"s8-panel/internal/syncer"
	"s8-panel/internal/updater"
)

// Version is stamped at build time via -ldflags "-X main.Version=vX.Y.Z".
var Version = "dev"

func main() {
	showVer := flag.Bool("version", false, "print panel version and exit")
	listen := flag.String("listen", "192.168.42.129:8090", "HTTP listen address")
	cfgPath := flag.String("config", "/data/adb/modules/s8_gateway/s8-gateway.json", "sing-box config path")
	binPath := flag.String("bin", "/data/local/tmp/s8-sing-box", "sing-box binary path")
	pidFile := flag.String("pid", "/data/local/tmp/s8-gateway.pid", "sing-box PID file")
	logPath := flag.String("log", "/data/local/tmp/s8-gateway.log", "sing-box log file")
	logControlPath := flag.String("log-control", "/data/adb/modules/s8_gateway/s8-debug.conf", "debug log control file")
	metaPath := flag.String("meta", "/data/adb/modules/s8_gateway/s8-panel-meta.json", "panel metadata file")
	syncPath := flag.String("sync-config", "/data/adb/modules/s8_gateway/s8-sync.json", "cloud sync settings file")
	clashAddr := flag.String("clash", "127.0.0.1:9090", "sing-box Clash API address")
	xrayBin := flag.String("xray-bin", "/data/local/tmp/s8-xray", "xray binary path for xhttp nodes")
	xrayCfg := flag.String("xray-config", "/data/adb/modules/s8_gateway/s8-xray.json", "xray config path")
	xrayPID := flag.String("xray-pid", "/data/local/tmp/s8-xray.pid", "xray PID file")
	xrayLog := flag.String("xray-log", "/data/local/tmp/s8-xray.log", "xray log file")
	allowAny := flag.Bool("allow-any-ip", false, "disable 192.168.42.x source IP check (testing only)")
	flag.Parse()
	if *showVer {
		fmt.Println(Version)
		return
	}

	mgr := &config.Manager{
		ConfigPath:     *cfgPath,
		SingBoxBin:     *binPath,
		PIDFile:        *pidFile,
		LogPath:        *logPath,
		LogControlPath: *logControlPath,
		MetaPath:       *metaPath,
		XrayBin:        *xrayBin,
		XrayConfigPath: *xrayCfg,
		XrayPIDFile:    *xrayPID,
		XrayLogPath:    *xrayLog,
	}
	mgr.CleanupLogs()
	if changed, err := mgr.NormalizeStoredConfig(); err != nil {
		log.Printf("[s8-panel] normalize config warning: %v", err)
	} else if changed {
		log.Printf("[s8-panel] normalized stored gateway configuration")
	}
	bal := balancer.NewEngine(mgr, *clashAddr)
	syncEng := syncer.NewEngine(mgr, *syncPath)
	updEng := updater.NewEngine(mgr, Version)
	mgr.OnChange = syncEng.NotifyChange
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bal.Start(ctx)

	srv := &server.Server{
		Mgr:        mgr,
		Balancer:   bal,
		Syncer:     syncEng,
		Updater:    updEng,
		ClashAddr:  *clashAddr,
		AllowAnyIP: *allowAny,
	}
	go srv.StartDeviceSync(ctx)
	go srv.StartSubscriptionAutoUpdater(ctx)

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("[s8-panel] %s listening on http://%s (config=%s)", Version, *listen, *cfgPath)
	if err := httpSrv.ListenAndServe(); err != nil {
		log.Fatalf("[s8-panel] server stopped: %v", err)
	}
}
