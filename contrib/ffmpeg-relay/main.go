// Command ffmpeg-relay forwards ffmpeg invocations from a Linux Jellyfin
// container to a native ffmpeg running on another host (typically the
// Windows host of a WSL2/Docker setup), so that host's GPU can be used.
//
// Client mode: install (or symlink) this binary as "ffmpeg" and point
// Jellyfin at it. Every invocation connects to the relay server, forwards
// argv, cwd and stdin, and replays stdout, stderr and the exit code.
//
// Server mode: "ffmpeg-relay serve -config relay.json" on the Windows host.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"))
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(serveMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "client" {
		// Explicit client mode, e.g. "ffmpeg-relay client -version" for testing.
		os.Exit(clientMain(os.Args[2:]))
	}
	if name == "ffmpeg-relay" {
		fmt.Fprintln(os.Stderr, "usage:\n  ffmpeg-relay serve -config relay.json   (on the ffmpeg host)\n  ffmpeg [ffmpeg args...]                 (symlink named ffmpeg, inside the container)\n  ffmpeg-relay client [ffmpeg args...]    (same as above, for testing)")
		os.Exit(2)
	}
	os.Exit(clientMain(os.Args[1:]))
}
