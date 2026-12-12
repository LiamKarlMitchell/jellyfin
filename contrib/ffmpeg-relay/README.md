# ffmpeg-relay: run Jellyfin's ffmpeg on the Windows host

Jellyfin runs in Docker under WSL2, but the GPU drivers that matter for
transcoding (NVENC, Quick Sync, AMF) live on Windows. `ffmpeg-relay` replaces
the `ffmpeg` that Jellyfin calls with a small client that forwards each
invocation to a server on the Windows host, which runs a native
`ffmpeg.exe` there.

```
 Jellyfin (container)                         Windows host
 ┌───────────────────────┐   TCP :8763    ┌──────────────────────────────┐
 │ /relay/ffmpeg ────────┼───────────────▶│ ffmpeg-relay.exe serve       │
 │  argv, cwd, stdin  ◀──┼── stdout/err ──│   path translation           │
 │  exit code         ◀──┼── exit code ───│   ffmpeg.exe (GPU)           │
 │ /relay/ffprobe → real │                └──────────────────────────────┘
 │   Linux ffprobe       │     shared folders: media, cache/transcodes, ...
 └───────────────────────┘
```

## How Jellyfin uses ffmpeg (what the relay has to preserve)

| Jellyfin behaviour | Where | Relay handling |
| --- | --- | --- |
| Path comes from `--ffmpeg` / `JELLYFIN_FFMPEG`, then `encoding.xml`, then `PATH` | `MediaEncoder.SetFFmpegPath` | Point it at the client binary |
| `ffprobe` is the sibling of `ffmpeg` (filename regex replace) | `MediaEncoder.cs:184` | Symlink `ffprobe` next to the client to the real Linux ffprobe. Probing stays local |
| Capabilities: `-version`, `-encoders`, `-decoders`, `-hwaccels`, `-filters`, `-h filter=…`, and the `?` runtime key probe on stdin | `EncoderValidator` | Forwarded, so Jellyfin sees the **Windows** ffmpeg's capabilities |
| Transcodes: stderr is streamed to a log and parsed for progress. stdin is kept open | `TranscodeManager.StartFfMpeg` | stderr and stdout are relayed live |
| Stop: writes `q` to stdin, waits 5 s, then `Process.Kill()` (SIGKILL) | `TranscodingJob.Stop` | `q` is forwarded. When the client dies, its socket closes and the server kills ffmpeg.exe |
| Throttling writes `p`/`u` to stdin (jellyfin-ffmpeg only) | `TranscodingThrottler` | Forwarded |
| fMP4 HLS: on Windows the init segment path is absolute | `DynamicHlsController`, `HlsHelpers` | With `targetos=windows` the absolute path is emitted and translated. Live playlists accept a Windows path in `#EXT-X-MAP` |
| Waits for the output file to appear, then serves HLS segments from disk | `TranscodeManager.cs:528` | The transcode folder must be shared |
| Exit code checked for `!= 0` | `OnFfMpegProcessExited` | Relayed. Windows codes are folded into 1..255, never to 0 |
| Paths in args: `file:"/media/…"`, `-hls_segment_filename`, output, `subtitles=f='…'`/`fontsdir='…'` in filters, `.concat` lists, working directory for attachment dumps | `EncodingHelper`, `AttachmentExtractor` | Prefix mapping. Filter args get `C\:` escaping. `.concat` files are rewritten to a temp copy |

## Hardware acceleration: what works

Jellyfin decides which hwaccel arguments to build with OS checks in `EncodingHelper`.
On its own, a Linux Jellyfin produces the **Linux** flavour (VA-API, QSV via VA-API).
This branch adds a setting that tells Jellyfin which OS ffmpeg runs on:

```
JELLYFIN_FFmpeg__targetos=windows      # environment variable, config key "FFmpeg:targetos"
```

With it set, every OS check that shapes ffmpeg arguments (`EncodingHelper`, the
VA-API device probe in `MediaEncoder`, the fMP4 init segment path in
`DynamicHlsController`) targets Windows. Jellyfin then generates exactly the
command lines it would generate on Windows, and the relay only has to translate paths.
When the setting is unset, nothing changes.

