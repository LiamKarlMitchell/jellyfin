package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Client configuration comes from the environment (Jellyfin passes the
// container's environment to ffmpeg) or, when a variable is not set, from
// /etc/ffmpeg-relay.conf, which has "key=value" lines:
//
//	FFMPEG_RELAY_ADDR   / addr   host:port of the relay server (default host.docker.internal:8763)
//	FFMPEG_RELAY_TOKEN  / token  shared secret, must match the server's token
//	FFMPEG_RELAY_FALLBACK / fallback  local ffmpeg to run when the server is unreachable
//	                                (default: ffmpeg.local next to this binary, if present; "none" disables)
//	FFMPEG_RELAY_LOG    / log    log file for fallbacks (default /config/log/ffmpeg-relay.log, if /config/log exists)
func clientMain(args []string) int {
	fileCfg := readClientConfig(clientConfigPath)
	addr := firstNonEmpty(os.Getenv("FFMPEG_RELAY_ADDR"), fileCfg["addr"], "host.docker.internal:8763")
	token := firstNonEmpty(os.Getenv("FFMPEG_RELAY_TOKEN"), fileCfg["token"])
	cwd, _ := os.Getwd()

	fallback := fallbackPath(firstNonEmpty(os.Getenv("FFMPEG_RELAY_FALLBACK"), fileCfg["fallback"]))
	logPath := firstNonEmpty(os.Getenv("FFMPEG_RELAY_LOG"), fileCfg["log"], defaultLogPath)

	// While the server is known to be down, skip the connect timeout so that
	// Jellyfin's startup probes fall back immediately.
	var conn net.Conn
	err := errRecentlyDown
	if !recentlyDown() {
		conn, err = net.DialTimeout("tcp", addr, 2*time.Second)
	}
	if err != nil {
		markDown(err != errRecentlyDown)
		if fallback == "" {
			logLine(logPath, fmt.Sprintf("relay server %s unreachable (%v), no local fallback ffmpeg", addr, err))
			fmt.Fprintf(os.Stderr, "ffmpeg-relay: cannot reach relay server at %s: %v\n", addr, err)
			return 1
		}
		logLine(logPath, fmt.Sprintf("relay server %s unreachable (%v), running local %s %s", addr, err, fallback, strings.Join(args, " ")))
		fmt.Fprintf(os.Stderr, "ffmpeg-relay: relay server %s unreachable (%v), using local %s\n", addr, err, fallback)
		// Replaces this process, so Jellyfin's stdin keys, kill and exit code apply directly.
		if err := execFallback(fallback, args); err != nil {
			logLine(logPath, fmt.Sprintf("starting local fallback %s failed: %v", fallback, err))
			fmt.Fprintf(os.Stderr, "ffmpeg-relay: starting local fallback %s failed: %v\n", fallback, err)
		}
		return 1
	}
	clearDown()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(15 * time.Second)
	}
	// If we are killed with SIGKILL the kernel closes the socket and the
	// server kills the remote ffmpeg. For catchable signals do the same.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		<-sigs
		conn.Close()
		os.Exit(255)
	}()

	fw := &frameWriter{w: conn}
	if _, err := conn.Write([]byte(magic)); err != nil {
		fmt.Fprintf(os.Stderr, "ffmpeg-relay: %v\n", err)
		return 1
	}
	if err := fw.writeJSON(frameHeader, header{Token: token, Args: args, Cwd: cwd}); err != nil {
		fmt.Fprintf(os.Stderr, "ffmpeg-relay: %v\n", err)
		return 1
	}

	// Forward stdin: Jellyfin sends "q" to stop, and "p"/"u" (jellyfin-ffmpeg) to throttle.
	go func() {
		if err := pump(fw, frameStdin, os.Stdin); err == nil {
			_ = fw.write(frameStdinEOF, nil)
		}
	}()

	gotOutput := false
	for {
		t, p, err := readFrame(conn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ffmpeg-relay: connection to relay server lost: %v\n", err)
			return 1
		}
		switch t {
		case frameStdout:
			gotOutput = true
			if _, err := os.Stdout.Write(p); err != nil && err != io.ErrShortWrite {
				// Reader went away (e.g. Jellyfin only read stderr). Keep draining.
				_ = err
			}
		case frameStderr:
			gotOutput = true
			_, _ = os.Stderr.Write(p)
		case frameError:
			fmt.Fprintf(os.Stderr, "ffmpeg-relay: server error: %s\n", p)
			// The server refused or failed before ffmpeg produced anything
			// (bad token, ffmpeg.exe missing, ...): run locally instead.
			if !gotOutput && fallback != "" {
				conn.Close()
				logLine(logPath, fmt.Sprintf("relay server error (%s), running local %s %s", p, fallback, strings.Join(args, " ")))
				if err := execFallback(fallback, args); err != nil {
					logLine(logPath, fmt.Sprintf("starting local fallback %s failed: %v", fallback, err))
				}
				return 1
			}
		case frameExit:
			if len(p) != 4 {
				return 1
			}
			code := int32(binary.BigEndian.Uint32(p))
			return exitCode(code)
		}
	}
}

// exitCode squeezes a Windows exit code (e.g. -1094995529 for AVERROR_INVALIDDATA)
// into the 0..255 range of a POSIX exit status without ever turning a failure into 0.
func exitCode(code int32) int {
	if code == 0 {
		return 0
	}
	c := int(uint32(code) & 0xff)
	if c == 0 {
		return 1
	}
	return c
}

const clientConfigPath = "/etc/ffmpeg-relay.conf"

func readClientConfig(path string) map[string]string {
	cfg := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return cfg
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			cfg[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return cfg
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

const (
	defaultLogPath = "/config/log/ffmpeg-relay.log"
	downMarker     = "/tmp/ffmpeg-relay.down"
	downFor        = 30 * time.Second
)

var errRecentlyDown = errors.New("server was unreachable less than 30s ago")

// fallbackPath resolves the local ffmpeg used when the relay server cannot be reached.
func fallbackPath(configured string) string {
	if strings.EqualFold(configured, "none") {
		return ""
	}
	if configured != "" {
		return configured
	}
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	p := filepath.Join(filepath.Dir(self), "ffmpeg.local")
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return ""
}

func recentlyDown() bool {
	st, err := os.Stat(downMarker)
	return err == nil && time.Since(st.ModTime()) < downFor
}

// markDown records a failed connection; refresh only for real dial failures so
// the marker expires and the server is retried every downFor.
func markDown(refresh bool) {
	if !refresh {
		return
	}
	_ = os.WriteFile(downMarker, nil, 0o644)
	now := time.Now()
	_ = os.Chtimes(downMarker, now, now)
}

func clearDown() {
	_ = os.Remove(downMarker)
}

func logLine(path, msg string) {
	if path == "" || strings.EqualFold(path, "none") {
		return
	}
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), msg)
}
