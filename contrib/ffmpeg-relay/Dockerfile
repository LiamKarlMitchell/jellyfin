# Official Jellyfin image plus:
#  * the FFmpeg:targetos patch (Jellyfin.Api, MediaBrowser.Controller and
#    MediaBrowser.MediaEncoding rebuilt from this branch), and
#  * ffmpeg-relay replacing /usr/lib/jellyfin-ffmpeg/ffmpeg (original kept as ffmpeg.local).
#
# Build from the repository root:
#
#   docker build -f contrib/ffmpeg-relay/Dockerfile --build-arg JELLYFIN_TAG=12.4 -t jellyfin-relay .
#
# JELLYFIN_TAG must match the release this branch is based on (v12.4), because only the
# three patched assemblies are swapped into the official image.
ARG JELLYFIN_TAG=12.4

FROM golang:1.24 AS relay
WORKDIR /src
COPY contrib/ffmpeg-relay/go.mod contrib/ffmpeg-relay/*.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ffmpeg-relay .

FROM mcr.microsoft.com/dotnet/sdk:10.0 AS server
WORKDIR /src
COPY . .
RUN dotnet publish Jellyfin.Server/Jellyfin.Server.csproj -c Release -o /out \
        -p:NuGetAudit=false -p:DebugSymbols=false -p:DebugType=none

FROM jellyfin/jellyfin:${JELLYFIN_TAG}
COPY --from=server /out/Jellyfin.Api.dll \
                   /out/MediaBrowser.Controller.dll \
                   /out/MediaBrowser.MediaEncoding.dll \
                   /jellyfin/
# Keep the image's own ffmpeg as ffmpeg.local: the relay runs it when the
# Windows server cannot be reached.
RUN mv /usr/lib/jellyfin-ffmpeg/ffmpeg /usr/lib/jellyfin-ffmpeg/ffmpeg.local
COPY --from=relay /out/ffmpeg-relay /usr/lib/jellyfin-ffmpeg/ffmpeg
