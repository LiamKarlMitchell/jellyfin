package main

import (
	"reflect"
	"testing"
)

func testTranslator(qsv bool) *Translator {
	return NewTranslator([]PathMap{
		{From: "/media", To: `D:\Media`},
		{From: "/config", To: `C:\jellyfin\config`},
		{From: "/cache", To: `C:\jellyfin\cache`},
		{From: "/config/data/subs", To: `\\wsl.localhost\Ubuntu\srv\subs`},
	}, qsv)
}

func TestTranslatePath(t *testing.T) {
	tr := testTranslator(false)
	cases := []struct {
		in       string
		inFilter bool
		want     string
	}{
		{"file:/media/Movies/A (2020)/a.mkv", false, "file:D:/Media/Movies/A (2020)/a.mkv"},
		{"/cache/transcodes/abc%d.mp4", false, "C:/jellyfin/cache/transcodes/abc%d.mp4"},
		{"/mediafoo/x.mkv", false, "/mediafoo/x.mkv"},                               // prefix must end at a path component
		{"/srv/media/x.mkv", false, "/srv/media/x.mkv"},                             // and start at a path start
		{"/config/data/subs/a.srt", false, "//wsl.localhost/Ubuntu/srv/subs/a.srt"}, // longest prefix wins
		{"-copyts", false, "-copyts"},
		{
			"[0:3]scale,subtitles=f='/media/Movies/a.mkv':si=0:fontsdir='/cache/attachments/123',setpts=PTS",
			true,
			`[0:3]scale,subtitles=f='D\:/Media/Movies/a.mkv':si=0:fontsdir='C\:/jellyfin/cache/attachments/123',setpts=PTS`,
		},
		{"file '/media/a.vob'\nduration 10\nfile '/media/b.vob'\n", false, "file 'D:/Media/a.vob'\nduration 10\nfile 'D:/Media/b.vob'\n"},
	}
	for _, c := range cases {
		if got := tr.TranslatePath(c.in, c.inFilter); got != c.want {
			t.Errorf("TranslatePath(%q)\n got  %q\n want %q", c.in, got, c.want)
		}
	}
}

func TestTranslateArgsNvenc(t *testing.T) {
	// Shape of a real Jellyfin NVENC HLS command line (argv after .NET splitting).
	in := []string{
		"-analyzeduration", "200M", "-init_hw_device", "cuda=cu:0", "-filter_hw_device", "cu",
		"-hwaccel", "cuda", "-hwaccel_output_format", "cuda", "-noautorotate",
		"-i", "file:/media/Movies/a.mkv", "-map", "0:0", "-codec:v:0", "h264_nvenc",
		"-vf", "setparams=color_primaries=bt709,scale_cuda=w=1280:h=720:format=yuv420p",
		"-f", "hls", "-hls_segment_filename", "/cache/transcodes/abc%d.mp4",
		"-y", "/cache/transcodes/abc.m3u8",
	}
	want := append([]string(nil), in...)
	want[12] = "file:D:/Media/Movies/a.mkv"
	want[22] = `C:\jellyfin\cache\transcodes\abc%d.mp4`
	want[24] = `C:\jellyfin\cache\transcodes\abc.m3u8`
	if got := testTranslator(true).TranslateArgs(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestTranslateArgsQsv(t *testing.T) {
	in := []string{
		"-init_hw_device", "vaapi=va:,kernel_driver=i915,driver=iHD",
		"-init_hw_device", "qsv=qs@va", "-filter_hw_device", "qs",
		"-init_hw_device", "opencl=ocl@va",
		"-hwaccel", "qsv", "-hwaccel_output_format", "qsv",
	}
	want := []string{
		"-init_hw_device", "d3d11va=dx11:,vendor=0x8086",
		"-init_hw_device", "qsv=qs@dx11", "-filter_hw_device", "qs",
		"-init_hw_device", "opencl=ocl@dx11",
		"-hwaccel", "qsv", "-hwaccel_output_format", "qsv",
	}
	if got := testTranslator(true).TranslateArgs(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := testTranslator(false).TranslateArgs(in); !reflect.DeepEqual(got, in) {
		t.Errorf("rewrite_qsv=false must not touch args, got %q", got)
	}
}

func TestExitCode(t *testing.T) {
	for in, want := range map[int32]int{0: 0, 1: 1, 255: 255, 256: 1, -1094995529: 0xB7} {
		if got := exitCode(in); got != want {
			t.Errorf("exitCode(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestTranslateArgsWholePathUsesBackslashes(t *testing.T) {
	in := []string{"-hls_fmp4_init_filename", "/config/data/subs/abc-1.mp4", "-i", "file:/media/a.mkv"}
	want := []string{"-hls_fmp4_init_filename", `\\wsl.localhost\Ubuntu\srv\subs\abc-1.mp4`, "-i", "file:D:/Media/a.mkv"}
	if got := testTranslator(false).TranslateArgs(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
