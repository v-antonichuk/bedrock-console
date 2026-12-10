package web

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// CertReloader serves the certificate on disk and reloads it when the file changes (Ansible renews it).
type CertReloader struct {
	CertFile, KeyFile string
	Log               *slog.Logger
	mu                sync.Mutex
	cert              *tls.Certificate
	mtime             time.Time
}

// Get is a tls.Config.GetCertificate callback.
func (c *CertReloader) Get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := os.Stat(c.CertFile)
	if err != nil {
		if c.cert != nil {
			return c.cert, nil
		}
		return nil, err
	}
	if c.cert == nil || st.ModTime().After(c.mtime) {
		cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
		if err != nil {
			if c.cert != nil {
				c.Log.Error("TLS reload failed, keeping the previous certificate", "err", err)
				return c.cert, nil
			}
			return nil, err
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return nil, fmt.Errorf("parse certificate: %w", err)
		}
		if left := time.Until(leaf.NotAfter); left < 30*24*time.Hour {
			c.Log.Warn("TLS certificate expires soon; run make apply in bedrock", "not_after", leaf.NotAfter)
		}
		c.cert, c.mtime = &cert, st.ModTime()
	}
	return c.cert, nil
}
