package main

import (
	"bufio"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type serverConfig struct {
	Listen     string    `json:"listen"`      // e.g. "127.0.0.1:8763"
	Token      string    `json:"token"`       // shared secret, required
	Ffmpeg     string    `json:"ffmpeg"`      // e.g. "C:\\jellyfin-ffmpeg\\ffmpeg.exe"
	PathMaps   []PathMap `json:"path_maps"`   // container prefix -> host prefix
	RewriteQsv bool      `json:"rewrite_qsv"` // translate Linux QSV device setup to Windows
	MaxJobs    int       `json:"max_jobs"`    // 0 = unlimited
}

func serveMain(argv []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfgPath := fs.String("config", "relay.json", "path to the relay configuration")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		log.Printf("read config: %v", err)
		return 1
	}
	var cfg serverConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		log.Printf("parse config: %v", err)
		return 1
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8763"
	}
	if cfg.Token == "" {
		log.Printf("config: token must be set")
		return 1
	}
	if cfg.Ffmpeg == "" {
		cfg.Ffmpeg = "ffmpeg"
	}
	s := &server{cfg: cfg, tr: NewTranslator(cfg.PathMaps, cfg.RewriteQsv)}
	if cfg.MaxJobs > 0 {
		s.slots = make(chan struct{}, cfg.MaxJobs)
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Printf("listen: %v", err)
		return 1
	}
	log.Printf("ffmpeg-relay listening on %s, ffmpeg=%s", cfg.Listen, cfg.Ffmpeg)
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		go s.handle(c)
	}
}

type server struct {
	cfg   serverConfig
	tr    *Translator
	slots chan struct{}
	seq   atomic.Int64
}

func (s *server) handle(conn net.Conn) {
	defer conn.Close()
	id := s.seq.Add(1)
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(15 * time.Second)
	}
	br := bufio.NewReader(conn)
	fw := &frameWriter{w: conn}
	fail := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		log.Printf("[%d] %s", id, msg)
		_ = fw.write(frameError, []byte(msg))
		_ = fw.write(frameExit, encodeExit(1))
	}

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	m := make([]byte, len(magic))
	if _, err := io.ReadFull(br, m); err != nil || string(m) != magic {
		log.Printf("[%d] bad handshake from %s", id, conn.RemoteAddr())
		return
	}
	t, p, err := readFrame(br)
	if err != nil || t != frameHeader {
		log.Printf("[%d] missing header from %s", id, conn.RemoteAddr())
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var h header
	if err := json.Unmarshal(p, &h); err != nil {
		fail("bad header: %v", err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(h.Token), []byte(s.cfg.Token)) != 1 {
		fail("authentication failed (FFMPEG_RELAY_TOKEN does not match the server token)")
		return
	}

	if s.slots != nil {
		s.slots <- struct{}{}
		defer func() { <-s.slots }()
	}

	args := s.tr.TranslateArgs(h.Args)
	cleanup, err := s.rewriteConcatInputs(args)
	defer cleanup()
	if err != nil {
		fail("concat rewrite: %v", err)
		return
	}

	cmd := exec.Command(s.cfg.Ffmpeg, args...)
	setProcAttrs(cmd)
	if h.Cwd != "" && s.tr.Mapped(h.Cwd) {
		cmd.Dir = filepath.FromSlash(s.tr.TranslatePath(h.Cwd, false))
	}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	log.Printf("[%d] %s %s (cwd %q)", id, s.cfg.Ffmpeg, strings.Join(quoteAll(args), " "), cmd.Dir)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		fail("start %s: %v", s.cfg.Ffmpeg, err)
		return
	}

	var exited atomic.Bool
	// Client -> ffmpeg stdin. If the client disappears before ffmpeg exits
	// (Jellyfin killed the wrapper), kill ffmpeg.
	go func() {
		for {
			t, p, err := readFrame(br)
			if err != nil {
				if !exited.Load() {
					log.Printf("[%d] client disconnected, killing ffmpeg", id)
					_ = cmd.Process.Kill()
				}
				return
			}
			switch t {
			case frameStdin:
				_, _ = stdin.Write(p)
			case frameStdinEOF:
				_ = stdin.Close()
			}
		}
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = pump(fw, frameStdout, stdout) }()
	go func() { defer wg.Done(); _ = pump(fw, frameStderr, stderr) }()
	wg.Wait()
	err = cmd.Wait()
	exited.Store(true)

	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = 1
		}
	}
	log.Printf("[%d] exited with %d after %s", id, int32(uint32(code)), time.Since(start).Round(time.Millisecond))
	_ = fw.write(frameExit, encodeExit(int32(uint32(code))))
}

func encodeExit(code int32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(code))
	return b
}

// rewriteConcatInputs handles "-f concat ... -i list.concat": the list file is
// written by Jellyfin and contains container paths, so a translated copy is
// written next to the server and used instead.
func (s *server) rewriteConcatInputs(args []string) (func(), error) {
	var tmp []string
	cleanup := func() {
		for _, f := range tmp {
			_ = os.Remove(f)
		}
	}
	concat := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-f":
			if i+1 < len(args) {
				concat = args[i+1] == "concat"
			}
		case "-i":
			if !concat || i+1 >= len(args) {
				continue
			}
			concat = false
			src := strings.TrimPrefix(args[i+1], "file:")
			data, err := os.ReadFile(filepath.FromSlash(src))
			if err != nil {
				return cleanup, err
			}
			f, err := os.CreateTemp("", "ffmpeg-relay-*.concat")
			if err != nil {
				return cleanup, err
			}
			tmp = append(tmp, f.Name())
			_, err = f.WriteString(s.tr.TranslatePath(string(data), false))
			f.Close()
			if err != nil {
				return cleanup, err
			}
			args[i+1] = f.Name()
		}
	}
	return cleanup, nil
}

func quoteAll(a []string) []string {
	out := make([]string, len(a))
	for i, s := range a {
		if s == "" || strings.ContainsAny(s, " \t\"") {
			out[i] = `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
		} else {
			out[i] = s
		}
	}
	return out
}
