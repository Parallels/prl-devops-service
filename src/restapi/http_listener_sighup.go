package restapi

// SIGHUP triggers the live reloads (tasks 03 and 05): certificate source
// first, then the configuration file. Kept in its own small file on purpose
// (implementation guide §6 "Signals"): syscall.SIGHUP compiles on Windows
// but is never delivered there, so the same code runs on every platform and
// the Windows build simply never fires it.

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
)

// startSighupReloader subscribes to SIGHUP and runs the reloaders on every
// delivery. The returned stop function unsubscribes and terminates the
// goroutine; call it when the listener shuts down.
func startSighupReloader(l *HttpListener) func() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)

	stop := make(chan struct{})
	stopped := make(chan struct{})

	go func() {
		defer close(stopped)
		for {
			select {
			case <-signals:
				l.reloadOnSighup()
			case <-stop:
				signal.Stop(signals)
				return
			}
		}
	}()

	return func() {
		close(stop)
		<-stopped
	}
}

func (l *HttpListener) reloadOnSighup() {
	ctx := basecontext.NewBaseContext()

	if l.certReloader == nil {
		l.Logger.Warn("SIGHUP received but TLS is not enabled; nothing to reload for TLS")
	} else {
		swapped, err := l.certReloader.Reload(ctx)
		switch {
		case err != nil:
			l.Logger.Warn("SIGHUP certificate reload failed; previous certificate keeps serving: %v", err)
		case swapped:
			l.Logger.Info("SIGHUP certificate reload swapped the certificate")
		default:
			l.Logger.Info("SIGHUP certificate reload: source unchanged")
		}
	}

	report, err := config.GetFileReloader().Reload(ctx, false)
	switch {
	case err != nil:
		l.Logger.Warn("SIGHUP config reload failed; previous configuration keeps serving: %v", err)
	case report.Changed:
		l.Logger.Info("SIGHUP config reload applied %d key change(s)", len(report.Applied))
	default:
		l.Logger.Info("SIGHUP config reload: configuration unchanged")
	}
}