* **AMD (AMF):** set `targetos=windows` and choose *AMD AMF* in Jellyfin. You get the
  native Windows pipeline: `-init_hw_device d3d11va=dx11:,vendor=0x1002`, D3D11VA decoding,
  OpenCL filters and tone mapping, and `h264_amf`/`hevc_amf`/`av1_amf` encoding.
  Without the setting, AMF can't be reached, because Linux Jellyfin never emits AMF arguments.
* **Intel (QSV):** set `targetos=windows` and choose *Intel QuickSync* to get the full Windows
  D3D11 pipeline. Without the setting you can use the relay's `rewrite_qsv: true`, which
  rewrites only the device setup and needs native decoders and VPP tone mapping turned off.
* **NVIDIA (NVENC):** works either way, because the CUDA arguments are the same on both OSes.
  NVIDIA also supports NVENC directly inside WSL2 containers (`--gpus all` + NVIDIA Container
  Toolkit), which needs no relay.

Use the **jellyfin-ffmpeg Windows build** (portable win64 zip from
github.com/jellyfin/jellyfin-ffmpeg releases) on the host, not a stock build.
Jellyfin checks for its patched filters (`tonemap_cuda`, `scale_cuda` format
option, `overlay_*` frame sync, and so on) and the `p` pause key. If they are
missing it falls back to software or disables throttling without any error.

## Setup

### 1. Shared storage

Every file ffmpeg reads or writes must be reachable from Windows under a known path.

| Container path | Used for | Recommendation |
| --- | --- | --- |
| media folders | input | Keep media on a Windows drive and bind-mount it into the container (`D:\Media:/media`) |
| `/cache` (transcodes, attachments, subtitles, `temp`) | HLS segments, fonts, extracted images | Bind-mount a Windows folder (`C:\jellyfin\cache:/cache`). ffmpeg writes natively, and Jellyfin reads it through the mount |
| `/config` | trickplay, chapter images, metadata | Leave it on Linux storage, because SQLite does not run well on a Windows mount. Map it with a UNC path such as `\\wsl.localhost\Ubuntu\home\you\jellyfin\config` |

### 2. Windows host

