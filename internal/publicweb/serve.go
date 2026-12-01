package publicweb

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Listener is one public listener of its own: the rollout links'
// (PULSIX_ROLLOUT_LISTEN) or the status pages' (PULSIX_STATUS_LISTEN).
type Listener struct {
	// Name names the listener in the log ("rollout", "status").
	Name string
	Addr string
	// CertFile and KeyFile terminate TLS when both are set (reloaded when
	// the files change); without them the listener speaks plain HTTP for
	// a TLS-terminating proxy in front of it.
	CertFile, KeyFile string
	// ShutdownTimeout bounds the drain once the context ends.
	ShutdownTimeout time.Duration
}

// Serve serves h on l until ctx is cancelled. It binds before it returns,
// so a bind or certificate failure is an error the caller aborts the start
// with; the channel closes once the listener has drained. addr is the
// bound address.
func Serve(ctx context.Context, l Listener, h http.Handler) (done <-chan struct{}, addr net.Addr, err error) {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	if l.CertFile != "" {
		certs, err := NewCertReloader(l.CertFile, l.KeyFile)
		if err != nil {
			return nil, nil, err
		}
		srv.TLSConfig = certs.TLSConfig()
	}
	lis, err := net.Listen("tcp", l.Addr)
	if err != nil {
		return nil, nil, err
	}
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("public listener shutdown failed", "listener", l.Name, "err", err)
		}
		close(stopped)
	}()
	go func() {
		slog.Info("pulsix-manager public listener", "listener", l.Name, "addr", lis.Addr(), "tls", srv.TLSConfig != nil)
		var err error
		if srv.TLSConfig != nil {
			err = srv.ServeTLS(lis, "", "")
		} else {
			err = srv.Serve(lis)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("public listener stopped", "listener", l.Name, "err", err)
		}
	}()
	return stopped, lis.Addr(), nil
}
