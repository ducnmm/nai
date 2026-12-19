package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// --- CDP Proxy (:9222 -> 127.0.0.1:9223) ---

func (d *Daemon) serveCDPProxy(ctx context.Context) {
	targetHost := fmt.Sprintf("127.0.0.1:%d", d.chromiumPort)
	client := &http.Client{Timeout: 15 * time.Second}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			d.proxyCDPWebSocket(w, r, targetHost)
			return
		}
		targetURL := "http://" + targetHost + r.URL.RequestURI()
		req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		req.Host = targetHost
		resp, err := client.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if r.Host != "" {
			body = bytes.ReplaceAll(body, []byte(targetHost), []byte(r.Host))
		}
		for k, vals := range resp.Header {
			if strings.EqualFold(k, "Content-Length") {
				continue
			}
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	})

	srv := &http.Server{Addr: fmt.Sprintf(":%d", d.cdpProxyPort), Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	go func() {
		log.Printf("CDP proxy listening on :%d -> %s", d.cdpProxyPort, targetHost)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("CDP proxy error: %v", err)
		}
	}()
}

func (d *Daemon) proxyCDPWebSocket(w http.ResponseWriter, r *http.Request, targetHost string) {
	upURL := "ws://" + targetHost + r.URL.RequestURI()
	upConn, _, err := websocket.Dial(r.Context(), upURL, &websocket.DialOptions{
		Host: targetHost,
	})
	if err != nil {
		http.Error(w, "upstream cdp dial failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer upConn.CloseNow()
	upConn.SetReadLimit(64 << 20)

	downConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer downConn.CloseNow()
	downConn.SetReadLimit(64 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	pipe := func(dst, src *websocket.Conn) {
		defer wg.Done()
		defer cancel()
		for {
			typ, data, err := src.Read(ctx)
			if err != nil {
				return
			}
			if err := dst.Write(ctx, typ, data); err != nil {
				return
			}
		}
	}
	go pipe(upConn, downConn)
	go pipe(downConn, upConn)
	wg.Wait()
}

// --- WebSocket VNC bridge (replaces Python websockify) ---

func (d *Daemon) handleVNC(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{"binary"},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(32 << 20)

	tcpConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", d.vncPort), 3*time.Second)
	if err != nil {
		_ = ws.Close(websocket.StatusInternalError, "vnc unreachable")
		return
	}
	defer tcpConn.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	wsNet := websocket.NetConn(ctx, ws, websocket.MessageBinary)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cancel()
		_, _ = io.Copy(tcpConn, wsNet)
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		_, _ = io.Copy(wsNet, tcpConn)
	}()
	wg.Wait()
}
