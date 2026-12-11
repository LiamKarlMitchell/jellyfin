package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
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
func clientMain(args []string) int {
	fileCfg := readClientConfig(clientConfigPath)
	addr := firstNonEmpty(os.Getenv("FFMPEG_RELAY_ADDR"), fileCfg["addr"], "host.docker.internal:8763")
	token := firstNonEmpty(os.Getenv("FFMPEG_RELAY_TOKEN"), fileCfg["token"])
	cwd, _ := os.Getwd()

	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ffmpeg-relay: cannot reach relay server at %s: %v\n", addr, err)
		return 1
	}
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

	for {
		t, p, err := readFrame(conn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ffmpeg-relay: connection to relay server lost: %v\n", err)
			return 1
		}
		switch t {
		case frameStdout:
			if _, err := os.Stdout.Write(p); err != nil && err != io.ErrShortWrite {
				// Reader went away (e.g. Jellyfin only read stderr). Keep draining.
				_ = err
			}
		case frameStderr:
			_, _ = os.Stderr.Write(p)
		case frameError:
			fmt.Fprintf(os.Stderr, "ffmpeg-relay: server error: %s\n", p)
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
