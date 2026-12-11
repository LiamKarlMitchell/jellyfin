using System.IO;
using Jellyfin.Api.Helpers;
using MediaBrowser.Controller.Library;
using MediaBrowser.Controller.MediaEncoding;
using MediaBrowser.Controller.Streaming;
using Moq;
using Xunit;

namespace Jellyfin.Api.Tests.Helpers
{
    public class HlsHelpersTests
    {
        [Theory]
        [InlineData("abc-1.mp4")] // ffmpeg on Linux
        [InlineData("C:/jellyfin/cache/transcodes/abc-1.mp4")] // ffmpeg on Windows behind a relay
        [InlineData("C:\\jellyfin\\cache\\transcodes\\abc-1.mp4")]
        public void GetLivePlaylistText_RewritesFmp4InitUri(string ffmpegInitUri)
        {
            var dir = Directory.CreateTempSubdirectory();
            try
            {
                var path = Path.Combine(dir.FullName, "abc.m3u8");
                File.WriteAllText(path, "#EXTM3U\n#EXT-X-MAP:URI=\"" + ffmpegInitUri + "\"\n#EXTINF:3,\nabc0.mp4\n");
                var state = new StreamState(Mock.Of<IMediaSourceManager>(), TranscodingJobType.Hls, Mock.Of<ITranscodeManager>())
                {
                    Request = new StreamingRequestDto { SegmentContainer = "mp4" }
                };

                var text = HlsHelpers.GetLivePlaylistText(path, state);

                Assert.Contains("#EXT-X-MAP:URI=\"hls/abc/abc-1.mp4\"\n", text, System.StringComparison.Ordinal);
            }
            finally
            {
                dir.Delete(true);
            }
        }
    }
}
