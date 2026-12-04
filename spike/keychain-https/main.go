// Throwaway spike (task 01, S1). Serves HTTPS with a certificate whose private key
// stays in the macOS Keychain. NOT production code, never merged into src/.
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

func main() {
	addr := flag.String("addr", ":5443", "listen address")
	keychain := flag.String("keychain", "/Library/Keychains/System.keychain", "keychain file")
	label := flag.String("label", "prl-spike-ec", "identity label (certificate CN)")
	pwfile := flag.String("pwfile", "", "file holding the keychain password; unlock inside this process (spike only)")
	reload := flag.Duration("reload", 5*time.Second, "re-resolve identity interval (renewal test)")
	flag.Parse()

	if *pwfile != "" {
		b, err := os.ReadFile(*pwfile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "FATAL: read pwfile:", err)
			os.Exit(1)
		}
		if err := unlockKeychain(*keychain, strings.TrimSpace(string(b))); err != nil {
			fmt.Fprintln(os.Stderr, "FATAL:", err)
			os.Exit(1)
		}
		log.Printf("keychain unlocked inside this process")
	}

	var cur atomic.Pointer[tls.Certificate]
	load := func() error {
		c, err := loadIdentity(*keychain, *label)
		if err != nil {
			return err
		}
		cur.Store(c)
		log.Printf("loaded identity label=%q serial=%s notAfter=%s", *label, c.Leaf.SerialNumber.Text(16), c.Leaf.NotAfter.Format(time.RFC3339))
		return nil
	}
	if err := load(); err != nil {
		fmt.Fprintln(os.Stderr, "FATAL:", err)
		os.Exit(1)
	}
	go func() {
		for range time.Tick(*reload) {
			if err := load(); err != nil {
				log.Printf("reload failed, keeping previous cert: %v", err)
			}
		}
	}()

	srv := &http.Server{
		Addr: *addr,
		TLSConfig: &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return cur.Load(), nil },
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "ok tls=%x serial=%s\n", r.TLS.Version, cur.Load().Leaf.SerialNumber.Text(16))
		}),
	}
	log.Printf("listening on https://localhost%s (pid %d, uid %d)", *addr, os.Getpid(), os.Getuid())
	log.Fatal(srv.ListenAndServeTLS("", ""))
}
