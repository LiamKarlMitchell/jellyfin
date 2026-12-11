package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// Wire protocol (one TCP connection per ffmpeg invocation):
//
//	client -> server: "FFR1" magic, then a header frame (JSON), then stdin frames.
//	server -> client: stdout/stderr frames, then exactly one exit frame.
//
// A frame is: 1 byte type, 4 byte big-endian length, payload.
const magic = "FFR1"

const (
	frameHeader   byte = 'H' // JSON header (client -> server)
	frameStdin    byte = 'I' // stdin bytes (client -> server)
	frameStdinEOF byte = 'E' // stdin closed (client -> server)
	frameStdout   byte = 'O' // stdout bytes (server -> client)
	frameStderr   byte = 'R' // stderr bytes (server -> client)
	frameExit     byte = 'X' // 4 byte signed exit code (server -> client)
	frameError    byte = '!' // relay error message, followed by exit (server -> client)
)

const maxFrame = 16 << 20

type header struct {
	Token string   `json:"token"`
	Args  []string `json:"args"` // argv[1:] exactly as Jellyfin's process received it
	Cwd   string   `json:"cwd"`  // working directory of the client (container path)
}

type frameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *frameWriter) write(t byte, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hdr [5]byte
	hdr[0] = t
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(p)))
	if _, err := f.w.Write(hdr[:]); err != nil {
		return err
	}
	if len(p) == 0 {
		return nil
	}
	_, err := f.w.Write(p)
	return err
}

func (f *frameWriter) writeJSON(t byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return f.write(t, b)
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > maxFrame {
		return 0, nil, errors.New("frame too large")
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	return hdr[0], p, nil
}

// pump copies r into frames of type t until r is exhausted.
func pump(fw *frameWriter, t byte, r io.Reader) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if werr := fw.write(t, buf[:n]); werr != nil {
				return werr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
