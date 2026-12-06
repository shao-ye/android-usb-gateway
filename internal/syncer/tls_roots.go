package syncer

import (
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"os"
	"path/filepath"
	"sync"
)

//go:embed cacerts.pem
var embeddedCACerts []byte

var (
	rootCAsOnce sync.Once
	rootCAsPool *x509.CertPool
)

// TLSConfig returns a TLS 1.2+ config backed by the system + embedded Mozilla Root CA pool.
func TLSConfig() *tls.Config {
	return syncTLSConfig()
}

func syncTLSConfig() *tls.Config {
	rootCAsOnce.Do(func() {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if len(embeddedCACerts) > 0 {
			pool.AppendCertsFromPEM(embeddedCACerts)
		}
		// Also load Android system CA directory if present.
		if entries, err := os.ReadDir("/system/etc/security/cacerts"); err == nil {
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				if b, err := os.ReadFile(filepath.Join("/system/etc/security/cacerts", ent.Name())); err == nil {
					pool.AppendCertsFromPEM(b)
				}
			}
		}
		rootCAsPool = pool
	})
	return &tls.Config{
		RootCAs:    rootCAsPool,
		MinVersion: tls.VersionTLS12,
	}
}