1. Unzip jellyfin-ffmpeg to e.g. `C:\jellyfin-ffmpeg\`.
2. Put `ffmpeg-relay.exe` and a `relay.json` next to it:

```json
{
  "listen": "127.0.0.1:8763",
  "token": "change-me-to-a-long-random-string",
  "ffmpeg": "C:\\jellyfin-ffmpeg\\ffmpeg.exe",
  "rewrite_qsv": false,
  "max_jobs": 0,
  "path_maps": [
    { "from": "/media",        "to": "D:\\Media" },
    { "from": "/cache",        "to": "C:\\jellyfin\\cache" },
    { "from": "/config",       "to": "\\\\wsl.localhost\\Ubuntu\\home\\you\\jellyfin\\config" }
  ]
}
```

3. Run `ffmpeg-relay.exe serve -config relay.json`. To start it automatically, use a
   Task Scheduler task "At log on" so the GPU is used in your desktop session.
   Every command line it runs is logged with paths already translated, which helps
   you find a missing path map.

Listening address:
* **Docker Desktop:** `127.0.0.1:8763` works. The container reaches it as `host.docker.internal:8763`.
* **Docker Engine inside a WSL distro (NAT networking):** the container reaches Windows
  through the WSL gateway (`ip route | grep default` inside WSL). Listen on that vEthernet
  address and add a Windows Firewall rule for TCP 8763 on that interface only.
  With WSL mirrored networking, run Jellyfin with `network_mode: host` and use `127.0.0.1:8763`.

### 3. Container

The client reads `FFMPEG_RELAY_ADDR` / `FFMPEG_RELAY_TOKEN` from the environment, or
`addr=` / `token=` lines from `/etc/ffmpeg-relay.conf` when those are not set. Replace the
image's ffmpeg **in place**: the real Linux `ffprobe` stays next to it, and probing keeps working locally.

**Fallback when Windows is unreachable.** If the relay server can't be reached (2 s connect timeout),
the client writes a line to `/config/log/ffmpeg-relay.log` and to stderr, which ends up in Jellyfin's
FFmpeg log. It then runs `ffmpeg.local` from the same folder, which is the image's original ffmpeg, with the same
arguments. It replaces itself with that process, so `q`, kill and exit codes behave exactly as without the relay.
After a failure the server is skipped for 30 s, so Jellyfin's startup probes don't each wait for the timeout.
Settings: `fallback=` / `FFMPEG_RELAY_FALLBACK` (a path, or `none`) and `log=` / `FFMPEG_RELAY_LOG`.

One caveat: Jellyfin only checks ffmpeg's capabilities at startup. If Windows was reachable then, Jellyfin builds
Windows GPU commands (AMF/D3D11), and the local Linux ffmpeg can't run those. So if the relay goes
down while Jellyfin is running, video transcodes fail until it's back or Jellyfin restarts. After a restart with
Windows unreachable, Jellyfin sees the local ffmpeg's capabilities and transcodes in software. Direct play,
remuxing and audio-only jobs keep working through the fallback in both cases.

**Option A: quick test with `docker cp`.** This is lost when the container is recreated, for example after an image update.

```sh
docker exec jellyfin mv /usr/lib/jellyfin-ffmpeg/ffmpeg /usr/lib/jellyfin-ffmpeg/ffmpeg.local   # keep the original as fallback
docker cp ffmpeg-relay jellyfin:/usr/lib/jellyfin-ffmpeg/ffmpeg
printf 'addr=host.docker.internal:8763\ntoken=change-me\n' > ffmpeg-relay.conf
docker cp ffmpeg-relay.conf jellyfin:/etc/ffmpeg-relay.conf
docker exec jellyfin /usr/lib/jellyfin-ffmpeg/ffmpeg -hide_banner -hwaccels   # should list d3d11va, amf...
docker restart jellyfin                                                        # re-runs the capability probes
```

**Option B: your own image** (`contrib/ffmpeg-relay/Dockerfile`). Build it from the repository root.
It starts from the official image, swaps in the three assemblies that carry the `FFmpeg:targetos` patch,
and puts the relay over `/usr/lib/jellyfin-ffmpeg/ffmpeg`. This branch is based on **v12.4**, so the tag must be 12.4:

```sh
docker build -f contrib/ffmpeg-relay/Dockerfile --build-arg BASE_IMAGE=jellyfin/jellyfin:12.4 -t jellyfin-relay .
# or: --build-arg BASE_IMAGE=linuxserver/jellyfin:latest   (while latest is 12.4)
```

```yaml
services:
  jellyfin:
    image: jellyfin-relay
    environment:
      FFMPEG_RELAY_ADDR: host.docker.internal:8763
      FFMPEG_RELAY_TOKEN: change-me-to-a-long-random-string
      JELLYFIN_FFmpeg__targetos: windows        # included in the image built above
    volumes:
      - ./config:/config
      - C:\jellyfin\cache:/cache                # /mnt/c/jellyfin/cache with Docker Engine in WSL
      - D:\Media:/media
```

`targetos` is a server change. The official image ignores it, but the image built above includes it.
For AMD (AMF) you need both the patched server and the relay. With the relay alone, an AMD setup
would transcode on the Windows CPU. When you move to a newer Jellyfin release, the patch has to be
rebased onto that release before you rebuild.

## Pitfalls

* **Security:** the server runs ffmpeg with any arguments a client sends, and ffmpeg can read and write files anywhere
  that its Windows user can reach. Keep the token secret and bind the server to the narrowest interface.
* **Silent software fallback:** if Jellyfin's capability checks fail (wrong ffmpeg build or a missing filter), it quietly
  transcodes in software, which now runs on the Windows CPU. Check the `FFmpeg.Transcode-*.log` command lines.
* **Unmapped paths** appear as `/something` in the server log and in ffmpeg errors ("No such file"). Add a path map.
* **Deleting segments:** Jellyfin deletes transcode files through the bind mount. Windows refuses to delete a file that
  ffmpeg.exe still holds open. Jellyfin retries partial-file deletes, so this is usually brief.
* **Kill is asynchronous:** after SIGKILL, the remote ffmpeg stops as soon as the server sees the socket close,
  usually within milliseconds. It is not synchronous.
* **NVENC session limits** on consumer cards still apply.
* `-threads` is computed from the container's CPU count, not the host's. That is harmless.
