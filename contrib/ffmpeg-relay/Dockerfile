# Official Jellyfin image plus:
#  * the FFmpeg:targetos patch (Jellyfin.Api, MediaBrowser.Controller and
#    MediaBrowser.MediaEncoding rebuilt from this branch), and
#  * ffmpeg-relay replacing /usr/lib/jellyfin-ffmpeg/ffmpeg (original kept as ffmpeg.local).
#
# Build from the repository root:
#
#   docker build -f contrib/ffmpeg-relay/Dockerfile --build-arg BASE_IMAGE=linuxserver/jellyfin:latest -t jellyfin-relay .
#
# The base image must run the release this branch is based on (v12.4), because only the
# three patched assemblies are swapped in.
# Any Jellyfin 12.4 image: jellyfin/jellyfin:12.4 or linuxserver/jellyfin (whose "latest" must be 12.4).
ARG BASE_IMAGE=jellyfin/jellyfin:12.4

FROM golang:1.24 AS relay
WORKDIR /src
COPY contrib/ffmpeg-relay/go.mod contrib/ffmpeg-relay/*.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ffmpeg-relay .

FROM mcr.microsoft.com/dotnet/sdk:10.0 AS server
WORKDIR /src
COPY . .
# Official 12.x release builds stamp assemblies with a year-based version (12.4 = 26.4.0),
# not the 12.4.0 in SharedVersion.cs. The patched DLLs must carry the same version as the
# ones in the base image, or Jellyfin fails to load them at startup.
ARG ASSEMBLY_VERSION=26.4.0
RUN sed -i "s/AssemblyVersion(\"[^\"]*\")/AssemblyVersion(\"${ASSEMBLY_VERSION}\")/; s/AssemblyFileVersion(\"[^\"]*\")/AssemblyFileVersion(\"${ASSEMBLY_VERSION}\")/" SharedVersion.cs && cat SharedVersion.cs
RUN dotnet publish Jellyfin.Server/Jellyfin.Server.csproj -c Release -o /out \
        -p:NuGetAudit=false -p:DebugSymbols=false -p:DebugType=none

FROM ${BASE_IMAGE}
# Works for both jellyfin/jellyfin (/jellyfin) and linuxserver/jellyfin (/usr/lib/jellyfin/bin):
# the patched assemblies go wherever the image keeps Jellyfin.Api.dll.
COPY --from=server /out/Jellyfin.Api.dll \
                   /out/MediaBrowser.Controller.dll \
                   /out/MediaBrowser.MediaEncoding.dll \
                   /tmp/jellyfin-patch/
# Keep the image's own ffmpeg as ffmpeg.local: the relay runs it when the
# Windows server cannot be reached.
RUN set -e; \
    dir="$(dirname "$(find / -xdev -name Jellyfin.Api.dll -not -path '/tmp/*' -print -quit)")"; \
    test -n "$dir" && test "$dir" != "."; \
    echo "Patching Jellyfin in $dir"; \
    cp /tmp/jellyfin-patch/*.dll "$dir/"; rm -rf /tmp/jellyfin-patch; \
    mv /usr/lib/jellyfin-ffmpeg/ffmpeg /usr/lib/jellyfin-ffmpeg/ffmpeg.local
COPY --from=relay /out/ffmpeg-relay /usr/lib/jellyfin-ffmpeg/ffmpeg
