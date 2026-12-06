package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"s8-panel/internal/balancer"
	"s8-panel/internal/config"
	"s8-panel/internal/server"
	"s8-panel/internal/syncer"
)

func main() {
	listen := flag.String("listen", "192.168.42.129:8090", "HTTP listen address")
	cfgPath := flag.String("config", "/data/adb/modules/s8_gateway/s8-gateway.json", "sing-box config path")
	binPath := flag.String("bin", "/data/local/tmp/s8-sing-box", "sing-box binary path")
	pidFile := flag.String("pid", "/data/local/tmp/s8-gateway.pid", "sing-box PID file")
	logPath := flag.String("log", "/data/local/tmp/s8-gateway.log", "sing-box log file")
	metaPath := flag.String("meta", "/data/adb/modules/s8_gateway/s8-panel-meta.json", "panel metadata file")
	syncPath := flag.String("sync-config", "/data/adb/modules/s8_gateway/s8-sync.json", "cloud sync settings file")
	clashAddr := flag.String("clash", "127.0.0.1:9090", "sing-box Clash API address")
	xrayBin := flag.String("xray-bin", "/data/local/tmp/s8-xray", "xray binary path for xhttp nodes")
	xrayCfg := flag.String("xray-config", "/data/adb/modules/s8_gateway/s8-xray.json", "xray config path")
	xrayPID := flag.String("xray-pid", "/data/local/tmp/s8-xray.pid", "xray PID file")
	xrayLog := flag.String("xray-log", "/data/local/tmp/s8-xray.log", "xray log file")
	allowAny := flag.Bool("allow-any-ip", false, "disable 192.168.42.x source IP check (testing only)")
	flag.Parse()

	mgr := &config.Manager{
		ConfigPath:     *cfgPath,
		SingBoxBin:     *binPath,
		PIDFile:        *pidFile,
		LogPath:        *logPath,
		MetaPath:       *metaPath,
		XrayBin:        *xrayBin,
		XrayConfigPath: *xrayCfg,
		XrayPIDFile:    *xrayPID,
		XrayLogPath:    *xrayLog,
	}
	if changed, err := mgr.NormalizeStoredConfig(); err != nil {
		log.Printf("[s8-panel] normalize config warning: %v", err)
	} else if changed {
		log.Printf("[s8-panel] normalized legacy VMess auto security to aes-128-gcm")
	}
	bal := balancer.NewEngine(mgr, *clashAddr)
	syncEng := syncer.NewEngine(mgr, *syncPath)
	mgr.OnChange = syncEng.NotifyChange
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bal.Start(ctx)

	srv := &server.Server{
		Mgr:        mgr,
		Balancer:   bal,
		Syncer:     syncEng,
		ClashAddr:  *clashAddr,
		AllowAnyIP: *allowAny,
	}

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("[s8-panel] listening on http://%s (config=%s)", *listen, *cfgPath)
	if err := httpSrv.ListenAndServe(); err != nil {
		log.Fatalf("[s8-panel] server stopped: %v", err)
	}
}
