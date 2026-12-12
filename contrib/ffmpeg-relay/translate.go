package main

import (
	"sort"
	"strings"
)

// PathMap maps a path prefix as Jellyfin sees it (inside the container)
// to the same directory as the ffmpeg host sees it.
type PathMap struct {
	From string `json:"from"` // e.g. "/media"
	To   string `json:"to"`   // e.g. "D:\\Media" or "\\\\wsl.localhost\\Ubuntu\\srv\\media"
}

type Translator struct {
	maps       []PathMap
	rewriteQsv bool
}

func NewTranslator(maps []PathMap, rewriteQsv bool) *Translator {
	m := make([]PathMap, 0, len(maps))
	for _, pm := range maps {
		from := strings.TrimRight(pm.From, "/")
		to := strings.TrimRight(strings.ReplaceAll(pm.To, `\`, "/"), "/")
		if from == "" || to == "" {
			continue
		}
		m = append(m, PathMap{From: from, To: to})
	}
	// Longest prefix wins, so "/config/data" can override "/config".
	sort.SliceStable(m, func(i, j int) bool { return len(m[i].From) > len(m[j].From) })
	return &Translator{maps: m, rewriteQsv: rewriteQsv}
}

// Characters that may legitimately precede a path inside an ffmpeg argument:
// "file:/x", "f='/x'", "concat:/a|/b", "fontsdir='/x'", "key=/x".
func isPathStartBoundary(c byte) bool {
	return strings.IndexByte(":'\"=,|;\n", c) >= 0
}

// Characters that may follow a mapped prefix: a sub path, a quote or an option separator.
func isPathEndBoundary(c byte) bool {
	return strings.IndexByte("/'\":,|;\\", c) >= 0
}

// TranslatePath rewrites every mapped container path inside s.
// inFilter selects ffmpeg filtergraph escaping for the drive colon
// ("C:/x" -> "C\:/x"), matching what Jellyfin itself emits on Windows.
func (t *Translator) TranslatePath(s string, inFilter bool) string {
	if len(t.maps) == 0 || !strings.Contains(s, "/") {
		return s
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		if i == 0 || isPathStartBoundary(s[i-1]) {
			if pm, ok := t.matchAt(s, i); ok {
				to := pm.To
				if inFilter {
					to = strings.ReplaceAll(to, ":", `\:`)
				}
				b.WriteString(to)
				i += len(pm.From)
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func (t *Translator) matchAt(s string, i int) (PathMap, bool) {
	for _, pm := range t.maps {
		if !strings.HasPrefix(s[i:], pm.From) {
			continue
		}
		end := i + len(pm.From)
		if end == len(s) || isPathEndBoundary(s[end]) {
			return pm, true
		}
	}
	return PathMap{}, false
}

// Mapped reports whether a container path falls under one of the path maps.
func (t *Translator) Mapped(p string) bool {
	_, ok := t.matchAt(p, 0)
	return ok
}

var filterOptions = map[string]bool{
	"-vf": true, "-af": true, "-filter_complex": true, "-lavfi": true,
	"-filter:v": true, "-filter:a": true, "-filter:v:0": true, "-filter:a:0": true,
}

// TranslateArgs rewrites paths (and, optionally, Linux-only QSV device setup)
// in an ffmpeg argv produced by Jellyfin on Linux.
func (t *Translator) TranslateArgs(args []string) []string {
	out := make([]string, len(args))
	prev := ""
	for i, a := range args {
		v := t.TranslatePath(a, filterOptions[prev])
		if !filterOptions[prev] && t.Mapped(a) {
			// A whole-argument path (output playlist, segment pattern, init file).
			// Use native backslashes: with '/' in the playlist path, ffmpeg's HLS
			// muxer prepends the playlist folder to the absolute fMP4 init path.
			v = strings.ReplaceAll(v, "/", `\`)
		}
		if t.rewriteQsv {
			v = rewriteQsvArg(prev, v)
		}
		out[i] = v
		prev = a
	}
	return out
}

// rewriteQsvArg turns Jellyfin's Linux QSV setup (QSV derived from a VA-API
// device) into the Windows one (QSV derived from a D3D11VA device):
//
//	-init_hw_device vaapi=va:,kernel_driver=i915,driver=iHD -init_hw_device qsv=qs@va
//	-init_hw_device d3d11va=dx11:,vendor=0x8086             -init_hw_device qsv=qs@dx11
//
// VA-API filters (scale_vaapi, tonemap_vaapi, hwmap=derive_device=vaapi) are
// not rewritten: disable "Prefer OS native DXVA or VA-API hardware decoders"
// and VPP tone mapping in Jellyfin so they are not generated.
func rewriteQsvArg(prev, v string) string {
	switch prev {
	case "-init_hw_device":
		switch {
		case strings.HasPrefix(v, "vaapi=va:") || v == "vaapi=va":
			return "d3d11va=dx11:,vendor=0x8086"
		case strings.HasSuffix(v, "@va"):
			return strings.TrimSuffix(v, "@va") + "@dx11"
		}
	case "-hwaccel":
		if v == "vaapi" {
			return "d3d11va"
		}
	case "-hwaccel_output_format":
		if v == "vaapi" {
			return "d3d11"
		}
	case "-hwaccel_device", "-filter_hw_device":
		if v == "va" {
			return "dx11"
		}
	}
	return v
}
